package main

// Caddy lifecycle. Caddy runs as root (port 443) and is started through a
// macOS admin-password prompt (osascript "with administrator privileges").
// The command string is built only from config.json paths, which are
// validated on load — nothing from a request ever reaches it. Stopping goes
// through Caddy's admin API (no password); the only fallback kills the pid
// from Caddy's own pidfile, after re-checking that pid is still a Caddy.

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type caddyState struct {
	mu     sync.Mutex
	phase  string
	detail string
	since  int64
	busy   bool
}

var caddy = caddyState{phase: "stopped", detail: "Not running"}

func (c *caddyState) set(phase, detail string) {
	c.phase = phase
	c.detail = detail
	c.since = time.Now().UnixMilli()
}

func adminAlive() bool {
	code, _, err := httpGet(cfg.CaddyAdmin+"/config/", 900*time.Millisecond)
	return err == nil && code >= 200 && code < 300
}

type caddyInsp struct{ port, admin bool }

func inspectCaddy() caddyInsp {
	var in caddyInsp
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); in.port = tcpOpen(cfg.CaddyPort) }()
	go func() { defer wg.Done(); in.admin = adminAlive() }()
	wg.Wait()
	return in
}

// AppleScript string literal, and POSIX single-quoting for the inner sh command.
func asStr(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}
func shq(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func adminShell(cmd string, timeout time.Duration) runResult {
	if timeout == 0 {
		timeout = 180 * time.Second
	}
	return runCmd("osascript", []string{"-e", fmt.Sprintf("do shell script %s with administrator privileges", asStr(cmd))}, "", timeout)
}

var tlsRe = regexp.MustCompile(`(?m)^\s*tls\s+(\S+)\s+(\S+)`)

func parseTlsPaths() []string {
	raw, err := os.ReadFile(cfg.Caddyfile)
	if err != nil {
		return nil
	}
	m := tlsRe.FindStringSubmatch(string(raw))
	if m == nil {
		return nil
	}
	out := make([]string, 2)
	for i, p := range m[1:] {
		out[i] = strings.Trim(p, `"'`)
	}
	return out
}

func startCaddy() {
	caddy.mu.Lock()
	if caddy.busy {
		caddy.mu.Unlock()
		return
	}
	caddy.busy = true
	caddy.mu.Unlock()
	defer func() {
		caddy.mu.Lock()
		caddy.busy = false
		caddy.mu.Unlock()
	}()

	setC := func(phase, detail string) {
		caddy.mu.Lock()
		caddy.set(phase, detail)
		caddy.mu.Unlock()
	}

	st := inspectCaddy()
	if st.admin && st.port {
		setC("running", fmt.Sprintf("Serving https://%s on :%d", cfg.DevHost, cfg.CaddyPort))
		panel("Caddy is already running.", "info", false)
		return
	}
	if st.port && !st.admin {
		setC("conflict", fmt.Sprintf("Port %d is in use by something that isn't Caddy", cfg.CaddyPort))
		panel(fmt.Sprintf("Port %d is in use by something that isn't Caddy (or a Caddy with its admin API disabled). It was left alone. To see what it is, run: sudo lsof -nP -iTCP:%d -sTCP:LISTEN", cfg.CaddyPort, cfg.CaddyPort), "error", true)
		return
	}
	if st.admin && !st.port {
		panel(fmt.Sprintf("A Caddy is running but not serving :%d — stopping it before starting yours.", cfg.CaddyPort), "warn", false)
		caddyGracefulStop()
	}
	if bin.caddy == "" {
		setC("failed", "caddy not found")
		panel(`caddy was not found on your PATH. Open a Terminal and run "which caddy" — if it prints nothing, install it (brew install caddy).`, "error", true)
		return
	}
	if !fileExists(cfg.Caddyfile) {
		setC("failed", fmt.Sprintf("Caddyfile not found at %s", cfg.Caddyfile))
		panel(fmt.Sprintf("Caddyfile not found at %s — check caddyfile in config.json.", cfg.Caddyfile), "error", true)
		return
	}
	var missing []string
	for _, p := range parseTlsPaths() {
		if !fileExists(p) {
			missing = append(missing, p)
		}
	}
	if len(missing) > 0 {
		setC("failed", "Certificate file missing")
		panel(fmt.Sprintf("The Caddyfile points at a certificate file that does not exist: %s. Re-run the mkcert step from the setup guide.", strings.Join(missing, ", ")), "error", true)
		return
	}

	setC("starting", "Checking the Caddyfile")
	v := runCmd(bin.caddy, []string{"validate", "--config", cfg.Caddyfile}, "", 20*time.Second)
	level := "info"
	if v.code != 0 {
		level = "warn"
	}
	for _, line := range strings.Split(v.stdout+"\n"+v.stderr, "\n") {
		if strings.TrimSpace(line) != "" {
			panelLog.push("caddy validate: "+strings.TrimSpace(stripANSI(line)), level)
		}
	}
	if v.code != 0 {
		setC("failed", "Caddyfile failed validation — see Logs → Panel")
		panel("The Caddyfile failed validation, so Caddy was not started. Open Logs → Panel for the reason.", "error", true)
		return
	}
	if !isMac {
		setC("starting", "Starting Caddy")
		if err := startCaddyDirect(); err != nil {
			setC("failed", fmt.Sprintf("Could not start Caddy: %v", err))
			platformDoc := "LINUX.md"
			if isWindows {
				platformDoc = "WINDOWS.md"
			}
			panel(fmt.Sprintf("Could not start Caddy: %v — see %s.", err, platformDoc), "error", true)
			return
		}
	} else {
		setC("starting", "Waiting for your admin password")
		panel("macOS is asking for your admin password so Caddy can use port 443.", "info", false)
		// The root shell redirect below follows symlinks — caddyLog must stay in
		// a user-owned directory (the default ~/.pilotlamp is).
		cmd := fmt.Sprintf("nohup %s run --config %s --pidfile %s > %s 2>&1 &", shq(bin.caddy), shq(cfg.Caddyfile), shq(cfg.CaddyPidfile), shq(cfg.CaddyLog))
		r := adminShell(cmd, 0)
		if r.code != 0 {
			errText := strings.TrimSpace(stripANSI(r.stderr))
			if errText == "" {
				errText = strings.TrimSpace(stripANSI(r.stdout))
			}
			if strings.Contains(errText, "-128") || strings.Contains(strings.ToLower(errText), "cancel") {
				setC("stopped", "Password prompt cancelled")
				panel("Cancelled — Caddy was not started.", "warn", false)
			} else {
				setC("failed", "Could not start Caddy — see Logs → Panel")
				panelLog.push("osascript: "+errText, "error")
				if len(errText) > 200 {
					errText = errText[:200]
				}
				panel(fmt.Sprintf("Starting Caddy failed: %s", errText), "error", true)
			}
			return
		}
	}

	setC("starting", "Waiting for Caddy to come up")
	for i := 0; i < 30; i++ {
		time.Sleep(500 * time.Millisecond)
		s := inspectCaddy()
		if s.admin && s.port {
			setC("running", fmt.Sprintf("Serving https://%s on :%d", cfg.DevHost, cfg.CaddyPort))
			panel("Caddy is running.", "ok", false)
			return
		}
	}
	tail := readTail(cfg.CaddyLog, 8192, 6)
	setC("failed", "Caddy did not come up — see Logs → Caddy")
	extra := tail.Error
	if len(tail.Lines) > 0 {
		extra = "Last log line: " + tail.Lines[len(tail.Lines)-1]
	}
	hint := ""
	if isLinux {
		hint = ` If the log mentions "permission denied" for :443, grant the capability once — see LINUX.md.`
	}
	panel(fmt.Sprintf("Caddy did not come up within 15 seconds. %s%s", extra, hint), "error", true)
}

// startCaddyDirect starts Caddy as this user — the Linux path. Binding
// On Linux, binding :443 needs the caddy binary to hold
// cap_net_bind_service (one setcap, see LINUX.md); Windows has no
// low-port restriction. No shell is involved anywhere on this path.
func startCaddyDirect() error {
	logf, err := os.OpenFile(cfg.CaddyLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer logf.Close()
	c := exec.Command(bin.caddy, "run", "--config", cfg.Caddyfile, "--pidfile", cfg.CaddyPidfile)
	c.Env = childEnv(nil)
	c.Stdout = logf
	c.Stderr = logf
	setDetached(c)
	if err := c.Start(); err != nil {
		return err
	}
	go func() { _ = c.Wait() }()
	return nil
}

// stillCaddy re-confirms, immediately before signalling, that a pid still
// runs a caddy binary — the same identity bar stillRepoVite sets for Vite.
// Guards against the pidfile outliving Caddy and the pid being reused.
func stillCaddy(pid int) bool {
	f := strings.Fields(psField(pid, "command"))
	if len(f) == 0 {
		return false
	}
	base := strings.Trim(f[0], `"`)
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	base = strings.ToLower(base)
	return base == "caddy" || base == "caddy.exe"
}

func waitCaddyDown(polls int) bool {
	for i := 0; i < polls; i++ {
		s := inspectCaddy()
		if !s.admin && !s.port {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

func caddyGracefulStop() bool {
	if bin.caddy != "" {
		r := runCmd(bin.caddy, []string{"stop", "--config", cfg.Caddyfile}, "", 20*time.Second)
		out := strings.TrimSpace(stripANSI(r.stdout + "\n" + r.stderr))
		if out != "" {
			level := "info"
			if r.code != 0 {
				level = "warn"
			}
			panelLog.push("caddy stop: "+strings.SplitN(out, "\n", 2)[0], level)
		}
	} else {
		client := &http.Client{Timeout: 5 * time.Second}
		if res, err := client.Post(cfg.CaddyAdmin+"/stop", "", nil); err == nil {
			res.Body.Close()
		}
	}
	return waitCaddyDown(20)
}

func stopCaddy() {
	caddy.mu.Lock()
	if caddy.busy {
		caddy.mu.Unlock()
		return
	}
	caddy.busy = true
	caddy.mu.Unlock()
	defer func() {
		caddy.mu.Lock()
		caddy.busy = false
		caddy.mu.Unlock()
	}()

	st := inspectCaddy()
	if !st.admin && !st.port {
		caddy.mu.Lock()
		if caddy.phase != "failed" {
			caddy.set("stopped", "Not running")
		}
		caddy.mu.Unlock()
		return
	}
	if st.port && !st.admin {
		panel(fmt.Sprintf("Port %d is in use by something that isn't Caddy — it was left alone. To see what it is: sudo lsof -nP -iTCP:%d -sTCP:LISTEN", cfg.CaddyPort, cfg.CaddyPort), "warn", false)
		return
	}
	caddy.mu.Lock()
	caddy.set("stopping", "Stopping Caddy")
	caddy.mu.Unlock()
	ok := caddyGracefulStop()
	if !ok {
		// Fallback: end only the pid from Caddy's own pidfile, re-checked to
		// still be a Caddy so a reused pid is never signalled. No kill by
		// name (pkill/taskkill /IM would reach Caddys that are not ours) and
		// no admin prompt (the password is for starting Caddy only).
		pid := 0
		if raw, err := os.ReadFile(cfg.CaddyPidfile); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		}
		if pid > 1 && stillCaddy(pid) {
			panel("Caddy did not respond to a graceful stop — ending it by its pidfile.", "warn", false)
			terminate(pid)
			ok = waitCaddyDown(20)
		}
	}
	caddy.mu.Lock()
	if ok {
		caddy.set("stopped", "Not running")
	} else {
		caddy.set("failed", "Could not stop Caddy")
	}
	caddy.mu.Unlock()
	if ok {
		panel("Caddy stopped.", "ok", false)
	} else {
		panel("Could not stop Caddy. In a Terminal, run: sudo pkill -x caddy", "error", true)
	}
}

func caddyStatus() partStatus {
	caddy.mu.Lock()
	busy := caddy.busy || caddy.phase == "starting" || caddy.phase == "stopping"
	st := partStatus{Phase: caddy.phase, Detail: caddy.detail, Since: caddy.since}
	caddy.mu.Unlock()
	if busy {
		return st
	}
	in := inspectCaddy()
	if in.admin && in.port {
		caddy.mu.Lock()
		if caddy.phase != "running" {
			caddy.set("running", fmt.Sprintf("Serving https://%s on :%d", cfg.DevHost, cfg.CaddyPort))
		}
		st = partStatus{Phase: "running", Detail: caddy.detail, Since: caddy.since}
		caddy.mu.Unlock()
		return st
	}
	if in.port && !in.admin {
		return partStatus{Phase: "conflict", Detail: fmt.Sprintf("Port %d is in use by something that isn't Caddy — left alone", cfg.CaddyPort)}
	}
	if in.admin && !in.port {
		return partStatus{Phase: "degraded", Detail: fmt.Sprintf("Caddy is up but nothing is listening on :%d — see Logs → Caddy", cfg.CaddyPort)}
	}
	caddy.mu.Lock()
	defer caddy.mu.Unlock()
	if caddy.phase == "failed" {
		return partStatus{Phase: "failed", Detail: caddy.detail, Since: caddy.since}
	}
	if caddy.phase != "stopped" {
		caddy.set("stopped", "Not running")
	}
	detail := caddy.detail
	if detail == "" {
		detail = "Not running"
	}
	return partStatus{Phase: "stopped", Detail: detail}
}
