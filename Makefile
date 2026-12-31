# Packrat build and dev tasks. Run `make help` for the list.

.DEFAULT_GOAL := help

# The maintainer's own settings and publishing targets; not in the public
# source, and nothing here needs them.
-include dev/private.mk

VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.0.0-dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
LDFLAGS := -s -w -X packrat/internal/version.Version=$(VERSION) -X packrat/internal/version.Commit=$(COMMIT)
GOFLAGS := -trimpath
BIN     := bin
RUN_DIR := .run

.PHONY: help web site build build-linux package release test lint check-scripts ci run clean \
        vm vm-provision vm-snapshot vm-reset vm-destroy vm-ssh vm-ip vm-deploy vm-status \
        docs-screenshots bump-tools

help: ## Show this help
	@grep -hE '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  \033[1m%-14s\033[0m %s\n", $$1, $$2}'

web: ## Build the web UI (web/) and stage it for embedding
	cd web && npm ci --no-audit --no-fund --silent && npm run build --silent
	cp LICENSE web/build/license.txt && go run ./dev/tools/notices web/build/third-party-notices.txt
	rm -rf internal/webui/dist && cp -r web/build internal/webui/dist

site: ## Build the public site (site/: the guide from docs/, downloads, releases) into site/build/ for the newest release in dist/
	cd site && npm ci --no-audit --no-fund --silent
	go run ./dev/tools/notices -site site/static/third-party-notices.txt
	cd site && npm run build --silent

build: web ## Build packratd (with the web UI) and pkr for this machine into bin/
	CGO_ENABLED=0 go build $(GOFLAGS) -tags webui -ldflags '$(LDFLAGS)' -o $(BIN)/packratd ./cmd/packratd
	CGO_ENABLED=0 go build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o $(BIN)/pkr ./cmd/pkr

build-linux: web ## Build static linux/amd64 binaries into bin/linux-amd64/ (for the VM and the NAS)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(GOFLAGS) -tags webui -ldflags '$(LDFLAGS)' -o $(BIN)/linux-amd64/packratd ./cmd/packratd
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(GOFLAGS) -ldflags '$(LDFLAGS)' -o $(BIN)/linux-amd64/pkr ./cmd/pkr

# The .rpm and .deb (Phase 7), built by nfpm: pinned, run with go run at
# build time only (not in go.mod or the programs). Output: dist/pkg/.
NFPM    ?= go run github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.48.0
PKG_DIR := dist/pkg

package: build-linux ## Build the .rpm and .deb from bin/linux-amd64 into dist/pkg/ (nfpm)
	@rm -rf $(PKG_DIR) && mkdir -p $(PKG_DIR)
	PKG_VERSION=$(VERSION) $(NFPM) package -f dev/package/nfpm.yaml -p rpm -t $(PKG_DIR)/
	PKG_VERSION=$(VERSION) $(NFPM) package -f dev/package/nfpm.yaml -p deb -t $(PKG_DIR)/

# Release signing key (an ed25519 key made with dev/release; packratd takes
# only releases signed with the key built into it) and channel.
SIGNING_KEY ?=
CHANNEL     ?= stable
NOTES       ?=
DIST        := dist/$(VERSION)

release: package ## Build and sign a release (programs, .rpm, .deb) into dist/VERSION/ (CHANNEL=stable|beta, NOTES=file, SIGNING_KEY=path)
	@[ -n "$(SIGNING_KEY)" ] || { echo "SIGNING_KEY=path is required (make package builds unsigned packages)" >&2; exit 1; }
	@rm -rf $(DIST) && mkdir -p $(DIST)/.stage
	cp $(BIN)/linux-amd64/packratd $(DIST)/.stage/packratd-linux-amd64
	cp $(BIN)/linux-amd64/pkr $(DIST)/.stage/pkr-linux-amd64
	go run ./dev/release sign -key "$(SIGNING_KEY)" -version $(VERSION) -channel $(CHANNEL) -commit $(COMMIT) \
		$(if $(NOTES),-notes "$(NOTES)") -out $(DIST) $(DIST)/.stage/packratd-linux-amd64 $(DIST)/.stage/pkr-linux-amd64 \
		$(wildcard $(PKG_DIR)/*.rpm) $(wildcard $(PKG_DIR)/*.deb)
	@rm -rf $(DIST)/.stage

test: ## Run unit tests
	go test ./...

lint: ## Check formatting, run go vet, check the UI's API client for repeated names
	@out=$$(gofmt -l .); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	go vet ./...
	@# A repeated key in web/src/lib/api.js silently replaces the earlier one
	@# (the datasets page once fetched snapshot plans that way).
	@dup=$$(grep -oE '^[[:space:]]+[A-Za-z]+:' web/src/lib/api.js | tr -d ' \t:' | sort | uniq -d); if [ -n "$$dup" ]; then echo "web/src/lib/api.js defines these twice: $$dup"; exit 1; fi

check-scripts: ## Check that the scripts in dev/ parse (runs none of them)
	dev/tools/check-scripts.sh

ci: lint check-scripts test build site ## Everything CI runs
	node --test web/test/*.test.js
	@# the programs start (a flag defined twice panics before any command)
	dev/privacy/check.sh
	@$(BIN)/pkr help >/dev/null && $(BIN)/packratd --help >/dev/null 2>&1 || { echo "pkr or packratd doesn't start" >&2; exit 1; }

run: build ## Run packratd locally (socket in .run/, HTTP on 127.0.0.1:8484)
	@mkdir -p $(RUN_DIR)
	@echo "Try: PKR_SOCKET=$(RUN_DIR)/packratd.sock $(BIN)/pkr status"
	$(BIN)/packratd -socket $(RUN_DIR)/packratd.sock -listen 127.0.0.1:8484

clean: ## Remove build output
	rm -rf $(BIN) $(RUN_DIR) web/build internal/webui/dist site/build site/.svelte-kit site/static/third-party-notices.txt

# ---- dev VM (libvirt) ------------------------------------------------------
# See dev/vm/README.md. Storage-changing commands run only inside this VM.

vm: build-linux ## Create the dev VM, provision the disk layout, deploy Packrat (every tool, the admin login), and take the baseline snapshot
	dev/vm/create.sh
	dev/vm/provision.sh
	dev/vm/deploy.sh
	dev/vm/snapshot.sh

vm-provision: ## Re-run provisioning inside the VM (packages, disks, pools)
	dev/vm/provision.sh

vm-snapshot: ## Take (or retake) the baseline snapshot
	dev/vm/snapshot.sh

vm-reset: ## Revert the VM to the baseline snapshot (seconds)
	dev/vm/reset.sh

vm-destroy: ## Delete the VM and all its disks
	dev/vm/destroy.sh

vm-ssh: ## Open a shell in the VM
	dev/vm/ssh.sh

vm-ip: ## Print the VM's IP address
	@dev/vm/ip.sh

vm-deploy: build-linux ## Install the current packratd and pkr in the VM and restart the service
	dev/vm/deploy.sh

vm-status: ## Run `pkr status` inside the VM
	dev/vm/ssh.sh pkr status

bump-tools: ## Move the tested SnapRAID and mergerfs versions to upstream's newest (platform, dev VM, docs)
	dev/tools/bump.py

docs-screenshots: ## Retake docs/images from the dev VM (the admin password make vm-deploy set; SHOTS="a b" for some)
	PACKRAT_URL="$${PACKRAT_URL:-https://`dev/vm/ip.sh`:8484}" PACKRAT_PASS="$${PACKRAT_PASS:-`cat $${IMAGE_DIR:-$$HOME/.cache/packrat/vm}/admin-pass 2>/dev/null`}" node dev/docs/screenshots.mjs $(SHOTS)
