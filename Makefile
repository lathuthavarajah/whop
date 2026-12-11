.PHONY: build test race vet snapshot

build:
	go build -trimpath -o bin/ ./cmd/whop-ledger

test:
	go test -p 1 ./...

race:
	go test -p 1 -race ./...

vet:
	go vet ./...

snapshot:
	goreleaser release --snapshot --clean
