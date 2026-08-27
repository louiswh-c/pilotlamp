build:
	go build -o pilotlamp .

install:
	go install .

run: build
	./pilotlamp

.PHONY: build install run
