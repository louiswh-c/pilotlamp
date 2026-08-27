# Installing pilotlamp, step by step

These steps are for macOS. The flow is the same on Linux and Windows
with a few substitutions — read this, then see [LINUX.md](LINUX.md) or
[WINDOWS.md](WINDOWS.md) for the deltas.

This takes a bare Mac to a working panel. If you already have Caddy,
mkcert certificates and an `/etc/hosts` entry from a previous setup, skip
to step 5.

Throughout, replace `dev.myapp.test` with the hostname you want, and
`~/dev/my-app` with the path to your front-end repo.

## 1. Install the tools

```
brew install caddy mkcert pnpm
```

(`pnpm` only if your repo doesn't already provide it via corepack.)

## 2. Install pilotlamp

Pick one:

**With Go** (simplest if you have Go):

```
brew install go
go install github.com/louiswh-c/pilotlamp@latest
```

**Prebuilt binary** (no Go needed) — download from the
[releases page](https://github.com/louiswh-c/pilotlamp/releases):

```
curl -L -o /usr/local/bin/pilotlamp \
  https://github.com/louiswh-c/pilotlamp/releases/latest/download/pilotlamp-darwin-arm64
chmod +x /usr/local/bin/pilotlamp
```

(Use `-darwin-amd64` on an Intel Mac. Downloading with `curl` avoids the
Gatekeeper quarantine a browser download would add.)

**From source:**

```
git clone https://github.com/louiswh-c/pilotlamp
cd pilotlamp && make build   # or: go build
```

## 3. Point your hostname at this Mac

```
sudo sh -c 'echo "127.0.0.1 dev.myapp.test" >> /etc/hosts'
```

## 4. Make certificates

```
mkcert -install                 # one-time: trust the local CA (asks for your password)
mkdir -p ~/.pilotlamp
cd ~/.pilotlamp && mkcert dev.myapp.test
```

This writes `dev.myapp.test.pem` and `dev.myapp.test-key.pem` into
`~/.pilotlamp/`.

## 5. Write the Caddyfile

Copy [`Caddyfile.example`](Caddyfile.example) to `~/.pilotlamp/Caddyfile`
and edit the hostname and the two certificate paths. Caddy does not
expand `~`, so use the full `/Users/<you>/...` paths.

## 6. Write the config

Copy [`config.example.json`](config.example.json) to
`~/.pilotlamp/config.json` and set at least:

- `repoDir` — your front-end repo
- `devHost` — your hostname
- `startScript` — the package.json script that starts Vite (`dev` for
  most repos)
- `brand` — the name you want on the panel

You do not need to change your Vite config: pilotlamp passes the
allowed-hosts setting for `devHost` to Vite through the environment when
it starts it.

## 7. Run it

```
pilotlamp
```

The panel opens in your browser. The **Status** view runs pre-flight
checks for everything above — repo, pnpm, caddy, Caddyfile, certificates,
the `/etc/hosts` entry — and tells you which step you missed. When all
are green, press **Start everything**; macOS asks for your admin password
(that's Caddy binding :443, and it happens on every Caddy start, by
design). When the top line reads **All running**, open your dev hostname.

## If something's off

- **"Port 4747 is in use by something else"** — change `panelPort` in the
  config.
- **pnpm or caddy "not found"** — run `which pnpm` / `which caddy` in a
  terminal; pilotlamp searches your login-shell PATH plus the Homebrew
  directories.
- **The hosts check warns** — step 3 was skipped, or the hostname in
  `/etc/hosts` doesn't match `devHost`.
- **The site check says Vite is refusing the hostname** — a Vite was
  started outside the panel without the allowed-hosts setting. Press
  Stop Vite, then Start Vite.
- **The page says the link is missing its access key** — open the panel
  from the URL printed in its terminal window, or run `pilotlamp` again.
