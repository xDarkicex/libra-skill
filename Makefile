BINARY := bin/libra-skill
VERSION ?= dev
LDFLAGS := -X github.com/xDarkicex/libra-skill/internal/cli.version=$(VERSION)
FUZZTIME ?= 30s

.PHONY: all build test test-private race property fuzz fuzz-cli fuzz-output fuzz-model fuzz-registry fuzz-errs fmt vet complexity clean

all: build

## build: compile the CLI into bin/libra-skill
build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/libra-skill

## test: run the unit, property and integration tests
test:
	go test ./cmd/... ./internal/...

## test-private: overlay local integration tests without including them in the module
test-private:
	python3 scripts/test-private.py

## race: run the tests under the race detector
race:
	go test -race ./cmd/... ./internal/...

## property: run the property-based tests only
property:
	go test -run='^TestProperty' ./...

## fuzz: run every fuzz target for FUZZTIME
fuzz: fuzz-cli fuzz-output fuzz-model fuzz-registry fuzz-errs

## fuzz-cli: fuzz the command tree
fuzz-cli:
	go test -run='^FuzzRun$$' -fuzz='^FuzzRun$$' -fuzztime=$(FUZZTIME) ./internal/cli
	go test -run='^FuzzRunJSONEnvelope$$' -fuzz='^FuzzRunJSONEnvelope$$' -fuzztime=$(FUZZTIME) ./internal/cli

## fuzz-output: fuzz the protocol envelope
fuzz-output:
	go test -run='^FuzzEnvelope$$' -fuzz='^FuzzEnvelope$$' -fuzztime=$(FUZZTIME) ./internal/output
	go test -run='^FuzzFailureEnvelope$$' -fuzz='^FuzzFailureEnvelope$$' -fuzztime=$(FUZZTIME) ./internal/output

## fuzz-model: fuzz the domain kinds
fuzz-model:
	go test -run='^FuzzEdgeKind$$' -fuzz='^FuzzEdgeKind$$' -fuzztime=$(FUZZTIME) ./internal/model
	go test -run='^FuzzKindValidity$$' -fuzz='^FuzzKindValidity$$' -fuzztime=$(FUZZTIME) ./internal/model

## fuzz-registry: fuzz the storage layout
fuzz-registry:
	go test -run='^FuzzResolveRoot$$' -fuzz='^FuzzResolveRoot$$' -fuzztime=$(FUZZTIME) ./internal/registry
	go test -run='^FuzzSkillName$$' -fuzz='^FuzzSkillName$$' -fuzztime=$(FUZZTIME) ./internal/registry

## fuzz-errs: fuzz the exit taxonomy
fuzz-errs:
	go test -run='^FuzzCodeOf$$' -fuzz='^FuzzCodeOf$$' -fuzztime=$(FUZZTIME) ./internal/errs

## fmt: format every Go file
fmt:
	gofmt -l -w .

## vet: run go vet
vet:
	go vet ./cmd/... ./internal/...

## complexity: report functions above the cyclomatic complexity limit
complexity:
	gocyclo -over 9 -ignore '_test\.go$$' cmd internal

## clean: remove build artifacts
clean:
	rm -rf bin
