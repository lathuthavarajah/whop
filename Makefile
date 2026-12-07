.PHONY: build test race vet

build:
	go build -trimpath -o bin/ ./cmd/whop-ledger

test:
	go test ./...

race:
	go test -race ./...

vet:
	go vet ./...
