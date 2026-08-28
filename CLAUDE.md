# pilotlamp — notes for contributors and coding agents

A local-dev panel as a single Go binary (stdlib only, UI embedded via
`go:embed`). It starts/stops the two processes of the local Vite + Caddy
pattern and shows their state on a small local web page. Build with
`go build`; no other steps.

Source layout: `main.go` (lifecycle), `config.go`, `server.go` (HTTP +
actions), `vite.go`, `caddy.go`, `status.go` (checks/summary),
`sessions.go` (read-only Claude Code / Cursor session ledger), `logs.go`
(rings, notifications), `util.go` (exec, ports, PATH), `public/index.html`
(the page, embedded).

## Security charter — keep every one of these true

1. The server binds to `127.0.0.1` only. Never `0.0.0.0`, never a hostname.
2. The access token is ephemeral: minted per launch (six random words
   from the embedded EFF short list, ~62 bits, with a wrong-key throttle
   that never delays the correct key), held only in process
   memory and the URL the panel itself opens. It is never written to disk,
   save for a transient user-only (0600) browser-launch redirect file that
   is deleted seconds after opening — it exists so the token never appears
   in the argv of `open`, which other local users could read via ps.
   Every request must pass the Host-header check and the token check
   (`X-Panel-Token`, or `?t=` for the page). POSTs must also pass the
   Origin / `Sec-Fetch-Site` check and be `application/json`. The only
   unauthenticated routes are `GET /api/ping` (returns nothing secret) and
   `POST /api/reopen` (opens the panel's own page; `Sec-Fetch-Site`-guarded
   so a foreign web page cannot trigger it (same-origin is allowed — the
   panel's own tokenless 403 page offers a one-click reopen), and
   rate-limited so a local process cannot spawn browsers in a loop — do
   not make it do anything else).
3. Actions are a fixed allow-list (`actions()` in server.go). Never accept a
   command, path, port, or argument from a request. If a new action is
   needed, add a named entry; do not add a generic "run" endpoint.
4. Commands run via `exec.Command` with argument arrays, never a shell. The
   single exception, on macOS only, is the Caddy start command passed to
   `osascript` with administrator privileges — that string is built only
   from `config.json` paths validated in `loadConfig` and quoted with
   `shq`/`asStr`; keep that validation if you touch it. On Linux, Caddy is
   started directly as the user, so no shell exists anywhere in the
   program.
5. Only Vite and Caddy are ever killed. Vite is identified by its process
   group (ours) or by a command line with a `vite` executable argument and
   `repoDir` as a whole path segment (started elsewhere). Caddy is stopped
   through its admin API; the only fallback kills the pid from Caddy's own
   pidfile, re-checked to still be a Caddy — never a kill by name. Anything
   else holding a port is reported and left alone. Do not "fix" a port
   conflict by killing whatever is there. The Sessions view is strictly
   read-only (ps + lsof) and must never gain kill powers.
6. The panel never runs `git pull`, never modifies files in the repo, and
   only runs `pnpm install --frozen-lockfile` when `pnpm-lock.yaml` changed
   since the last install it performed (hash in `~/.pilotlamp/pilotlamp-state.json`
   — the only thing stored there).
7. `InsecureSkipVerify` in `checkSite` is for a liveness probe of the local
   mkcert cert only. Never reuse that pattern for anything that carries data.

## Conventions

- British English in all UI copy. Buttons say what happens ("Stop Vite"),
  and the follow-up event uses the same verb ("Vite stopped.").
- Errors say what went wrong and what to do next, in one sentence.
- Every user-visible event goes through `panel(text, level, notify)`;
  `notify` true only for failures and unexpected exits.
- Log lines from child processes are ANSI-stripped and rendered with
  `textContent`, never `innerHTML`.
- Keep the JSON shapes of `/api/status`, `/api/logs` and `/api/sessions` in
  step with `public/index.html` — the page is the only consumer.

## Platforms

macOS is primary. Linux is supported (LINUX.md): Caddy starts directly
as the user (setcap for :443), notify-send, xdg-open; `ps` and `lsof`
required. Windows is experimental (WINDOWS.md): taskkill/netstat/one
static PowerShell query; no notifications; Sessions view degraded.
Platform-specific process control lives in proc_unix.go and
proc_windows.go — keep the two in step, and keep everything in them
argv-array exec. For quick testing, point a config at a scratch repo
with a fake `pnpm` on PATH and use `curl` with the `X-Panel-Token` from
the startup banner.
