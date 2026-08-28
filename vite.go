package main

// Vite lifecycle. The only processes ever killed here are the Vite we
// started (by its process group) or a Vite for this repo started elsewhere
// (identified by isRepoVite: a vite executable argument plus the repo path
// as a whole path segment). Anything else holding the port is reported and
// left alone.

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

type viteState struct {
	mu       sync.Mutex
	cmd      *exec.Cmd
	pid      int
	phase    string
	detail   string
	since    int64
	starting bool
}

var vite = viteState{phase: "stopped", detail: "Not running"}

func (v *viteState) set(phase, detail string) {
	v.phase = phase
	v.detail = detail
	v.since = time.Now().UnixMilli()
}

type viteInsp struct {
	kind string // free | ours | external | conflict
	pid  int
	cmd  string
}

var viteInspCache = struct {
	mu sync.Mutex
	at time.Time
	v  viteInsp
}{}

// isRepoVite reports whether cmdline is a Vite serving repoDir. Both tests
// are stricter than the old substring match, which would have marked a
// process like "invite" as killable, or matched a neighbouring checkout
// such as "…/my-app-old" when repoDir is "…/my-app".
func isRepoVite(cmdline, repoDir string) bool {
	return hasViteArg(cmdline) && hasPathSegment(cmdline, repoDir)
}

// hasViteArg: some argument's basename must be a vite executable. Vite
// shows up in ps output as ".../node_modules/.bin/vite" (basename "vite")
// or as node running ".../vite/bin/vite.js"; Windows adds vite.exe/.cmd.
func hasViteArg(cmdline string) bool {
	for _, arg := range strings.Fields(cmdline) {
		base := strings.Trim(arg, `"'`)
		if i := strings.LastIndexAny(base, `/\`); i >= 0 {
			base = base[i+1:]
		}
		switch strings.ToLower(base) {
		case "vite", "vite.js", "vite.mjs", "vite.cjs", "vite.exe", "vite.cmd":
			return true
		}
	}
	return false
}

// hasPathSegment: dir must appear in cmdline as a whole path, i.e. followed
// by a path separator, whitespace, a closing quote, or the end of the line.
func hasPathSegment(cmdline, dir string) bool {
	for from := 0; ; {
		i := strings.Index(cmdline[from:], dir)
		if i < 0 {
			return false
		}
		end := from + i + len(dir)
		if end == len(cmdline) || strings.ContainsRune("/\\ \t\"'", rune(cmdline[end])) {
			return true
		}
		from += i + 1
	}
}

func inspectVite(fresh bool) viteInsp {
	viteInspCache.mu.Lock()
	if !fresh && time.Since(viteInspCache.at) < 1500*time.Millisecond && !viteInspCache.at.IsZero() {
		v := viteInspCache.v
		viteInspCache.mu.Unlock()
		return v
	}
	viteInspCache.mu.Unlock()

	var value viteInsp
	if !tcpOpen(cfg.VitePort) {
		value = viteInsp{kind: "free"}
	} else {
		holders := portHolders(cfg.VitePort)
		if len(holders) == 0 {
			value = viteInsp{kind: "conflict", cmd: "a process your user cannot see (possibly running as root)"}
		} else {
			h := holders[0]
			cmd := psField(h.pid, "command")
			if cmd == "" {
				cmd = h.cmd
			}
			vite.mu.Lock()
			ourPid := 0
			if vite.cmd != nil && vite.cmd.Process != nil {
				ourPid = vite.cmd.Process.Pid
			}
			vite.mu.Unlock()
			switch {
			case ourPid != 0 && inSameTree(h.pid, ourPid):
				value = viteInsp{kind: "ours", pid: h.pid, cmd: cmd}
			case isRepoVite(cmd, cfg.RepoDir):
				value = viteInsp{kind: "external", pid: h.pid, cmd: cmd}
			default:
				value = viteInsp{kind: "conflict", pid: h.pid, cmd: cmd}
			}
		}
	}
	viteInspCache.mu.Lock()
	viteInspCache.at = time.Now()
	viteInspCache.v = value
	viteInspCache.mu.Unlock()
	return value
}

func invalidateViteInsp() {
	viteInspCache.mu.Lock()
	viteInspCache.at = time.Time{}
	viteInspCache.mu.Unlock()
}

// stillRepoVite re-confirms, immediately before signalling, that a pid still
// belongs to a Vite for this repo — guards against pid reuse between
// inspection and kill.
func stillRepoVite(pid int) bool {
	return isRepoVite(psField(pid, "command"), cfg.RepoDir)
}

func startVite() {
	vite.mu.Lock()
	if vite.starting {
		vite.mu.Unlock()
		return
	}
	if vite.cmd != nil {
		vite.mu.Unlock()
		panel("Vite is already running.", "info", false)
		return
	}
	vite.starting = true
	vite.mu.Unlock()
	defer func() {
		vite.mu.Lock()
		vite.starting = false
		vite.mu.Unlock()
	}()

	insp := inspectVite(true)
	if insp.kind == "conflict" {
		who := describeHolder(insp.pid, insp.cmd)
		vite.mu.Lock()
		vite.set("conflict", fmt.Sprintf("Port %d is in use by %s", cfg.VitePort, who))
		vite.mu.Unlock()
		panel(fmt.Sprintf("Port %d is in use by %s — that isn't Vite, so it was left alone. Stop it, then try again.", cfg.VitePort, who), "error", true)
		return
	}
	if insp.kind == "external" {
		vite.mu.Lock()
		vite.set("stopping", fmt.Sprintf("Replacing the Vite already on :%d", cfg.VitePort))
		vite.mu.Unlock()
		panel(fmt.Sprintf("Found a Vite for this repo already on :%d (pid %d) — stopping it and taking over.", cfg.VitePort, insp.pid), "warn", false)
		if stillRepoVite(insp.pid) && !terminate(insp.pid) {
			vite.mu.Lock()
			vite.set("failed", fmt.Sprintf("Could not stop the old Vite (pid %d)", insp.pid))
			vite.mu.Unlock()
			panel(fmt.Sprintf("Could not stop the old Vite (pid %d). Close the terminal it is running in, then try again.", insp.pid), "error", true)
			return
		}
		invalidateViteInsp()
	}

	if !fileExists(filepath.Join(cfg.RepoDir, "package.json")) {
		vite.mu.Lock()
		vite.set("failed", fmt.Sprintf("Repo not found at %s", cfg.RepoDir))
		vite.mu.Unlock()
		panel(fmt.Sprintf("Repo not found at %s — check repoDir in config.json.", cfg.RepoDir), "error", true)
		return
	}
	if bin.pnpm == "" {
		vite.mu.Lock()
		vite.set("failed", "pnpm not found")
		vite.mu.Unlock()
		panel(`pnpm was not found on your PATH. Open a Terminal, run "which pnpm", and if it prints nothing, install pnpm first.`, "error", true)
		return
	}

	// Dependencies: only reinstall when the lockfile changed since the last install we did.
	lockHash := hashFile(filepath.Join(cfg.RepoDir, "pnpm-lock.yaml"))
	if lockHash != "" && lockHash != state.LastInstalledLockHash {
		vite.mu.Lock()
		vite.set("installing", "Installing dependencies (pnpm-lock.yaml changed)")
		vite.mu.Unlock()
		panel("pnpm-lock.yaml changed since the last install — running pnpm install --frozen-lockfile first.", "info", false)
		code := runToLog(bin.pnpm, []string{"install", "--frozen-lockfile"}, cfg.RepoDir, viteLog)
		if code != 0 {
			vite.mu.Lock()
			vite.set("failed", "pnpm install failed — see Logs → Vite")
			vite.mu.Unlock()
			panel(fmt.Sprintf(`pnpm install failed (exit %d). Run "pnpm install" in the repo to see why, then try again.`, code), "error", true)
			return
		}
		state.LastInstalledLockHash = lockHash
		saveState(stateFile, state)
		panel("Dependencies are up to date.", "ok", false)
	}

	vite.mu.Lock()
	vite.set("starting", "Starting Vite")
	vite.mu.Unlock()
	viteLog.push(fmt.Sprintf("— pnpm %s --host 127.0.0.1 --port %d --strictPort  (cwd %s)", cfg.StartScript, cfg.VitePort, cfg.RepoDir), "info")

	c := exec.Command(bin.pnpm, cfg.StartScript, "--host", "127.0.0.1", "--port", strconv.Itoa(cfg.VitePort), "--strictPort")
	c.Dir = cfg.RepoDir
	c.Env = childEnv(map[string]string{"__VITE_ADDITIONAL_SERVER_ALLOWED_HOSTS": cfg.DevHost})
	setDetached(c) // own group — Ctrl+C in the panel's terminal must not reach it
	stdout, _ := c.StdoutPipe()
	stderr, _ := c.StderrPipe()
	if err := c.Start(); err != nil {
		vite.mu.Lock()
		vite.set("failed", fmt.Sprintf("Could not start pnpm: %v", err))
		vite.mu.Unlock()
		panel(fmt.Sprintf("Could not start pnpm: %v", err), "error", true)
		return
	}
	vite.mu.Lock()
	vite.cmd = c
	vite.pid = c.Process.Pid
	vite.mu.Unlock()

	var wg sync.WaitGroup
	pipeLines(stdout, viteLog, "info", &wg)
	pipeLines(stderr, viteLog, "warn", &wg)
	go func() {
		wg.Wait()
		err := c.Wait()
		vite.mu.Lock()
		if vite.cmd != c {
			vite.mu.Unlock()
			return
		}
		vite.cmd = nil
		vite.pid = 0
		wasStopping := vite.phase == "stopping"
		if wasStopping {
			vite.set("stopped", "Not running")
		} else {
			why := exitReason(err, c)
			vite.set("failed", fmt.Sprintf("Vite exited (%s) — see Logs → Vite", why))
		}
		vite.mu.Unlock()
		invalidateViteInsp()
		if wasStopping {
			panel("Vite stopped.", "ok", false)
		} else {
			panel(fmt.Sprintf("Vite stopped unexpectedly (%s). Open Logs → Vite for the reason.", exitReason(err, c)), "error", true)
		}
	}()

	for i := 0; i < 120; i++ {
		vite.mu.Lock()
		current := vite.cmd == c
		vite.mu.Unlock()
		if !current {
			return
		}
		time.Sleep(500 * time.Millisecond)
		if tcpOpen(cfg.VitePort) {
			vite.mu.Lock()
			if vite.cmd == c {
				vite.set("running", fmt.Sprintf("Serving on http://127.0.0.1:%d", cfg.VitePort))
			}
			vite.mu.Unlock()
			panel("Vite is running.", "ok", false)
			invalidateViteInsp()
			return
		}
	}
	vite.mu.Lock()
	if vite.cmd == c {
		vite.set("stopping", "Stopping Vite — it never opened its port")
		vite.mu.Unlock()
		killTree(c.Process.Pid, false)
		time.Sleep(1500 * time.Millisecond)
		killTree(c.Process.Pid, true)
		vite.mu.Lock()
		vite.set("failed", "Vite did not open its port within 60s — see Logs → Vite")
		vite.mu.Unlock()
		panel("Vite did not open its port within 60 seconds and was stopped. Open Logs → Vite for the reason.", "error", true)
		return
	}
	vite.mu.Unlock()
}

func exitReason(err error, c *exec.Cmd) string {
	if c.ProcessState != nil {
		if ws, ok := c.ProcessState.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return fmt.Sprintf("signal %s", ws.Signal())
		}
		return fmt.Sprintf("exit code %d", c.ProcessState.ExitCode())
	}
	if err != nil {
		return err.Error()
	}
	return "exit code 0"
}

// runToLog runs a command to completion, streaming its output into a ring.
func runToLog(name string, args []string, cwd string, r *ring) int {
	r.push(fmt.Sprintf("— %s %s", filepath.Base(name), strings.Join(args, " ")), "info")
	c := exec.Command(name, args...)
	c.Dir = cwd
	c.Env = childEnv(nil)
	stdout, _ := c.StdoutPipe()
	stderr, _ := c.StderrPipe()
	if err := c.Start(); err != nil {
		r.push(err.Error(), "error")
		return -1
	}
	var wg sync.WaitGroup
	pipeLines(stdout, r, "info", &wg)
	pipeLines(stderr, r, "warn", &wg)
	wg.Wait()
	if err := c.Wait(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		r.push(err.Error(), "error")
		return -1
	}
	return 0
}

func stopVite() {
	vite.mu.Lock()
	c := vite.cmd
	if c != nil {
		vite.set("stopping", "Stopping Vite")
		vite.mu.Unlock()
		killTree(c.Process.Pid, false)
		for i := 0; i < 20; i++ {
			time.Sleep(250 * time.Millisecond)
			vite.mu.Lock()
			done := vite.cmd != c
			vite.mu.Unlock()
			if done {
				return
			}
		}
		killTree(c.Process.Pid, true)
		for i := 0; i < 8; i++ {
			time.Sleep(250 * time.Millisecond)
			vite.mu.Lock()
			done := vite.cmd != c
			vite.mu.Unlock()
			if done {
				return
			}
		}
		return
	}
	vite.mu.Unlock()

	insp := inspectVite(true)
	switch insp.kind {
	case "external":
		vite.mu.Lock()
		vite.set("stopping", "Stopping the Vite started elsewhere")
		vite.mu.Unlock()
		ok := !stillRepoVite(insp.pid) || terminate(insp.pid)
		invalidateViteInsp()
		vite.mu.Lock()
		if ok {
			vite.set("stopped", "Not running")
		} else {
			vite.set("failed", fmt.Sprintf("Could not stop Vite (pid %d)", insp.pid))
		}
		vite.mu.Unlock()
		if ok {
			panel(fmt.Sprintf("Stopped the Vite that was started outside this panel (pid %d).", insp.pid), "ok", false)
		} else {
			panel(fmt.Sprintf("Could not stop Vite (pid %d). Close the terminal it is running in.", insp.pid), "error", true)
		}
	case "conflict":
		panel(fmt.Sprintf("Port %d is in use by %s — that isn't Vite, so it was left alone.", cfg.VitePort, describeHolder(insp.pid, insp.cmd)), "warn", false)
	default:
		vite.mu.Lock()
		if vite.phase != "failed" {
			vite.set("stopped", "Not running")
		}
		vite.mu.Unlock()
	}
}

type partStatus struct {
	Phase  string `json:"phase"`
	Detail string `json:"detail"`
	Pid    int    `json:"pid,omitempty"`
	Since  int64  `json:"since,omitempty"`
}

func viteStatus() partStatus {
	vite.mu.Lock()
	busyPhase := vite.phase == "installing" || vite.phase == "starting" || vite.phase == "stopping"
	running := vite.cmd != nil
	st := partStatus{Phase: vite.phase, Detail: vite.detail, Pid: vite.pid, Since: vite.since}
	vite.mu.Unlock()

	if running || busyPhase {
		if running && st.Phase == "running" && !tcpOpen(cfg.VitePort) {
			return partStatus{Phase: "degraded", Detail: fmt.Sprintf("Vite is running but :%d is not answering — see Logs → Vite", cfg.VitePort), Pid: st.Pid, Since: st.Since}
		}
		return st
	}
	insp := inspectVite(false)
	switch insp.kind {
	case "external":
		return partStatus{Phase: "external", Detail: fmt.Sprintf("Running, but started outside this panel (pid %d). Stop works; Start replaces it.", insp.pid), Pid: insp.pid}
	case "conflict":
		return partStatus{Phase: "conflict", Detail: fmt.Sprintf("Port %d is in use by %s — not Vite, so it is left alone", cfg.VitePort, describeHolder(insp.pid, insp.cmd))}
	}
	if st.Phase == "failed" {
		return st
	}
	return partStatus{Phase: "stopped", Detail: "Not running"}
}
