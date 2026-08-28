package main

import "testing"

func TestIsRepoVite(t *testing.T) {
	repo := "/Users/dev/my-app"
	yes := []string{
		"node /Users/dev/my-app/node_modules/.bin/vite --port 4000",
		"node /Users/dev/my-app/node_modules/vite/bin/vite.js",
		`"C:\node.exe" "C:\dev\my-app\node_modules\vite\bin\vite.js" --port 4000`,
		"/usr/local/bin/vite --config /Users/dev/my-app/vite.config.ts",
		"vite serve /Users/dev/my-app",
	}
	no := []string{
		"",
		"invite-daemon --home /Users/dev/my-app",                  // "vite" only as a substring
		"node /Users/dev/my-app-old/node_modules/.bin/vite",       // neighbouring checkout
		"/Users/dev/my-app/node_modules/.bin/eslint --fix",        // right repo, not Vite
		"nc -l 4000",                                              // unrelated port holder
		"ruby /tmp/vitesse.rb --path /Users/dev/my-app/",          // basename is not vite
	}
	for _, cmd := range yes {
		r := repo
		if cmd[0] == '"' {
			r = `C:\dev\my-app`
		}
		if !isRepoVite(cmd, r) {
			t.Errorf("isRepoVite(%q) = false, want true", cmd)
		}
	}
	for _, cmd := range no {
		if isRepoVite(cmd, repo) {
			t.Errorf("isRepoVite(%q) = true, want false", cmd)
		}
	}
}
