package main

// pilotlamp — a local-dev panel as a single Go binary.
// Starts/stops Vite and Caddy for local front-end work and shows their state
// on a small local web page. See CLAUDE.md for the safety charter.

import (
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

const appID = "pilotlamp"
const version = "0.5.1"

var (
	isMac      = runtime.GOOS == "darwin"
	isLinux    = runtime.GOOS == "linux"
	isWindows  = runtime.GOOS == "windows"
	home, _    = os.UserHomeDir()
	cfg        Config
	state      State
	stateFile  string
	searchPath string
	token      string
	noBrowser  bool
	bin        struct{ pnpm, caddy string }
)

func panelURL() string {
	return fmt.Sprintf("http://127.0.0.1:%d/?t=%s", cfg.PanelPort, token)
}

// openURL opens url in the user's browser. No -no-browser check here:
// that flag silences only the automatic open at startup — explicit
// requests (the page's reopen button, a second launch, the open-site
// action) must always work.
func openURL(url string) {
	c := openCommand(url)
	if c == nil {
		panel(fmt.Sprintf("Open %s in your browser.", url), "info", false)
		return
	}
	if err := c.Start(); err != nil {
		panel(fmt.Sprintf("Could not open the browser: %v", err), "error", false)
		return
	}
	go func() {
		if err := c.Wait(); err != nil {
			if cfg.Browser != "" {
				panel(fmt.Sprintf(`Could not open with "%s" — check the browser setting in config.json.`, cfg.Browser), "error", false)
			} else {
				panel("Could not open your default browser.", "error", false)
			}
		}
	}()
}

var shutdownOnce sync.Once

func shutdown(reason string) {
	shutdownOnce.Do(func() {
		suffix := ""
		if cfg.StopOnQuit {
			suffix = " — stopping Vite and Caddy first"
		}
		panel(fmt.Sprintf("Shutting down (%s)%s.", reason, suffix), "info", false)
		if cfg.StopOnQuit {
			done := make(chan struct{})
			go func() {
				var wg sync.WaitGroup
				wg.Add(2)
				go func() { defer wg.Done(); stopVite() }()
				go func() { defer wg.Done(); stopCaddy() }()
				wg.Wait()
				close(done)
			}()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
			}
		}
		os.Exit(0)
	})
}

func main() {
	configPath := flag.String("config", "", "path to config.json (default: $PILOTLAMP_CONFIG, then next to the binary, then ~/.pilotlamp/config.json)")
	flag.BoolVar(&noBrowser, "no-browser", false, "do not open the browser at startup; explicit opens (the page's button, a second launch, open-site) still work")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Printf("%s %s\n", appID, version)
		return
	}

	cfg = loadConfig(configFile(*configPath))
	stateFile = filepath.Join(filepath.Dir(cfg.Caddyfile), "pilotlamp-state.json")
	state = loadState(stateFile)
	searchPath = resolvePath()
	bin.pnpm = which("pnpm")
	bin.caddy = which("caddy")
	token = newToken()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		s := <-sig
		shutdown(s.String())
	}()

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", cfg.PanelPort))
	if err != nil {
		if strings.Contains(err.Error(), "address already in use") {
			handleSecondLaunch()
			return
		}
		fatal(fmt.Sprintf("Could not start the panel: %v", err))
	}

	orNotFound := func(p string) string {
		if p == "" {
			return "NOT FOUND"
		}
		return p
	}
	stopNote := ""
	if cfg.StopOnQuit {
		stopNote = " and both servers"
	}
	fmt.Printf("\n%s panel (pilotlamp)\n  %s\n\n  repo      %s\n  pnpm      %s\n  caddy     %s\n  Caddyfile %s\n\nLeave this window open. Ctrl+C stops the panel%s.\n\n",
		cfg.Brand, panelURL(), cfg.RepoDir, orNotFound(bin.pnpm), orNotFound(bin.caddy), cfg.Caddyfile, stopNote)
	panel("Panel started.", "info", false)
	openPanel(true)

	// Requests are small JSON or static files and actions run in their own
	// goroutines, so tight read timeouts cannot cut anything legitimate off.
	// No WriteTimeout: log responses can be slow on a loaded machine.
	srv := &http.Server{
		Handler:           http.HandlerFunc(handler),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		fatal(fmt.Sprintf("The panel stopped unexpectedly: %v", err))
	}
}

// openPanel opens the panel page. The tokened URL must never appear in the
// argv of `open` — any local user can read argv via ps. The browser is
// handed a user-only (0600) redirect file instead, deleted shortly after,
// so the token touches disk only transiently and unreadably to others.
// auto is true for the unprompted open at startup — the only open that
// -no-browser suppresses.
func openPanel(auto bool) {
	if auto && noBrowser {
		panel(fmt.Sprintf("-no-browser is set — not opening %s.", panelURL()), "info", false)
		return
	}
	if openCommand(panelURL()) == nil {
		panel(fmt.Sprintf("Open %s in your browser.", panelURL()), "info", false)
		return
	}
	f, err := os.CreateTemp("", "pilotlamp-launch-*.html")
	if err != nil {
		openURL(panelURL()) // fallback: still works, argv-visible
		return
	}
	fmt.Fprintf(f, `<!doctype html><meta http-equiv="refresh" content="0;url=%s">`, panelURL())
	f.Close()
	openURL(f.Name())
	time.AfterFunc(20*time.Second, func() { os.Remove(f.Name()) })
}

// handleSecondLaunch: the port is taken. If it is another pilotlamp, ask it
// to reopen its page (we cannot know its token — it lives only in that
// process's memory); otherwise report the conflict.
func handleSecondLaunch() {
	code, body, err := httpGet(fmt.Sprintf("http://127.0.0.1:%d/api/ping", cfg.PanelPort), 1500*time.Millisecond)
	if err == nil && code == 200 && strings.Contains(body, appID) {
		req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/api/reopen", cfg.PanelPort), nil)
		req.Host = fmt.Sprintf("127.0.0.1:%d", cfg.PanelPort)
		client := &http.Client{Timeout: 3 * time.Second}
		if res, err := client.Do(req); err == nil {
			res.Body.Close()
			fmt.Println("The panel is already running — asked it to reopen its page.")
			return
		}
		fmt.Println("The panel is already running, but it did not respond to a reopen request. Bring its window to the front, or stop it and run pilotlamp again.")
		return
	}
	fatal(fmt.Sprintf("Port %d is in use by something else. Change panelPort in config.json.", cfg.PanelPort))
}
