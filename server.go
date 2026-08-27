package main

// The HTTP layer. Security charter (see CLAUDE.md):
//   1. Binds to 127.0.0.1 only. Never 0.0.0.0, never a hostname.
//   2. Ephemeral per-launch token, held only in memory and in the URL the
//      panel opens. Every request needs the right Host header (blocks DNS
//      rebinding) and the token (X-Panel-Token header, or ?t= for the page).
//      POSTs must also pass the Origin / Sec-Fetch-Site check and be JSON.
//      The only unauthenticated routes are /api/ping (returns nothing
//      secret) and POST /api/reopen (lets a second launch pop the page;
//      Sec-Fetch-Site-guarded so a web page cannot trigger it).
//   3. Actions are a fixed allow-list. Nothing from a request ever reaches
//      a command line.

import (
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed public/index.html
var pageHTML string

// newToken mints a human-readable access key: six words from the EFF
// short list, e.g. "acorn-lilac-vivid-crane-ozone-tulip". That is ~62 bits
// of entropy — combined with the wrong-key throttle below, far beyond any
// loopback brute force — and far friendlier to read, say, or retype than
// 64 hex characters.
func newToken() string {
	words := make([]string, 6)
	max := big.NewInt(int64(len(wordList)))
	for i := range words {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			fatal(fmt.Sprintf("Could not generate an access token: %v", err))
		}
		words[i] = wordList[n.Int64()]
	}
	return strings.Join(words, "-")
}

// Wrong-key throttle: after repeated failures, wrong keys are refused for
// a while. Correct keys are never delayed, so a hostile local process
// cannot lock the real user out — only its own guessing.
var badKeys = struct {
	mu    sync.Mutex
	times []time.Time
}{}

func keyThrottled() bool {
	badKeys.mu.Lock()
	defer badKeys.mu.Unlock()
	cutoff := time.Now().Add(-10 * time.Minute)
	kept := badKeys.times[:0]
	for _, t := range badKeys.times {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	badKeys.times = kept
	return len(badKeys.times) >= 20
}

func noteBadKey() {
	badKeys.mu.Lock()
	badKeys.times = append(badKeys.times, time.Now())
	badKeys.mu.Unlock()
}

func safeEqual(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func sendJSON(w http.ResponseWriter, code int, body any) {
	writeHead(w, "application/json")
	w.WriteHeader(code)
	raw, _ := json.Marshal(body)
	_, _ = w.Write(raw)
}

func sendHTML(w http.ResponseWriter, code int, body string) {
	writeHead(w, "text/html")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, body)
}

func writeHead(w http.ResponseWriter, contentType string) {
	h := w.Header()
	h.Set("Content-Type", contentType+"; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; img-src data:; base-uri 'none'; form-action 'none'")
}

type errBody struct {
	Error string `json:"error"`
}

var reopenMu sync.Mutex
var lastReopen time.Time

// reopenAllowed rate-limits /api/reopen — it is unauthenticated, so a local
// process must not be able to spawn browser windows in a loop.
func reopenAllowed() bool {
	reopenMu.Lock()
	defer reopenMu.Unlock()
	if time.Since(lastReopen) < 3*time.Second {
		return false
	}
	lastReopen = time.Now()
	return true
}

func actions() map[string]func() {
	return map[string]func(){
		"start-vite":  startVite,
		"stop-vite":   stopVite,
		"start-caddy": startCaddy,
		"stop-caddy":  stopCaddy,
		"start-all": func() {
			done := make(chan struct{})
			go func() { startCaddy(); close(done) }()
			startVite()
			<-done
		},
		"stop-all": func() {
			done := make(chan struct{})
			go func() { stopCaddy(); close(done) }()
			stopVite()
			<-done
		},
		"open-site": func() {
			openURL("https://" + cfg.DevHost)
			panel(fmt.Sprintf("Opening https://%s.", cfg.DevHost), "info", false)
		},
		"quit": func() { shutdown("quit from the page") },
	}
}

// tokenlessPage is what a visitor without a valid access key sees. It
// explains why (a fresh key is minted each launch) and offers a one-click
// recovery: ask the running panel to open a fresh, keyed page itself. The
// key never travels through this unauthenticated route.
func tokenlessPage(stale bool) string {
	headline := "This link is missing its access key"
	explain := "The panel mints a fresh access key every time it starts, so the page only opens from a link that carries it."
	if stale {
		headline = "This link is from an earlier launch"
		explain = "The panel mints a fresh access key every time it starts, so old links and bookmarks stop working on purpose."
	}
	return fmt.Sprintf(`<!doctype html><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light dark"><title>%s · local dev</title><body style="font:16px/1.5 -apple-system,system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem"><h1 style="font-size:1.25rem">%s</h1><p>%s</p><p><button id="go" style="font:inherit;font-weight:600;padding:12px 20px;border-radius:10px;border:1px solid rgba(127,127,127,.4);background:#2F6FD6;color:#fff;cursor:pointer">Open the panel</button></p><p id="note" style="min-height:1.5em;opacity:.7"></p><p style="font-size:13px;opacity:.7">If nothing happens: the full link is printed in the panel's terminal window (it looks like <code>http://127.0.0.1:%d/?t=…</code>), or run <strong>pilotlamp</strong> again — a second launch reopens the page too.</p><script>document.getElementById('go').addEventListener('click',async()=>{const n=document.getElementById('note');n.textContent='Asking the panel to open a fresh page…';try{const r=await fetch('/api/reopen',{method:'POST'});const j=await r.json();if(j.ok&&j.opened!==false){n.textContent='Done — a fresh page is opening. You can close this tab.';}else if(j.ok){n.textContent='The panel cannot open a browser from where it runs — copy the full link from its terminal or log.';}else{n.textContent='That did not work — use the link from the terminal window.';}}catch(e){n.textContent='Could not reach the panel — is it still running?';}});</script></body>`, html.EscapeString(cfg.Brand), headline, explain, cfg.PanelPort)
}

func handler(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			panel(fmt.Sprintf("Request error: %v", rec), "error", false)
			sendJSON(w, 500, errBody{"internal error"})
		}
	}()

	allowedHosts := map[string]bool{
		fmt.Sprintf("127.0.0.1:%d", cfg.PanelPort): true,
		fmt.Sprintf("localhost:%d", cfg.PanelPort): true,
	}
	allowedOrigins := map[string]bool{
		fmt.Sprintf("http://127.0.0.1:%d", cfg.PanelPort): true,
		fmt.Sprintf("http://localhost:%d", cfg.PanelPort): true,
	}

	// 1) Host header must be us (blocks DNS rebinding).
	if !allowedHosts[r.Host] {
		sendJSON(w, 421, errBody{"wrong host"})
		return
	}

	// 2) Unauthenticated, secret-free liveness ping (lets a second launch find us).
	if r.Method == "GET" && r.URL.Path == "/api/ping" {
		sendJSON(w, 200, map[string]string{"app": appID})
		return
	}

	// 2b) Reopen: a second launch asks the running panel to open its own page.
	// No token (the second launch cannot know it), but Sec-Fetch-Site-guarded
	// so no web page can trigger it, and it does nothing but open the browser.
	if r.Method == "POST" && r.URL.Path == "/api/reopen" {
		// "same-origin" is allowed so the tokenless 403 page's button works —
		// only a page served by this panel can be same-origin.
		if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "none" && sfs != "same-origin" {
			sendJSON(w, 403, errBody{"cross-site request"})
			return
		}
		if !reopenAllowed() {
			sendJSON(w, 200, map[string]bool{"ok": true}) // recently reopened — do not spawn another browser
			return
		}
		canOpen := openCommand(panelURL()) != nil
		if canOpen {
			openPanel(false)
			panel("Reopening the panel page.", "info", false)
		}
		sendJSON(w, 200, map[string]any{"ok": true, "opened": canOpen})
		return
	}

	// 3) The page itself: token in the query string.
	if r.Method == "GET" && r.URL.Path == "/" {
		if !safeEqual(r.URL.Query().Get("t"), token) {
			if r.URL.Query().Has("t") {
				noteBadKey()
			}
			sendHTML(w, 403, tokenlessPage(r.URL.Query().Has("t")))
			return
		}
		sendHTML(w, 200, pageHTML)
		return
	}

	// 4) API: token header on everything. Wrong keys are throttled; the
	// correct key is never delayed.
	if !safeEqual(r.Header.Get("X-Panel-Token"), token) {
		if keyThrottled() {
			time.Sleep(250 * time.Millisecond)
			sendJSON(w, 429, errBody{"too many wrong keys — wait a few minutes"})
			return
		}
		if r.Header.Get("X-Panel-Token") != "" {
			noteBadKey()
		}
		sendJSON(w, 401, errBody{"missing or wrong token"})
		return
	}

	if r.Method == "GET" && r.URL.Path == "/api/status" {
		sendJSON(w, 200, fullStatus())
		return
	}

	if r.Method == "GET" && r.URL.Path == "/api/sessions" {
		sendJSON(w, 200, sessions())
		return
	}

	if r.Method == "GET" && r.URL.Path == "/api/logs" {
		source := r.URL.Query().Get("source")
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		switch source {
		case "vite", "panel":
			ringFor := map[string]*ring{"vite": viteLog, "panel": panelLog}[source]
			sendJSON(w, 200, map[string]any{"items": ringFor.since(since), "latest": ringFor.latest()})
		case "caddy":
			tail := readTail(cfg.CaddyLog, 65536, 300)
			out := map[string]any{"file": cfg.CaddyLog}
			if tail.Error != "" {
				out["error"] = tail.Error
			} else {
				out["lines"] = tail.Lines
			}
			sendJSON(w, 200, out)
		default:
			sendJSON(w, 400, errBody{"unknown log source"})
		}
		return
	}

	if r.Method == "POST" && r.URL.Path == "/api/action" {
		// 5) Same-origin only, JSON only, fixed action names only.
		if origin := r.Header.Get("Origin"); origin != "" && !allowedOrigins[origin] {
			sendJSON(w, 403, errBody{"wrong origin"})
			return
		}
		if sfs := r.Header.Get("Sec-Fetch-Site"); sfs != "" && sfs != "same-origin" && sfs != "none" {
			sendJSON(w, 403, errBody{"cross-site request"})
			return
		}
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			sendJSON(w, 415, errBody{"send JSON"})
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
		if err != nil {
			sendJSON(w, 400, errBody{"body too large"})
			return
		}
		var body struct {
			Action string `json:"action"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			sendJSON(w, 400, errBody{"bad JSON"})
			return
		}
		act, ok := actions()[body.Action]
		if !ok {
			sendJSON(w, 400, errBody{"unknown action"})
			return
		}
		go func(name string) {
			defer func() {
				if rec := recover(); rec != nil {
					panel(fmt.Sprintf("%s failed: %v", name, rec), "error", true)
				}
			}()
			act()
		}(body.Action)
		sendJSON(w, 202, map[string]any{"ok": true, "action": body.Action})
		return
	}

	sendJSON(w, 404, errBody{"not found"})
}
