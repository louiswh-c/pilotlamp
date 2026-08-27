package main

// Site liveness check, pre-flight checks and the summary line.

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type siteResult struct {
	State  string `json:"state"`
	Detail string `json:"detail"`
	URL    string `json:"url"`
}

// checkSite probes https://127.0.0.1:<caddyPort> with the dev host's SNI.
// InsecureSkipVerify is for a liveness probe of the local mkcert cert only —
// trust is the browser's job. Never reuse this pattern for anything that
// carries data.
func checkSite() siteResult {
	url := "https://" + cfg.DevHost
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			return net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", cfg.CaddyPort), 3*time.Second)
		},
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: cfg.DevHost},
	}
	client := &http.Client{
		Transport: tr,
		Timeout:   3 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	res, err := client.Get(url + "/")
	if err != nil {
		msg := err.Error()
		if strings.Contains(msg, "connection refused") {
			return siteResult{State: "down", Detail: fmt.Sprintf("Nothing on :%d — Caddy is stopped", cfg.CaddyPort), URL: url}
		}
		if strings.Contains(msg, "Timeout") || strings.Contains(msg, "deadline") {
			msg = "timeout"
		}
		return siteResult{State: "down", Detail: fmt.Sprintf("No answer from :%d (%s)", cfg.CaddyPort, msg), URL: url}
	}
	defer res.Body.Close()
	code := res.StatusCode
	switch {
	case code >= 200 && code < 400:
		return siteResult{State: "ok", Detail: fmt.Sprintf("%s is reachable", url), URL: url}
	case code == 403:
		return siteResult{State: "warn", Detail: fmt.Sprintf("Vite is refusing the %s hostname — it was started without the allowed-hosts setting. Stop it and start it from here.", cfg.DevHost), URL: url}
	case code == 502 || code == 503 || code == 504:
		return siteResult{State: "warn", Detail: "Caddy is up but Vite isn't answering yet", URL: url}
	default:
		return siteResult{State: "warn", Detail: fmt.Sprintf("%s answered with HTTP %d", url, code), URL: url}
	}
}

func hostsHas(host string) bool {
	raw, err := os.ReadFile(hostsPath())
	if err != nil {
		return false
	}
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		for _, f := range strings.Fields(l) {
			if f == host {
				return true
			}
		}
	}
	return false
}

type check struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

func runChecks() []check {
	certs := parseTlsPaths()
	certsOk := len(certs) == 2
	for _, c := range certs {
		if !fileExists(c) {
			certsOk = false
		}
	}
	certsDetail := "No tls line found in the Caddyfile"
	if certsOk {
		certsDetail = "Both files present"
	} else if len(certs) > 0 {
		certsDetail = "A certificate file is missing"
	}
	lockHash := hashFile(filepath.Join(cfg.RepoDir, "pnpm-lock.yaml"))
	depsOk := lockHash == "" || lockHash == state.LastInstalledLockHash
	depsDetail := "pnpm-lock.yaml changed — pnpm install runs on the next Vite start"
	if depsOk {
		depsDetail = "Up to date with pnpm-lock.yaml"
	}
	hosts := hostsHas(cfg.DevHost)
	hostsDetail := "Missing from /etc/hosts — add a 127.0.0.1 line for it so the browser reaches your local Vite"
	if hosts {
		hostsDetail = "Entry present in /etc/hosts"
	}
	orNotFound := func(p string) string {
		if p == "" {
			return "Not found on PATH"
		}
		return p
	}
	return []check{
		{ID: "repo", Label: "Repo", OK: fileExists(filepath.Join(cfg.RepoDir, "package.json")), Detail: cfg.RepoDir},
		{ID: "pnpm", Label: "pnpm", OK: bin.pnpm != "", Detail: orNotFound(bin.pnpm)},
		{ID: "caddy", Label: "Caddy", OK: bin.caddy != "", Detail: orNotFound(bin.caddy)},
		{ID: "caddyfile", Label: "Caddyfile", OK: fileExists(cfg.Caddyfile), Detail: cfg.Caddyfile},
		{ID: "certs", Label: "Certificates", OK: certsOk, Detail: certsDetail},
		{ID: "hosts", Label: fmt.Sprintf("%s → this machine", cfg.DevHost), OK: hosts, Detail: hostsDetail},
		{ID: "deps", Label: "Dependencies", OK: depsOk, Detail: depsDetail},
	}
}

type summary struct {
	Level string `json:"level"`
	Text  string `json:"text"`
}

func isBusyPhase(p string) bool { return p == "installing" || p == "starting" || p == "stopping" }
func isBadPhase(p string) bool  { return p == "conflict" || p == "failed" || p == "degraded" }

func summarise(v, c partStatus, site siteResult) summary {
	var parts []string
	if isBusyPhase(v.Phase) {
		parts = append(parts, "Vite: "+v.Detail)
	}
	if isBusyPhase(c.Phase) {
		parts = append(parts, "Caddy: "+c.Detail)
	}
	if len(parts) > 0 {
		return summary{Level: "busy", Text: strings.Join(parts, " · ")}
	}

	vUp := v.Phase == "running" || v.Phase == "external"
	cUp := c.Phase == "running"
	var bad []string
	if isBadPhase(v.Phase) {
		bad = append(bad, "Vite: "+v.Detail)
	}
	if isBadPhase(c.Phase) {
		bad = append(bad, "Caddy: "+c.Detail)
	}
	if len(bad) > 0 {
		return summary{Level: "error", Text: strings.Join(bad, " · ")}
	}

	switch {
	case vUp && cUp && site.State == "ok":
		return summary{Level: "ok", Text: fmt.Sprintf("All running — %s is ready", site.URL)}
	case vUp && cUp:
		return summary{Level: "warn", Text: site.Detail}
	case !vUp && !cUp:
		return summary{Level: "off", Text: "Everything is stopped"}
	case vUp:
		return summary{Level: "warn", Text: "Vite is running, Caddy is stopped"}
	default:
		return summary{Level: "warn", Text: "Caddy is running, Vite is stopped"}
	}
}

type statusPayload struct {
	App         string     `json:"app"`
	Now         int64      `json:"now"`
	Config      configView `json:"config"`
	Vite        partStatus `json:"vite"`
	Caddy       partStatus `json:"caddy"`
	Site        siteResult `json:"site"`
	Checks      []check    `json:"checks"`
	Summary     summary    `json:"summary"`
	PanelLatest int64      `json:"panelLatest"`
}

type configView struct {
	Brand     string `json:"brand"`
	DevHost   string `json:"devHost"`
	VitePort  int    `json:"vitePort"`
	CaddyPort int    `json:"caddyPort"`
	RepoDir   string `json:"repoDir"`
	CaddyLog  string `json:"caddyLog"`
	PanelPort int    `json:"panelPort"`
}

func fullStatus() statusPayload {
	var v, c partStatus
	var site siteResult
	var wg sync.WaitGroup
	wg.Add(3)
	go func() { defer wg.Done(); v = viteStatus() }()
	go func() { defer wg.Done(); c = caddyStatus() }()
	go func() { defer wg.Done(); site = checkSite() }()
	wg.Wait()
	return statusPayload{
		App: appID,
		Now: time.Now().UnixMilli(),
		Config: configView{
			Brand: cfg.Brand, DevHost: cfg.DevHost, VitePort: cfg.VitePort, CaddyPort: cfg.CaddyPort,
			RepoDir: cfg.RepoDir, CaddyLog: cfg.CaddyLog, PanelPort: cfg.PanelPort,
		},
		Vite: v, Caddy: c, Site: site,
		Checks:      runChecks(),
		Summary:     summarise(v, c, site),
		PanelLatest: panelLog.latest(),
	}
}
