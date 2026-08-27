# Forking pilotlamp for your team or your tooling

pilotlamp is deliberately small and generic. Two kinds of fork work well:
a **deployment fork** (same code, your team's config baked in) and an
**adaptation fork** (different tooling than Vite + Caddy + pnpm). If you
change the code in either, keep the security charter in `CLAUDE.md` true
— every rule there exists because of a concrete attack.

## Deployment fork: your team's config, one brew install

The pattern (proven in production):

1. Make a repo — private is fine — containing the pilotlamp source synced
   verbatim, plus your committed `config.json` (real `repoDir`, `devHost`,
   `startScript`, `brand`, certificate/Caddyfile paths). Only `go.mod`
   (module name), `README.md`, `config.json` and your formula should
   differ from upstream; note the sync command in your README so
   upstream fixes flow in with a single `cp`.
2. The binary finds `config.json` next to itself when run from a clone;
   for installed copies, have people put it at `~/.pilotlamp/config.json`.
3. Distribute through a Homebrew tap: a `homebrew-tap` repo with a
   formula based on [`dist/formula-template.rb`](dist/formula-template.rb).
   For a **public** fork use the tarball `url`+`sha256` form in the
   template. For a **private** fork fetch via git instead — each
   installer authenticates with their own credentials:

   ```ruby
   url "https://github.com/YOURORG/yourfork.git",
       using: :git,
       tag:   "v0.3.1"
   version "0.3.1"
   ```

   Install the config from the formula and say so in `caveats`:

   ```ruby
   def install
     system "go", "build", *std_go_args(ldflags: "-s -w")
     share.install "config.json"
   end

   def caveats
     <<~EOS
       First run: mkdir -p ~/.pilotlamp &&
         cp #{share}/config.json ~/.pilotlamp/config.json
     EOS
   end
   ```

   Team ritual: `brew tap YOURORG/tap`, `brew trust YOURORG/tap`,
   `brew install yourfork`, copy the config, run.

## Adaptation fork: other tooling

Everything tool-specific is localised. What to change, by file:

- **Another dev server instead of Vite** (`next dev`, `astro dev`, …):
  `startScript` in config already covers any package.json script. The
  Vite-specific parts are in `vite.go`: the identification rule for
  externally started servers (a command line matching `vite` **and**
  containing `repoDir` — change the regex to your tool's name) and the
  `__VITE_ADDITIONAL_SERVER_ALLOWED_HOSTS` environment variable passed at
  start (your tool's equivalent, or delete it). Keep the identification
  rule tight: it is what guarantees the panel never kills a stranger.
- **npm/yarn/bun instead of pnpm**: the binary is resolved in `util.go`
  (`bin.pnpm = which("pnpm")`) and used in `vite.go`; the
  lockfile-change detection watches `pnpm-lock.yaml` — point it at
  `package-lock.json`/`yarn.lock`/`bun.lockb`.
- **Something other than Caddy on :443**: `caddy.go` is the whole story —
  validation, the one admin-privileged start command, and the stop path
  through Caddy's admin API. If your proxy has no admin API, you must
  invent an equally narrow stop mechanism (a pidfile it writes itself);
  do not fall back to killing whatever holds the port.
- **The page**: `public/index.html`, embedded at build time; no build
  step, edit and `go build`.
- **Branding**: the `brand` config key does the header and notifications;
  nothing is hardcoded.

## What not to change

The HTTP layer (`server.go`) — loopback bind, ephemeral token, Host and
`Sec-Fetch-Site` checks, the fixed action allow-list — is the security
boundary and is tooling-agnostic already. Add named actions if you need
them; never add a generic "run" endpoint.
