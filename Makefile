.PHONY: build test cover install lint

build:
	go build -o bin/azdo-tui ./cmd/azdo-tui

test:
	go vet ./...
	go test -race ./...

cover:
	go test -race -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

install:
	go install ./cmd/azdo-tui

lint:
	gofmt -l . | (! grep .)
	go vet ./...
