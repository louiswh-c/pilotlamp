# pilotlamp on Linux

pilotlamp runs on Linux. macOS and Linux are both Unix-like, and almost
everything — the panel, the token model, Vite control, the checks, the
logs — is identical. This file is the honest list of what differs, and
the Linux versions of the install steps.

## What's different, and why

- **No admin-password prompt — at all.** On macOS, Caddy must be started
  as root to bind :443, via a password prompt. On Linux there is a better
  mechanism: grant the caddy *binary* the one capability it needs, once —

  ```
  sudo setcap 'cap_net_bind_service=+ep' "$(command -v caddy)"
  ```

  — and pilotlamp then starts Caddy directly **as your own user**, no
  shell, no root process, no prompt. This is the only sudo you will ever
  run for pilotlamp on Linux. (If you skip it, Caddy fails to bind :443
  with "permission denied" in Logs → Caddy.)
- **Stopping Caddy** uses the admin API as on macOS; the fallback kills
  the pid from Caddy's own pidfile directly — your process, no password.
- **Notifications** use `notify-send` (package `libnotify-bin` on
  Debian/Ubuntu, `libnotify` elsewhere). Without it, notifications are
  silently skipped; the page still shows everything.
- **The browser** opens via `xdg-open`. The `browser` config key, if set,
  is treated as a command name on your PATH (e.g. `"firefox"`), not a
  macOS app name.
- **The Sessions view** needs `ps` and `lsof` installed (package `lsof`).
  Claude Code sessions are detected as on macOS; Cursor detection
  currently looks for the macOS app bundle, so Cursor on Linux won't be
  listed — a fork or PR can widen the match in `sessions.go`.
- **Primary test platform is macOS.** The Linux path is built and kept
  honest, but macOS sees daily use. Report gaps.

Everything in the security charter holds on both platforms — and rule 4
is actually *stronger* on Linux: with no `osascript`, no shell string
exists anywhere in the program.

## Install, step by step (Linux edition)

Mirrors [INSTALL.md](INSTALL.md); same numbering.

1. **Tools** — with your package manager, e.g. Debian/Ubuntu:

   ```
   sudo apt install lsof libnotify-bin
   ```

   Caddy: follow [caddyserver.com/docs/install](https://caddyserver.com/docs/install)
   (they provide apt/dnf repos). mkcert: `sudo apt install mkcert` (or
   the [mkcert releases page](https://github.com/FiloSottile/mkcert/releases)).
   pnpm: `corepack enable` or [pnpm.io/installation](https://pnpm.io/installation).

2. **pilotlamp** — one of:

   ```
   go install github.com/louiswh-c/pilotlamp@latest
   ```

   or the prebuilt binary (`pilotlamp-linux-amd64` / `-arm64`) from the
   [releases page](https://github.com/louiswh-c/pilotlamp/releases):

   ```
   curl -L -o ~/.local/bin/pilotlamp \
     https://github.com/louiswh-c/pilotlamp/releases/latest/download/pilotlamp-linux-amd64
   chmod +x ~/.local/bin/pilotlamp
   ```

   or clone and `make build`.

3. **Hostname** — same file, same line:

   ```
   echo "127.0.0.1 dev.myapp.test" | sudo tee -a /etc/hosts
   ```

4. **Certificates** — identical:

   ```
   mkcert -install
   mkdir -p ~/.pilotlamp && cd ~/.pilotlamp && mkcert dev.myapp.test
   ```

5. **Caddyfile** — identical: copy
   [`Caddyfile.example`](Caddyfile.example) to `~/.pilotlamp/Caddyfile`,
   full paths for the certificates (`/home/<you>/...`).

6. **The one Linux-only step** — grant caddy its capability:

   ```
   sudo setcap 'cap_net_bind_service=+ep' "$(command -v caddy)"
   ```

   Re-run this if you upgrade caddy (package upgrades replace the binary
   and drop the capability).

7. **Config** — identical: copy
   [`config.example.json`](config.example.json) to
   `~/.pilotlamp/config.json` and edit.

8. **Run** — `pilotlamp`. Same panel, same checks, same buttons — just
   no password prompt when Caddy starts.

## If something's off

Everything in the INSTALL.md troubleshooting list applies. Additionally:

- **Caddy fails with "permission denied" binding :443** — step 6 was
  skipped, or a caddy upgrade dropped the capability. Re-run the setcap.
- **No notifications** — install `notify-send` (libnotify), or set
  `"notifications": false` to silence the expectation.
- **The panel prints "Open http://127.0.0.1:4747/?t=… in your browser"**
  instead of opening it — `xdg-open` is missing (headless box); paste the
  URL into any local browser, or install `xdg-utils`.
