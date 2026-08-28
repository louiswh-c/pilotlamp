build:
	go build -o pilotlamp .

install:
	go install .

run: build
	./pilotlamp

# needs: go install golang.org/x/vuln/cmd/govulncheck@latest
audit:
	go vet ./...
	GOOS=windows go vet ./...
	govulncheck ./...

.PHONY: build install run audit
