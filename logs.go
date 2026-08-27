package main

// In-memory log rings, the panel event log, and macOS notifications.

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

type logEntry struct {
	I     int64  `json:"i"`
	T     int64  `json:"t"`
	Level string `json:"level"`
	Text  string `json:"text"`
}

type ring struct {
	mu    sync.Mutex
	max   int
	next  int64
	items []logEntry
}

func newRing(max int) *ring {
	return &ring{max: max, next: 1}
}

func (r *ring) push(text, level string) logEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	e := logEntry{I: r.next, T: time.Now().UnixMilli(), Level: level, Text: text}
	r.next++
	r.items = append(r.items, e)
	if len(r.items) > r.max {
		r.items = r.items[1:]
	}
	return e
}

func (r *ring) since(i int64) []logEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []logEntry{}
	for _, e := range r.items {
		if e.I > i {
			out = append(out, e)
		}
	}
	return out
}

func (r *ring) latest() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.next - 1
}

var (
	viteLog  = newRing(1000)
	panelLog = newRing(500)
)

var ansiRe = regexp.MustCompile(`\x1B\[[0-?]*[ -/]*[@-~]`)

func stripANSI(s string) string { return ansiRe.ReplaceAllString(s, "") }

var ctrlRe = regexp.MustCompile("[\x00-\x08\x0b-\x1f\x7f]")

// stripControl removes ANSI sequences and any remaining control bytes — for
// process-derived text (argv, paths) that reaches the operator's terminal.
func stripControl(s string) string { return ctrlRe.ReplaceAllString(stripANSI(s), " ") }

// pipeLines feeds each line of a child's output into a ring, ANSI-stripped.
// Runs until the stream closes; call wg.Done via the returned completion.
func pipeLines(rc io.Reader, r *ring, level string, wg *sync.WaitGroup) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		sc := bufio.NewScanner(rc)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			line := strings.TrimRight(stripANSI(sc.Text()), " \t")
			if line != "" {
				r.push(line, level)
			}
		}
	}()
}

var notifySanitiseRe = regexp.MustCompile(`[^\w\s.,:;()\-/'’—–]`)
var spacesRe = regexp.MustCompile(`\s+`)

func notify(msg string) {
	if !cfg.Notifications {
		return
	}
	// Only plain characters reach the AppleScript string literal.
	safe := notifySanitiseRe.ReplaceAllString(msg, " ")
	safe = strings.TrimSpace(spacesRe.ReplaceAllString(safe, " "))
	if len(safe) > 160 {
		safe = safe[:160]
	}
	title := notifySanitiseRe.ReplaceAllString(cfg.Brand, " ")
	var c *exec.Cmd
	if isMac {
		c = exec.Command("osascript", "-e", fmt.Sprintf(`display notification "%s" with title "%s"`, safe, title))
	} else if ns := which("notify-send"); ns != "" {
		c = exec.Command(ns, title, safe) // argv only — nothing to quote
	} else {
		return
	}
	_ = c.Start()
	go func() { _ = c.Wait() }() // notifications are best-effort
}

// panel records a user-visible event. level: info | ok | warn | error.
func panel(text, level string, notifyUser bool) logEntry {
	stamp := time.Now().Format("15:04:05")
	fmt.Printf("%s  %-5s  %s\n", stamp, level, text)
	e := panelLog.push(text, level)
	if notifyUser {
		notify(text)
	}
	return e
}

func init() {
	// If the Terminal window goes away, writes to stdout fail; never crash on that.
	_ = os.Stdout
}
