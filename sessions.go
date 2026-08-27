package main

// The Sessions ledger: which Claude Code and Cursor sessions exist on this
// Mac, whether they are running, and which local servers ("services") each
// one is holding open. Strictly read-only — this file inspects with ps and
// lsof and must never gain the power to kill anything.

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type portInfo struct {
	Port int    `json:"port"`
	Pid  int    `json:"pid"`
	Cmd  string `json:"cmd"`
	Cwd  string `json:"cwd,omitempty"`
}

type claudeSession struct {
	Project    string     `json:"project"`
	Running    bool       `json:"running"`
	Pid        int        `json:"pid,omitempty"`
	Started    int64      `json:"started,omitempty"`
	LastActive int64      `json:"lastActive,omitempty"`
	Note       string     `json:"note,omitempty"`
	Ports      []portInfo `json:"ports"`
}

type cursorInfo struct {
	Running  bool       `json:"running"`
	Started  int64      `json:"started,omitempty"`
	Sessions int        `json:"sessions"`
	Ports    []portInfo `json:"ports"`
}

type sessionsPayload struct {
	At     int64           `json:"at"`
	Claude []claudeSession `json:"claude"`
	Cursor cursorInfo      `json:"cursor"`
	Others []portInfo      `json:"others"`
}

var sessCache = struct {
	mu sync.Mutex
	at time.Time
	v  sessionsPayload
}{}

func sessions() sessionsPayload {
	sessCache.mu.Lock()
	if !sessCache.at.IsZero() && time.Since(sessCache.at) < 8*time.Second {
		v := sessCache.v
		sessCache.mu.Unlock()
		return v
	}
	sessCache.mu.Unlock()
	v := collectSessions()
	sessCache.mu.Lock()
	sessCache.at = time.Now()
	sessCache.v = v
	sessCache.mu.Unlock()
	return v
}

type procRow struct {
	pid, ppid int
	started   int64
	command   string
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

// cwds fetches the working directory of several pids in one lsof call.
func cwds(pids []int) map[int]string {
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

type listener struct {
	pid  int
	port int
	cmd  string
}

func allListeners() []listener {
	r := runCmd("lsof", []string{"-nP", "-iTCP", "-sTCP:LISTEN", "-Fpcn"}, "", 10*time.Second)
	var out []listener
	pid, cmd := 0, ""
	seen := map[string]bool{}
	for _, line := range strings.Split(r.stdout, "\n") {
		if len(line) < 2 {
			continue
		}
		switch line[0] {
		case 'p':
			pid, _ = strconv.Atoi(line[1:])
			cmd = ""
		case 'c':
			cmd = line[1:]
		case 'n':
			addr := line[1:]
			i := strings.LastIndexByte(addr, ':')
			if i < 0 {
				continue
			}
			port, err := strconv.Atoi(addr[i+1:])
			if err != nil {
				continue
			}
			key := strconv.Itoa(pid) + ":" + strconv.Itoa(port)
			if !seen[key] {
				seen[key] = true
				out = append(out, listener{pid: pid, port: port, cmd: cmd})
			}
		}
	}
	return out
}

var claudeCmdRe = regexp.MustCompile(`(^|/)claude( |$)`)

func isClaudeCmd(c string) bool  { return claudeCmdRe.MatchString(c) }
func isCursorCmd(c string) bool  { return strings.Contains(c, "Cursor.app") }
func isDevServerCmd(c string) bool {
	base := c
	if f := strings.Fields(c); len(f) > 0 {
		base = filepath.Base(f[0])
	}
	switch base {
	case "node", "npm", "pnpm", "yarn", "bun", "deno", "tsx", "vite", "python", "python3", "go", "ruby":
		return true
	}
	return false
}

// ancestorKind walks up the process tree and reports the first interesting
// ancestor: the pid of a claude session, "cursor", "panel" (us), or nothing.
func ancestorKind(pid int, ps map[int]procRow, self int) (string, int) {
	for hops := 0; hops < 20; hops++ {
		row, ok := ps[pid]
		if !ok || pid <= 1 {
			return "", 0
		}
		if pid == self {
			return "panel", pid
		}
		if isClaudeCmd(row.command) {
			return "claude", pid
		}
		if isCursorCmd(row.command) {
			return "cursor", pid
		}
		pid = row.ppid
	}
	return "", 0
}

// decodeProjectSlug turns a ~/.claude/projects directory name like
// "-Users-jane-code-my-app" back into a path. Dashes are ambiguous
// (separator or part of a name), so try separators first and check the disk.
func decodeProjectSlug(slug string) string {
	parts := strings.Split(strings.TrimPrefix(slug, "-"), "-")
	if len(parts) == 0 {
		return ""
	}
	budget := 512 // hard cap on Stat calls — a pathological slug must not stall the collector
	var try func(i int, cur string) string
	try = func(i int, cur string) string {
		if budget <= 0 {
			return ""
		}
		budget--
		if i == len(parts) {
			if st, err := os.Stat(cur); err == nil && st.IsDir() {
				return cur
			}
			return ""
		}
		if st, err := os.Stat(cur); err != nil || !st.IsDir() {
			// dead prefix as a directory — only joining with '-' can save it
		} else if r := try(i+1, cur+"/"+parts[i]); r != "" {
			return r
		}
		if r := try(i+1, cur+"-"+parts[i]); r != "" {
			return r
		}
		return ""
	}
	return try(1, "/"+parts[0])
}

func newestMtime(dir string) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var newest int64
	for _, e := range entries {
		if info, err := e.Info(); err == nil {
			if m := info.ModTime().UnixMilli(); m > newest {
				newest = m
			}
		}
	}
	return newest
}

func collectSessions() sessionsPayload {
	ps := psSnapshot()
	self := os.Getpid()

	// Running claude sessions and the Cursor app.
	var claudePids []int
	cursor := cursorInfo{Ports: []portInfo{}}
	for pid, row := range ps {
		if isClaudeCmd(row.command) {
			claudePids = append(claudePids, pid)
		}
		if strings.HasSuffix(row.command, "/Contents/MacOS/Cursor") {
			cursor.Running = true
			if cursor.Started == 0 || row.started < cursor.Started {
				cursor.Started = row.started
			}
		}
	}
	sort.Ints(claudePids)

	// Listeners, their owners and working directories.
	listeners := allListeners()
	var wantCwd []int
	wantCwd = append(wantCwd, claudePids...)
	for _, l := range listeners {
		wantCwd = append(wantCwd, l.pid)
	}
	dirs := cwds(wantCwd)

	byClaude := map[int][]portInfo{}
	var others []portInfo
	for _, l := range listeners {
		kind, owner := ancestorKind(l.pid, ps, self)
		info := portInfo{Port: l.port, Pid: l.pid, Cmd: l.cmd, Cwd: shortenHome(dirs[l.pid])}
		switch kind {
		case "panel":
			// Vite/Caddy under this panel already have their own cards.
		case "claude":
			byClaude[owner] = append(byClaude[owner], info)
		case "cursor":
			cursor.Ports = append(cursor.Ports, info)
		default:
			if isDevServerCmd(ps[l.pid].command) {
				others = append(others, info)
			}
		}
	}

	// Claude sessions hosted inside Cursor.
	running := map[string]claudeSession{}
	for _, pid := range claudePids {
		project := shortenHome(dirs[pid])
		note := ""
		if kind, _ := ancestorKind(ps[pid].ppid, ps, self); kind == "cursor" {
			note = "inside Cursor"
			cursor.Sessions++
		}
		s := claudeSession{
			Project: project, Running: true, Pid: pid,
			Started: ps[pid].started, Note: note,
			Ports: byClaude[pid],
		}
		if s.Ports == nil {
			s.Ports = []portInfo{}
		}
		// Keep the longest-running session if two share a project dir.
		if prev, ok := running[project]; !ok || s.Started < prev.Started {
			running[project] = s
		} else {
			prev.Note = strings.TrimPrefix(prev.Note+" · +1 more in this project", " · ")
			running[project] = prev
		}
	}

	// Known projects from ~/.claude/projects, running or not.
	var sessionsOut []claudeSession
	seen := map[string]bool{}
	projRoot := filepath.Join(home, ".claude", "projects")
	if entries, err := os.ReadDir(projRoot); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			project := shortenHome(decodeProjectSlug(e.Name()))
			if project == "" {
				project = e.Name()
			}
			last := newestMtime(filepath.Join(projRoot, e.Name()))
			if s, ok := running[project]; ok {
				s.LastActive = last
				sessionsOut = append(sessionsOut, s)
			} else {
				sessionsOut = append(sessionsOut, claudeSession{Project: project, LastActive: last, Ports: []portInfo{}})
			}
			seen[project] = true
		}
	}
	for project, s := range running {
		if !seen[project] {
			sessionsOut = append(sessionsOut, s)
		}
	}
	sort.Slice(sessionsOut, func(i, j int) bool {
		if sessionsOut[i].Running != sessionsOut[j].Running {
			return sessionsOut[i].Running
		}
		return sessionsOut[i].LastActive > sessionsOut[j].LastActive
	})
	if len(sessionsOut) > 20 {
		sessionsOut = sessionsOut[:20]
	}
	sort.Slice(others, func(i, j int) bool { return others[i].Port < others[j].Port })

	return sessionsPayload{At: time.Now().UnixMilli(), Claude: sessionsOut, Cursor: cursor, Others: others}
}

func shortenHome(p string) string {
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+"/") {
		return "~" + p[len(home):]
	}
	return p
}
