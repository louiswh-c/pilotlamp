# pilotlamp

pilotlamp is a tiny control panel for local front-end work on macOS,
Linux ([LINUX.md](LINUX.md)) and, experimentally, Windows
([WINDOWS.md](WINDOWS.md)): one Go
binary that starts your Vite dev server, puts Caddy in front of it for a
real `https://` hostname, and shows you plainly what state everything is
in — with buttons, not terminal windows.

A pilot lamp is the little light on a machine that tells you it is on.
That is the whole job here: run the machinery, show the lamp.

It is built for the common macOS setup where a front end runs on
`https://dev.yourapp.test` locally via: an `/etc/hosts` entry → Caddy on
:443 with mkcert certificates → Vite on a fixed port.

## What it does

- **Starts and stops Vite** — `pnpm <startScript>` in your repo, with
  `--strictPort` and the allowed-hosts setting for your dev hostname. If
  `pnpm-lock.yaml` has changed since the last start, it runs
  `pnpm install --frozen-lockfile` first.
- **Starts and stops Caddy** — validates the Caddyfile, then starts
  `caddy run` as admin (macOS asks for your password, since :443 is
  privileged; on Linux it runs as you, after a one-time `setcap` grant).
  Stopping goes through Caddy's admin API; no password.
- **Four views** — Simple (buttons and a one-line summary), Status (live
  state and pre-flight checks: repo, pnpm, caddy, Caddyfile, certificates,
  `/etc/hosts`, dependencies), Logs (raw Vite, Caddy and panel output),
  and Sessions (Claude Code and Cursor sessions on this Mac, and the
  local servers each one holds open).
- **Plain-English errors**, and a macOS notification when something fails
  or dies.

## What it will and won't do

pilotlamp is deliberately narrow. These are the rules it lives by:

- **Reachable only from this machine** (`127.0.0.1`), and only with the
  access key in the URL — six random words, minted fresh at every launch
  and never written to disk (wrong keys are throttled; the right one
  never is).
- **Never touches your code.** It never runs `git pull` and never edits
  files in your repo.
- **Only ever stops Vite or Caddy** — its own Vite, or one for your repo
  started elsewhere. Anything else holding a port is reported and left
  alone.
- **The admin password is used for exactly one command:** starting Caddy.
  macOS handles the prompt; pilotlamp never sees the password.

## Install

```
go install github.com/louiswh-c/pilotlamp@latest
```

Or grab a prebuilt binary from the
[releases page](https://github.com/louiswh-c/pilotlamp/releases), or
clone and `go build` (or `make build`) — it's a single stdlib-only
module with the UI embedded in the binary.

**Setting up a Mac from scratch** (Caddy, mkcert certificates, the
`/etc/hosts` entry)? The full step-by-step is in
[INSTALL.md](INSTALL.md). Starter files: 
[config.example.json](config.example.json) and
[Caddyfile.example](Caddyfile.example).

**Forking for your team or other tooling** (baked-in config, a private
Homebrew tap, swapping Vite/pnpm/Caddy for something else)? See
[FORKING.md](FORKING.md).

## Configure

pilotlamp reads `config.json`, looked for in `$PILOTLAMP_CONFIG`, next to the
binary, then `~/.pilotlamp/config.json` (or pass
`-config path/to/config.json`):

```json
{
  "repoDir": "~/dev/my-app",
  "devHost": "dev.myapp.test",
  "vitePort": 4000,
  "startScript": "dev",
  "caddyfile": "~/.pilotlamp/Caddyfile",
  "brand": "My app",
  "panelPort": 4747,
  "browser": "",
  "notifications": true,
  "stopOnQuit": true
}
```

`brand` is the name shown in the panel header and in notifications.
`startScript` is the package.json script that starts Vite. A minimal
Caddyfile for the pattern:

```
dev.myapp.test {
  tls /path/to/cert.pem /path/to/key.pem
  reverse_proxy 127.0.0.1:4000
}
```

## Run

```
pilotlamp               # opens the panel in your browser
pilotlamp -no-browser   # print the URL (with its access key) only
pilotlamp -version
```

Running `pilotlamp` again while it's already up simply reopens the page.
Quitting (or Ctrl+C) stops Vite and Caddy too, unless `stopOnQuit` is
false.

## Security model

See `CLAUDE.md` for the full charter. In short: loopback-only, an
ephemeral per-launch token on every request, Host/Origin/`Sec-Fetch-Site`
checks, a fixed allow-list of actions, no shell interpolation (the one
admin command is built solely from validated config paths), and the only
processes it will ever kill are your Vite and Caddy.

## Licence

MIT.
