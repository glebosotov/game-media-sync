.PHONY: build test lint check decky-package decky-release-check ci

build:
	go build -o build/gmedia .

test: build
	go test ./...
	python3 decky/test_plugin.py

lint:
	go vet ./...
	test -z "$$(gofmt -s -l *.go)"
	GOTOOLCHAIN=auto go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 -checks=all ./...

check: test lint
	ruff check decky/*.py scripts/*.py
	ruff format --check decky/*.py scripts/*.py

decky-package decky-release-check:
	python3 scripts/package_decky.py

ci: check decky-package
	pnpm --dir decky run typecheck
