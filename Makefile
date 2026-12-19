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

# Build only. The opt-in three-host fixture is never run by a Make target.
.PHONY: m0-field-build
m0-field-build:
	mkdir -p build/m0-field
	$(PYTHON) -B lab/m0/test_field.py
	$(GO) -C lab/m0 test -tags fieldtrial -count=1 ./...
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 $(GO) -C lab/m0 build -tags fieldtrial -trimpath -buildvcs=false -ldflags='$(LDFLAGS)' -o "$(CURDIR)/build/m0-field/peer-darwin-arm64" ./cmd/m0peer
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(GO) -C lab/m0 build -tags fieldtrial -trimpath -buildvcs=false -ldflags='$(LDFLAGS)' -o "$(CURDIR)/build/m0-field/peer-linux" ./cmd/m0peer
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 $(GO) -C lab/m0 build -tags fieldtrial -trimpath -buildvcs=false -ldflags='$(LDFLAGS)' -o "$(CURDIR)/build/m0-field/peer-windows-amd64.exe" ./cmd/m0peer

.PHONY: m1 m1-test m1-race m1-build m1-replay m1-platforms
M1_ROUNDS ?= 1
M1_BUILD = $(GO) -C phuket build -trimpath -buildvcs=false -ldflags='$(LDFLAGS)'
m1: m1-test m1-replay

m1-test:
	$(GO) -C phuket mod verify
	$(GO) -C phuket vet ./...
	$(GO) -C phuket test -count=1 ./...
	@if command -v node >/dev/null; then node --check phuket/internal/workbench/assets/app.js; fi

m1-race:
	$(GO) -C phuket test -race -count=1 -shuffle=on ./...

m1-build:
	mkdir -p build
	CGO_ENABLED=0 $(M1_BUILD) -o "$(CURDIR)/build/phuket" ./cmd/phuket

m1-replay: m1-build
	$(PYTHON) -B phuket/acceptance.py build/phuket --rounds "$(M1_ROUNDS)"

m1-platforms:
	mkdir -p build
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 $(M1_BUILD) -o "$(CURDIR)/build/phuket-darwin-arm64" ./cmd/phuket
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(M1_BUILD) -o "$(CURDIR)/build/phuket-linux-amd64" ./cmd/phuket
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 $(M1_BUILD) -o "$(CURDIR)/build/phuket-windows-amd64.exe" ./cmd/phuket

.PHONY: m1-bundles
m1-bundles: m1-platforms
	GO="$(GO)" $(PYTHON) -B phuket/bundle.py

.PHONY: m2 m2-test m2-race m2-web m2-build m2-replay m2-platforms
M2_BUILD = $(GO) -C phuket/mesh build -trimpath -buildvcs=false -ldflags='$(LDFLAGS)'
m2: m2-test m2-replay

m2-test:
	$(GO) -C phuket/mesh mod verify
	$(GO) -C phuket/mesh vet ./...
	$(GO) -C phuket/mesh test -count=1 ./...
	@if command -v node >/dev/null; then node --check phuket/mesh/internal/portal/assets/app.js; fi

m2-race:
	$(GO) -C phuket/mesh test -race -count=1 -shuffle=on ./...

m2-web:
	npm --prefix tests/web ci --ignore-scripts --no-fund --no-audit
	node --test phuket/mesh/portal.test.cjs

m2-build:
	mkdir -p build
	CGO_ENABLED=0 $(M2_BUILD) -o "$(CURDIR)/build/phuket-mesh" ./cmd/phuket-mesh

m2-replay: m2-build
	$(PYTHON) -B phuket/mesh/acceptance.py build/phuket-mesh

m2-platforms:
	mkdir -p build
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 $(M2_BUILD) -o "$(CURDIR)/build/phuket-mesh-darwin-arm64" ./cmd/phuket-mesh
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(M2_BUILD) -o "$(CURDIR)/build/phuket-mesh-linux-amd64" ./cmd/phuket-mesh
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 $(M2_BUILD) -o "$(CURDIR)/build/phuket-mesh-windows-amd64.exe" ./cmd/phuket-mesh

.PHONY: m2-bundles
m2-bundles: m2-platforms
	GO="$(GO)" $(PYTHON) -B phuket/mesh/package_trial.py

.PHONY: m3 m3-test m3-race m3-build m3-replay m3-platforms m3-large
M3_BUILD = $(GO) -C phuket/snapshot build -trimpath -buildvcs=false -ldflags='$(LDFLAGS)'
m3: m3-test m3-replay

m3-test:
	$(GO) -C phuket/snapshot mod verify
	$(GO) -C phuket/snapshot vet ./...
	$(GO) -C phuket/snapshot test -count=1 ./...

m3-race:
	$(GO) -C phuket/snapshot test -race -count=1 -shuffle=on ./...

m3-build:
	mkdir -p build
	CGO_ENABLED=0 $(M3_BUILD) -o "$(CURDIR)/build/phuket-handoff" ./cmd/phuket-handoff

m3-replay: m3-build
	$(PYTHON) -B phuket/snapshot/acceptance.py build/phuket-handoff

m3-platforms:
	mkdir -p build
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 $(M3_BUILD) -o "$(CURDIR)/build/phuket-handoff-darwin-arm64" ./cmd/phuket-handoff
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 $(M3_BUILD) -o "$(CURDIR)/build/phuket-handoff-linux-amd64" ./cmd/phuket-handoff
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 $(M3_BUILD) -o "$(CURDIR)/build/phuket-handoff-windows-amd64.exe" ./cmd/phuket-handoff

# Optional disk-intensive test. Not part of the default M3 run.
m3-large:
	PHUKET_RUN_2GIB=1 $(GO) -C phuket/snapshot test -count=1 -v -timeout 14m -run '^TestTwoGiB$$' .
