# pilotlamp on Windows (experimental)

pilotlamp builds and runs on Windows. Honesty first: **this port is
compiled and code-reviewed but has not yet been exercised on a real
Windows machine** — it is marked experimental until it has. Reports and
fixes are very welcome.

## What's different, and why

Windows is not a Unix, so the process machinery is different under the
bonnet (see `proc_windows.go`); the panel, the keys, and the buttons are
identical.

- **No privileged ports at all.** Windows does not restrict binding :443,
  so Caddy simply runs as you — no password prompt (macOS), no setcap
  (Linux). The simplest platform of the three, for once.
- **Process control** uses `taskkill /T` (process trees) instead of Unix
  signals, `netstat -ano` instead of `lsof`, and one static PowerShell
  query instead of `ps`.
- **The hosts file** lives at
  `C:\Windows\System32\drivers\etc\hosts` — editing it requires an
  administrator editor (see below).
- **The browser** opens via the default handler (`rundll32`); the
  `browser` config key, if set, is a command name on your PATH.
- **Notifications are not available** (no zero-dependency toast exists);
  the page shows everything, so nothing is lost but a nudge.
- **The Sessions view is limited**: running Claude Code processes are
  listed, but Windows does not cheaply expose other processes' working
  directories, so they cannot be matched to project folders, and uptimes
  are not shown.
- **pnpm**: install the standalone `pnpm.exe`
  ([pnpm.io/installation](https://pnpm.io/installation)) so pilotlamp can
  run it directly; `.cmd` shims mostly work but the .exe is the reliable
  path.

## Install, step by step

1. **Tools** — with [winget](https://learn.microsoft.com/windows/package-manager/)
   or [scoop](https://scoop.sh):

   ```
   winget install CaddyServer.Caddy FiloSottile.mkcert pnpm.pnpm
   ```

2. **pilotlamp** — download `pilotlamp-windows-amd64.exe` (or `-arm64`)
   from the [releases page](https://github.com/louiswh-c/pilotlamp/releases)
   and put it somewhere on your PATH, or `go install
   github.com/louiswh-c/pilotlamp@latest`.

3. **Hostname** — open Notepad **as administrator**, open
   `C:\Windows\System32\drivers\etc\hosts`, add:

   ```
   127.0.0.1 dev.myapp.test
   ```

4. **Certificates** — in a terminal:

   ```
   mkcert -install
   mkdir %USERPROFILE%\.pilotlamp
   cd %USERPROFILE%\.pilotlamp && mkcert dev.myapp.test
   ```

5. **Caddyfile** — copy [`Caddyfile.example`](Caddyfile.example) to
   `%USERPROFILE%\.pilotlamp\Caddyfile`; use full Windows paths for the
   two certificate files (forward slashes are fine in a Caddyfile).

6. **Config** — copy [`config.example.json`](config.example.json) to
   `%USERPROFILE%\.pilotlamp\config.json` and edit `repoDir`, `devHost`,
   `startScript`, `brand`. Use forward slashes or doubled backslashes in
   JSON paths.

7. **Run** — `pilotlamp` from a terminal. The Status view's pre-flight
   checks will tell you which step you missed. No password prompt when
   Caddy starts — that's normal here.

## Known limitations, summarised

Untested on real hardware (experimental); no notifications; Sessions
view without working directories or uptimes; `.cmd`-shim package
managers less reliable than standalone executables. Everything in the
security charter (`CLAUDE.md`) holds: loopback only, per-launch key,
fixed actions, and the only processes ever ended are Vite's tree and
Caddy's own pid.
