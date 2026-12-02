.PHONY: all build test fmt vet generate analyze simulate verify table serve clean

BIN  := memsim
DATA := data
PKG  := ./cmd/memsim

all: build

build:
	go build -o $(BIN) $(PKG)

test:
	go test ./...

fmt:
	gofmt -w .

vet:
	go vet ./...

# Generate the 10M-key synthetic keyspace (sample + gzipped full stream).
generate: build
	./$(BIN) generate -keys 10000000 \
		-out $(DATA)/sample10m.jsonl \
		-full $(DATA)/full10m.jsonl.gz

# Analyze the sampled export (streaming, bounded memory).
analyze: build
	./$(BIN) analyze -in $(DATA)/sample10m.jsonl -report $(DATA)/analyze10m.json

# One-way encoding shrink/grow replay.
simulate: build
	./$(BIN) simulate -keys 2000

# Acceptance gate: analytical vs block-by-block simulation (<=2% error).
verify: build
	./$(BIN) verify -full $(DATA)/full10m.jsonl.gz -sample $(DATA)/sample10m.jsonl

# Per-type/per-encoding single-key byte tables.
table: build
	./$(BIN) table

# Web dashboard.
serve: build
	./$(BIN) serve -report $(DATA)/analyze10m.json

clean:
	rm -f $(BIN)
