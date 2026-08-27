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
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

const appID = "pilotlamp"
const version = "0.4.1"

var (
	isMac      = runtime.GOOS == "darwin"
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

func openURL(url string) {
	if noBrowser {
		panel(fmt.Sprintf("-no-browser is set — not opening %s.", url), "info", false)
		return
	}
	var c *exec.Cmd
	if isMac {
		args := []string{url}
		if cfg.Browser != "" {
			args = []string{"-a", cfg.Browser, url}
		}
		c = exec.Command("open", args...)
	} else {
		opener := ""
		if cfg.Browser != "" {
			opener = which(cfg.Browser)
		}
		if opener == "" {
			opener = which("xdg-open")
		}
		if opener == "" {
			panel(fmt.Sprintf("Open %s in your browser.", url), "info", false)
			return
		}
		c = exec.Command(opener, url)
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
	flag.BoolVar(&noBrowser, "no-browser", false, "do not open the browser (print the URL only)")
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
	openPanel()

	srv := &http.Server{Handler: http.HandlerFunc(handler)}
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		fatal(fmt.Sprintf("The panel stopped unexpectedly: %v", err))
	}
}

// openPanel opens the panel page. The tokened URL must never appear in the
// argv of `open` — any local user can read argv via ps. The browser is
// handed a user-only (0600) redirect file instead, deleted shortly after,
// so the token touches disk only transiently and unreadably to others.
func openPanel() {
	if noBrowser {
		openURL(panelURL())
		return
	}
	if !isMac && which("xdg-open") == "" && (cfg.Browser == "" || which(cfg.Browser) == "") {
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
