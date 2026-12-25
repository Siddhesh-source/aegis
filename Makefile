.PHONY: verify test check lint fmt run help

## verify: everything CI requires, except the scans
verify: lint check test
	go build ./...
	go vet ./...

## test: tests with the race detector
test:
	go test -race -count=1 ./...

## check: documents, requirements, targets and results
check:
	go run ./cmd/repocheck

## lint: format and static checks
lint:
	golangci-lint run
	golangci-lint fmt --diff

## fmt: format the code
fmt:
	golangci-lint fmt

## run: one node on :8080
run:
	go run ./cmd/aegis

help:
	@sed -n 's/^## //p' Makefile
