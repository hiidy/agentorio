.PHONY: check build

check:
	@test -z "$$(gofmt -l .)" || { gofmt -l .; echo "gofmt -w . 를 실행하세요"; exit 1; }
	go vet ./...
	go test -race ./...

build:
	go build -o bin/orio ./cmd/orio
