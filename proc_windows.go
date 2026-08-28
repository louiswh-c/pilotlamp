//go:build windows

package main

// Windows process control and inspection. The Unix counterparts live in
// proc_unix.go — keep the two files in step. Everything here is argv-array
// exec: taskkill, netstat, tasklist, and one PowerShell snapshot whose
// script is a static literal (the only dynamic value near any command line
// in this file is an integer pid).

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Executable name suffixes tried by which().
var execExts = []string{"", ".exe", ".cmd", ".bat"}

func hostsPath() string {
	root := os.Getenv("SystemRoot")
	if root == "" {
		root = `C:\Windows`
	}
	return filepath.Join(root, "System32", "drivers", "etc", "hosts")
}

// setDetached gives the child its own console process group so Ctrl+C in
// the panel's console does not reach it; we stop it ourselves.
func setDetached(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// killTree ends the child and its descendants. Only ever called on
// processes this panel started.
func killTree(pid int, force bool) {
	args := []string{"/PID", strconv.Itoa(pid), "/T"}
	if force {
		args = append(args, "/F")
	}
	runCmd("taskkill", args, "", 10*time.Second)
}

func alive(pid int) bool {
	r := runCmd("tasklist", []string{"/FI", fmt.Sprintf("PID eq %d", pid), "/NH", "/FO", "CSV"}, "", 5*time.Second)
	return strings.Contains(r.stdout, fmt.Sprintf(`"%d"`, pid))
}

// terminate: polite tree kill, wait, then forced. Only ever called on
// processes identified as Vite or on Caddy's own pidfile pid.
func terminate(pid int) bool {
	killTree(pid, false)
	for i := 0; i < 8; i++ {
		time.Sleep(250 * time.Millisecond)
		if !alive(pid) {
			return true
		}
	}
	killTree(pid, true)
	for i := 0; i < 8; i++ {
		time.Sleep(250 * time.Millisecond)
		if !alive(pid) {
			return true
		}
	}
	return false
}

func portHolders(port int) []holder {
	r := runCmd("netstat", []string{"-ano", "-p", "tcp"}, "", 10*time.Second)
	var out []holder
	seen := map[int]bool{}
	for _, line := range strings.Split(r.stdout, "\n") {
		f := strings.Fields(line)
		if len(f) < 5 || f[0] != "TCP" || f[3] != "LISTENING" {
			continue
		}
		// Compare the local-address port numerically: a ":4000" suffix
		// test would also match :14000.
		colon := strings.LastIndexByte(f[1], ':')
		if colon < 0 {
			continue
		}
		if p, err := strconv.Atoi(f[1][colon+1:]); err != nil || p != port {
			continue
		}
		pid, err := strconv.Atoi(f[4])
		if err != nil || pid == 0 || seen[pid] {
			continue
		}
		seen[pid] = true
		out = append(out, holder{pid: pid, cmd: psField(pid, "command")})
	}
	return out
}

func psField(pid int, field string) string {
	if field == "command" {
		if row, ok := psSnapshot()[pid]; ok {
			return row.command
		}
	}
	return "" // no process groups on Windows; other fields unused here
}

// inSameTree walks parent pids from pid looking for the child we started.
func inSameTree(pid, rootPid int) bool {
	ps := psSnapshot()
	for hops := 0; hops < 20 && pid > 0; hops++ {
		if pid == rootPid {
			return true
		}
		row, ok := ps[pid]
		if !ok {
			return false
		}
		pid = row.ppid
	}
	return false
}

var winPsCache = struct {
	mu sync.Mutex
	at time.Time
	v  map[int]procRow
}{}

func psSnapshot() map[int]procRow {
	winPsCache.mu.Lock()
	if !winPsCache.at.IsZero() && time.Since(winPsCache.at) < 2*time.Second {
		v := winPsCache.v
		winPsCache.mu.Unlock()
		return v
	}
	winPsCache.mu.Unlock()
	r := runCmd("powershell", []string{"-NoProfile", "-Command",
		`Get-CimInstance Win32_Process | ForEach-Object { '{0}|{1}|{2}' -f $_.ProcessId, $_.ParentProcessId, $_.CommandLine }`}, "", 15*time.Second)
	out := map[int]procRow{}
	for _, line := range strings.Split(r.stdout, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), "|", 3)
		if len(parts) < 3 {
			continue
		}
		pid, e1 := strconv.Atoi(parts[0])
		ppid, e2 := strconv.Atoi(parts[1])
		if e1 != nil || e2 != nil {
			continue
		}
		out[pid] = procRow{pid: pid, ppid: ppid, command: stripControl(parts[2])}
	}
	winPsCache.mu.Lock()
	winPsCache.at = time.Now()
	winPsCache.v = out
	winPsCache.mu.Unlock()
	return out
}

// procCwds: working directories of other processes are not cheaply
// readable on Windows; the Sessions view degrades gracefully without them.
func procCwds(pids []int) map[int]string { return nil }

// openCommand returns the command that opens target (a URL or file) in the
// user's browser.
func openCommand(target string) *exec.Cmd {
	if cfg.Browser != "" {
		if b := which(cfg.Browser); b != "" {
			return exec.Command(b, target)
		}
	}
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
}

// notifyCommand: no zero-dependency desktop notification exists on
// Windows; the page shows everything, so notifications are skipped.
func notifyCommand(title, body string) *exec.Cmd { return nil }
