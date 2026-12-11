.PHONY: build build-web test lint check install clean

build-web:
	cd web && bun install && bun run build
	rm -rf internal/server/dist
	cp -r web/dist internal/server/dist

build: build-web
	mkdir -p bin
	go build -o bin/susu ./cmd/susu

test: build-web
	go test -race ./...

lint: build-web
	go vet ./...
	cd web && bunx tsc --noEmit

check: lint test build

install: build
	mkdir -p ~/.local/bin ~/.agents/skills
	ln -sf $(CURDIR)/bin/susu ~/.local/bin/susu
	ln -sfn $(CURDIR)/.agents/skills/susu ~/.agents/skills/susu

clean:
	rm -rf bin internal/server/dist web/dist
