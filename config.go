package main

// Config and persistent state.
//
// config.json is looked for in: $PILOTLAMP_CONFIG, the directory of the binary,
// then ~/.pilotlamp/config.json (never the current directory). Missing file
// means defaults. State (last installed lockfile hash) lives next to the
// Caddyfile in pilotlamp-state.json, mode 600.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type Config struct {
	RepoDir       string `json:"repoDir"`
	DevHost       string `json:"devHost"`
	VitePort      int    `json:"vitePort"`
	Caddyfile     string `json:"caddyfile"`
	CaddyLog      string `json:"caddyLog"`
	CaddyPidfile  string `json:"caddyPidfile"`
	CaddyAdmin    string `json:"caddyAdmin"`
	CaddyPort     int    `json:"caddyPort"`
	PanelPort     int    `json:"panelPort"`
	Browser       string `json:"browser"`
	Brand         string `json:"brand"`
	StartScript   string `json:"startScript"`
	Notifications bool   `json:"notifications"`
	StopOnQuit    bool   `json:"stopOnQuit"`
}

func defaults() Config {
	return Config{
		RepoDir:       "~/dev/my-app",
		DevHost:       "dev.myapp.test",
		VitePort:      4000,
		Caddyfile:     "~/.pilotlamp/Caddyfile",
		CaddyLog:      "~/.pilotlamp/caddy.log",
		CaddyPidfile:  "~/.pilotlamp/caddy.pid",
		CaddyAdmin:    "http://127.0.0.1:2019",
		CaddyPort:     443,
		PanelPort:     4747,
		Browser:       "",
		Brand:         "Local dev",
		StartScript:   "dev",
		Notifications: true,
		StopOnQuit:    true,
	}
}

func fatal(msg string) {
	fmt.Fprintf(os.Stderr, "\n✖ %s\n\n", msg)
	os.Exit(1)
}

func expandHome(p string) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		return filepath.Join(home, p[2:])
	}
	return p
}

func configFile(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if p := os.Getenv("PILOTLAMP_CONFIG"); p != "" {
		return p
	}
	candidates := []string{}
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), "config.json"))
	}
	// The current directory is deliberately NOT searched: a config.json
	// planted in an untrusted directory could point repoDir at a hostile
	// tree whose package.json scripts would then run as the user.
	candidates = append(candidates, filepath.Join(home, ".pilotlamp", "config.json"))
	for _, c := range candidates {
		if fileExists(c) {
			return c
		}
	}
	return ""
}

var (
	hostRe        = regexp.MustCompile(`^[a-zA-Z0-9.-]+$`)
	badPathRe     = regexp.MustCompile("[\"\\\\`$\n\r]")
	badBrowserRe  = regexp.MustCompile("[\"\\\\\n\r]")
	caddyAdminRe  = regexp.MustCompile(`^http://(127\.0\.0\.1|localhost):\d{2,5}$`)
	startScriptRe = regexp.MustCompile(`^[A-Za-z0-9:_-]+$`)
)

func loadConfig(file string) Config {
	cfg := defaults()
	if file != "" {
		raw, err := os.ReadFile(file)
		if err != nil && !os.IsNotExist(err) {
			fatal(fmt.Sprintf("Could not read %s: %v", file, err))
		}
		if err == nil {
			if err := json.Unmarshal(raw, &cfg); err != nil {
				fatal(fmt.Sprintf("%s is not valid JSON: %v", file, err))
			}
		}
	}

	paths := map[string]*string{"repoDir": &cfg.RepoDir, "caddyfile": &cfg.Caddyfile, "caddyLog": &cfg.CaddyLog, "caddyPidfile": &cfg.CaddyPidfile}
	for name, p := range paths {
		*p = expandHome(*p)
		if !filepath.IsAbs(*p) {
			fatal(fmt.Sprintf("%s must be an absolute path or start with ~ (got %s)", name, *p))
		}
		// These paths end up inside the one admin-privileged command. Keep them boring.
		if badPathRe.MatchString(*p) {
			fatal(fmt.Sprintf("%s contains a character that is not allowed here (\" \\ ` $ or a newline): %s", name, *p))
		}
	}
	ports := map[string]int{"vitePort": cfg.VitePort, "caddyPort": cfg.CaddyPort, "panelPort": cfg.PanelPort}
	for name, v := range ports {
		if v < 1 || v > 65535 {
			fatal(fmt.Sprintf("%s must be a port number", name))
		}
	}
	if !hostRe.MatchString(cfg.DevHost) {
		fatal("devHost must be a plain hostname, e.g. dev.myapp.test")
	}
	if badBrowserRe.MatchString(cfg.Browser) {
		fatal(`browser must be an app name such as "Google Chrome"`)
	}
	if !caddyAdminRe.MatchString(cfg.CaddyAdmin) {
		fatal("caddyAdmin must look like http://127.0.0.1:2019")
	}
	if cfg.Brand == "" {
		cfg.Brand = "Local dev"
	}
	if badBrowserRe.MatchString(cfg.Brand) || len(cfg.Brand) > 40 {
		fatal("brand must be a short plain name for the panel header")
	}
	if !startScriptRe.MatchString(cfg.StartScript) {
		fatal("startScript must be a plain package.json script name, e.g. dev or start")
	}
	return cfg
}

// ---------------------------------------------------------------------------
// Persistent state. Only the lockfile hash — the access token is ephemeral
// and never written to disk.
// ---------------------------------------------------------------------------

type State struct {
	LastInstalledLockHash string `json:"lastInstalledLockHash"`
}

func loadState(file string) State {
	var s State
	raw, err := os.ReadFile(file)
	if err == nil {
		_ = json.Unmarshal(raw, &s) // older versions stored more fields; ignore them
	} else if !os.IsNotExist(err) {
		fmt.Fprintf(os.Stderr, "Could not read %s: %v — starting fresh.\n", file, err)
	}
	return s
}

func saveState(file string, s State) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		fmt.Fprintf(os.Stderr, "Could not create %s: %v\n", filepath.Dir(file), err)
		return
	}
	raw, _ := json.MarshalIndent(s, "", "  ")
	if err := os.WriteFile(file, append(raw, '\n'), 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "Could not write %s: %v\n", file, err)
	}
	_ = os.Chmod(file, 0o600)
}
