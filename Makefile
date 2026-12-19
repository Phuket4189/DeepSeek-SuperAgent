# A private per-project toolchain is optional. A system Go installation also works.
GO ?= $(if $(wildcard .tools/go/bin/go),.tools/go/bin/go,go)
PYTHON ?= python3
LDFLAGS = -s -w
.PHONY: test race build mac windows linux

test:
	$(PYTHON) evals/replay.py
	$(PYTHON) -m unittest discover -s tests -v
	$(GO) test ./...
	$(GO) vet ./...
	sh -n deploy/install-hub.sh
	sh -n deploy/install-node.sh
	@if command -v node >/dev/null; then for script in node/web/*.js; do node --check "$$script" || exit 1; done; fi

race:
	$(GO) test -race ./...

build: mac linux windows

mac:
	mkdir -p build
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 $(GO) build -trimpath -buildvcs=false -ldflags='$(LDFLAGS)' -o build/superagent-darwin-arm64 ./node

linux:
	mkdir -p build
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) build -trimpath -buildvcs=false -ldflags='$(LDFLAGS)' -o build/superagent-linux-amd64 ./node

windows:
	mkdir -p build
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 $(GO) build -trimpath -buildvcs=false -ldflags='$(LDFLAGS)' -o build/superagent-windows-amd64.exe ./node

.PHONY: web-test
web-test:
	npm --prefix tests/web ci --ignore-scripts --no-fund --no-audit
	npm --prefix tests/web test

.PHONY: eval
eval:
	$(PYTHON) evals/replay.py

.PHONY: integration
integration:
	GO="$(GO)" $(PYTHON) evals/contract.py

.PHONY: autonomy
autonomy:
	$(PYTHON) evals/autonomy.py

.PHONY: m0-baseline
m0-baseline:
	$(PYTHON) evals/replay.py
	$(PYTHON) -B lab/m0/baseline.py

.PHONY: m0 m0-test m0-race m0-replay
m0: m0-baseline m0-test m0-replay

m0-test:
	$(GO) -C lab/m0 mod verify
	$(GO) -C lab/m0 vet ./...
	$(GO) -C lab/m0 test -count=1 ./...

m0-race:
	$(GO) -C lab/m0 test -race -count=1 ./...

m0-replay:
	@GO="$(GO)" $(PYTHON) -B lab/m0/rehearse.py

.PHONY: m0-series
M0_ROUNDS ?= 30
m0-series:
	@GO="$(GO)" $(PYTHON) -B lab/m0/rehearse.py --rounds "$(M0_ROUNDS)"

.PHONY: m0-probes
m0-probes:
	@$(PYTHON) -B lab/m0/probe_kernels.py
