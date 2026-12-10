.PHONY: build build-web test lint check install clean

build-web:
	cd web && bun install && bun run build
	rm -rf internal/server/dist
	cp -r web/dist internal/server/dist

build: build-web
	mkdir -p bin
	go build -o bin/factory ./cmd/factory

test:
	go test -race ./...

lint:
	go vet ./...
	cd web && bunx tsc --noEmit

check: lint test build

install: build
	mkdir -p ~/.local/bin ~/.agents/skills
	ln -sf $(CURDIR)/bin/factory ~/.local/bin/factory
	ln -sfn $(CURDIR)/.agents/skills/agent-factory ~/.agents/skills/agent-factory

clean:
	rm -rf bin internal/server/dist web/dist
