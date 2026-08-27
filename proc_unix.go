//go:build !windows

package main

// Unix (macOS + Linux) process control and inspection. The Windows
// counterparts live in proc_windows.go — keep the two files in step.

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Executable name suffixes tried by which().
var execExts = []string{""}

func hostsPath() string { return "/etc/hosts" }

// setDetached puts the child in its own process group so Ctrl+C in the
// panel's terminal does not reach it; we stop it ourselves.
func setDetached(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killTree signals the child's whole process group. Only ever called on
// processes this panel started.
func killTree(pid int, force bool) {
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	_ = syscall.Kill(-pid, sig) // already gone is fine
}

func alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// terminate: SIGTERM, wait, then SIGKILL. Only ever called on processes
// identified as Vite or on Caddy's own pidfile pid.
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

// inSameTree reports whether pid belongs to the process tree rooted at the
// child we started (identified on Unix by its process group).
func inSameTree(pid, rootPid int) bool {
	pgid, _ := strconv.Atoi(psField(pid, "pgid"))
	return rootPid != 0 && pgid == rootPid
}

func psSnapshot() map[int]procRow {
	r := runCmd("ps", []string{"-axo", "pid=,ppid=,etime=,command="}, "", 10*time.Second)
	out := map[int]procRow{}
	for _, line := range strings.Split(r.stdout, "\n") {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		pid, e1 := strconv.Atoi(f[0])
		ppid, e2 := strconv.Atoi(f[1])
		if e1 != nil || e2 != nil {
			continue
		}
		out[pid] = procRow{pid: pid, ppid: ppid, started: etimeToStarted(f[2]), command: stripControl(strings.Join(f[3:], " "))}
	}
	return out
}

// etime is [[dd-]hh:]mm:ss
func etimeToStarted(etime string) int64 {
	days := 0
	if i := strings.IndexByte(etime, '-'); i >= 0 {
		days, _ = strconv.Atoi(etime[:i])
		etime = etime[i+1:]
	}
	parts := strings.Split(etime, ":")
	secs := 0
	for _, p := range parts {
		n, _ := strconv.Atoi(p)
		secs = secs*60 + n
	}
	secs += days * 86400
	return time.Now().Add(-time.Duration(secs) * time.Second).UnixMilli()
}

// procCwds fetches the working directory of several pids in one lsof call.
func procCwds(pids []int) map[int]string {
	if len(pids) == 0 {
		return nil
	}
	strs := make([]string, len(pids))
	for i, p := range pids {
		strs[i] = strconv.Itoa(p)
	}
	r := runCmd("lsof", []string{"-a", "-p", strings.Join(strs, ","), "-d", "cwd", "-Fn"}, "", 10*time.Second)
	out := map[int]string{}
	cur := 0
	for _, line := range strings.Split(r.stdout, "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			cur, _ = strconv.Atoi(line[1:])
		case 'n':
			if cur != 0 {
				out[cur] = line[1:]
			}
		}
	}
	return out
}

// openCommand returns the command that opens target (a URL or file) in the
// user's browser, or nil if no opener exists.
func openCommand(target string) *exec.Cmd {
	if isMac {
		args := []string{target}
		if cfg.Browser != "" {
			args = []string{"-a", cfg.Browser, target}
		}
		return exec.Command("open", args...)
	}
	opener := ""
	if cfg.Browser != "" {
		opener = which(cfg.Browser)
	}
	if opener == "" {
		opener = which("xdg-open")
	}
	if opener == "" {
		return nil
	}
	return exec.Command(opener, target)
}

// notifyCommand returns the command that raises a desktop notification, or
// nil if the platform has none. Inputs are already sanitised by notify().
func notifyCommand(title, body string) *exec.Cmd {
	if isMac {
		return exec.Command("osascript", "-e", fmt.Sprintf(`display notification "%s" with title "%s"`, body, title))
	}
	if ns := which("notify-send"); ns != "" {
		return exec.Command(ns, title, body) // argv only — nothing to quote
	}
	return nil
}
