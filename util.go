package main

// Small helpers: running commands, port probes, file utilities, PATH
// resolution (the panel may be launched from Finder, where PATH is bare),
// and process inspection (who is holding a port?).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

func tcpOpen(port int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 800*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func httpGet(url string, timeout time.Duration) (code int, body string, err error) {
	client := &http.Client{Timeout: timeout}
	res, err := client.Get(url)
	if err != nil {
		return 0, "", err
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 65536))
	return res.StatusCode, string(b), nil
}

type runResult struct {
	code   int
	stdout string
	stderr string
}

// runCmd runs a command to completion (no shell).
func runCmd(name string, args []string, cwd string, timeout time.Duration) runResult {
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.Dir = cwd
	c.Env = childEnv(nil)
	var out, errb strings.Builder
	c.Stdout = &out
	c.Stderr = &errb
	err := c.Run()
	code := 0
	if err != nil {
		code = -1
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		}
		if ctx.Err() == context.DeadlineExceeded {
			errb.WriteString("\n(timed out)")
		} else if _, ok := err.(*exec.ExitError); !ok {
			errb.WriteString(err.Error())
		}
	}
	return runResult{code: code, stdout: out.String(), stderr: errb.String()}
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

type tailResult struct {
	Lines []string `json:"lines,omitempty"`
	Error string   `json:"error,omitempty"`
}

func readTail(file string, maxBytes int64, maxLines int) tailResult {
	f, err := os.Open(file)
	if err != nil {
		if os.IsNotExist(err) {
			return tailResult{Error: "No log file yet"}
		}
		return tailResult{Error: fmt.Sprintf("Cannot read log: %v", err)}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return tailResult{Error: fmt.Sprintf("Cannot read log: %v", err)}
	}
	start := st.Size() - maxBytes
	if start < 0 {
		start = 0
	}
	buf := make([]byte, st.Size()-start)
	if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
		return tailResult{Error: fmt.Sprintf("Cannot read log: %v", err)}
	}
	text := string(buf)
	if start > 0 { // drop partial first line
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			text = text[i+1:]
		}
	}
	lines := []string{}
	for _, l := range strings.Split(stripANSI(text), "\n") {
		if strings.TrimSpace(l) != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > maxLines {
		lines = lines[len(lines)-maxLines:]
	}
	return tailResult{Lines: lines}
}

var hashCache = struct {
	mu sync.Mutex
	m  map[string]struct {
		mtime time.Time
		size  int64
		hash  string
	}
}{m: map[string]struct {
	mtime time.Time
	size  int64
	hash  string
}{}}

func hashFile(p string) string {
	st, err := os.Stat(p)
	if err != nil {
		return ""
	}
	hashCache.mu.Lock()
	if c, ok := hashCache.m[p]; ok && c.mtime.Equal(st.ModTime()) && c.size == st.Size() {
		hashCache.mu.Unlock()
		return c.hash
	}
	hashCache.mu.Unlock()
	raw, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	h := hex.EncodeToString(sum[:])
	hashCache.mu.Lock()
	hashCache.m[p] = struct {
		mtime time.Time
		size  int64
		hash  string
	}{st.ModTime(), st.Size(), h}
	hashCache.mu.Unlock()
	return h
}

// ---------------------------------------------------------------------------
// PATH resolution
// ---------------------------------------------------------------------------

func resolvePath() string {
	var dirs []string
	seen := map[string]bool{}
	add := func(s string) {
		for _, d := range strings.Split(s, ":") {
			if d != "" && !seen[d] {
				seen[d] = true
				dirs = append(dirs, d)
			}
		}
	}
	add(os.Getenv("PATH"))
	shell := ""
	if isMac && fileExists("/bin/zsh") {
		shell = "/bin/zsh"
	} else if !isMac && fileExists("/bin/bash") {
		shell = "/bin/bash"
	}
	if shell != "" {
		for _, flags := range []string{"-lic", "-lc"} {
			r := runCmd(shell, []string{flags, `printf "%s" "$PATH"`}, "", 6*time.Second)
			if r.code == 0 && r.stdout != "" {
				lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
				add(lines[len(lines)-1])
			}
		}
	}
	add(strings.Join([]string{"/opt/homebrew/bin", "/usr/local/bin", filepath.Join(home, "Library/pnpm"), filepath.Join(home, ".local/share/pnpm"), filepath.Join(home, "go/bin"), "/snap/bin", "/usr/bin", "/bin"}, ":"))
	return strings.Join(dirs, ":")
}

func childEnv(extra map[string]string) []string {
	env := os.Environ()
	set := func(k, v string) {
		prefix := k + "="
		for i, e := range env {
			if strings.HasPrefix(e, prefix) {
				env[i] = prefix + v
				return
			}
		}
		env = append(env, prefix+v)
	}
	set("PATH", searchPath)
	set("FORCE_COLOR", "0")
	for k, v := range extra {
		set(k, v)
	}
	return env
}

func which(name string) string {
	for _, d := range strings.Split(searchPath, ":") {
		p := filepath.Join(d, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// Process inspection
// ---------------------------------------------------------------------------

type holder struct {
	pid int
	cmd string
}

func portHolders(port int) []holder {
	r := runCmd("lsof", []string{"-nP", fmt.Sprintf("-iTCP:%d", port), "-sTCP:LISTEN", "-Fpc"}, "", 8*time.Second)
	var holders []holder
	for _, line := range strings.Split(r.stdout, "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			if pid, err := strconv.Atoi(line[1:]); err == nil {
				holders = append(holders, holder{pid: pid})
			}
		case 'c':
			if len(holders) > 0 {
				holders[len(holders)-1].cmd = line[1:]
			}
		}
	}
	return holders
}

func psField(pid int, field string) string {
	r := runCmd("ps", []string{"-o", field + "=", "-p", strconv.Itoa(pid)}, "", 3*time.Second)
	return strings.TrimSpace(r.stdout)
}

func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

func describeHolder(pid int, cmd string) string {
	if pid == 0 {
		return cmd
	}
	if cmd == "" {
		cmd = "unknown"
	}
	cmd = stripControl(cmd) // hostile argv must not reach the terminal raw
	if len(cmd) > 120 {
		cmd = cmd[:120]
	}
	return fmt.Sprintf("pid %d (%s)", pid, cmd)
}

// terminate: SIGTERM, wait, then SIGKILL. Only ever called on processes
// identified as Vite.
func terminate(pid int) bool {
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return err == syscall.ESRCH
	}
	for i := 0; i < 16; i++ {
		time.Sleep(250 * time.Millisecond)
		if !alive(pid) {
			return true
		}
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	for i := 0; i < 8; i++ {
		time.Sleep(250 * time.Millisecond)
		if !alive(pid) {
			return true
		}
	}
	return false
}

func killGroup(pgid int, sig syscall.Signal) {
	_ = syscall.Kill(-pgid, sig) // already gone is fine
}
