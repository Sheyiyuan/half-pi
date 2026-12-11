.PHONY: all build web-build web-test run-mind run-face run-hand dev-live clean test test-release-compat test-super-agent-pilot-docker lint check-model-catalog update-model-catalog

# ── Default ──
all: build

# ── Build all binaries ──
build:
	@echo "building all modules..."
	@mkdir -p bin
	cd modules/half-pi-mind && go build -o ../../bin/half-pi-mind ./cmd/half-pi-mind/
	cd modules/half-pi-face && go build -o ../../bin/half-pi-face ./cmd/half-pi-face/
	cd modules/half-pi-hand && go build -o ../../bin/half-pi-hand ./cmd/half-pi-hand/
	@echo "→ bin/half-pi-mind"
	@echo "→ bin/half-pi-face"
	@echo "→ bin/half-pi-hand"

web-build:
	pnpm --dir web build

web-test:
	pnpm --dir web test

# ── Run modules ──
run-mind:
	go run ./modules/half-pi-mind/cmd/half-pi-mind/ --repl

run-face:
	go run ./modules/half-pi-face/cmd/half-pi-face/ $(ARGS)

run-hand:
	go run ./modules/half-pi-hand/cmd/half-pi-hand/ $(ARGS)

dev-live:
	bash scripts/dev-live.sh $(ARGS)

# ── Test all modules ──
test:
	cd modules/half-pi-core && go test -race -count=1 ./...
	cd modules/gateway-core && go test -race -count=1 ./...
	cd modules/half-pi-mind && go test -race -count=1 ./...
	cd modules/half-pi-face && go test -race -count=1 ./...
	cd modules/half-pi-hand && go test -race -count=1 ./...

test-release-compat:
	bash scripts/test-release-compat.sh

test-super-agent-pilot-docker:
	bash scripts/test-super-agent-pilot-docker.sh

check-model-catalog:
	python3 scripts/update_model_catalog.py --check

update-model-catalog:
	python3 scripts/update_model_catalog.py --source auto

# ── Lint ──
lint:
	@which golangci-lint > /dev/null 2>&1 || (echo "install: go install github.com/golangci/golangci-lint/cmd/golangci-lint@latest"; exit 1)
	golangci-lint run ./modules/...

# ── Clean ──
clean:
	rm -rf bin/
	-find . -name 'half-pi-mind' -type f -delete
	-find . -name 'half-pi-face' -type f -delete
	-find . -name 'half-pi-hand' -type f -delete
