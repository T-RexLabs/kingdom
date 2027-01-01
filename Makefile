GO ?= go
GOFMT ?= $(shell $(GO) env GOROOT)/bin/gofmt
PNPM ?= pnpm
WEB_PNPM = cd web && $(PNPM)
# pnpm downloads and runs the Node version web/package.json pins.
WEB_NODE = $(WEB_PNPM) exec node
GOBIN ?= $(shell $(GO) env GOBIN)

ifeq ($(strip $(GOBIN)),)
GOBIN := $(shell $(GO) env GOPATH)/bin
endif

.DEFAULT_GOAL := help

# Go, Node and pnpm versions live where their tools read them: the go line in
# go.mod, and devEngines.runtime and packageManager in web/package.json.
OAPI_CODEGEN_VERSION ?= v2.4.1
GOVULNCHECK_VERSION ?= v1.11.0
ACTIONLINT_VERSION ?= v1.7.12
ZIZMOR_VERSION ?= 1.33.1
# go vet checks the build for every operating system Kingdom supports.
VET_GOOS := darwin linux windows
# The OpenCode release the stock tests run against: each platform's archive and
# its SHA-256, as GitHub publishes them for the release's assets in
# github.com/anomalyco/opencode. The version and checksums change together.
OPENCODE_VERSION := 2.6.7
OPENCODE_ARCHIVE_Darwin_arm64 := darwin-arm64.zip d9e33dc8611784f98bfdf290a43fa3cd08c6c3da81e241bea583fe09c728ce51
OPENCODE_ARCHIVE_Darwin_x86_64 := darwin-x64-baseline.zip f903b6fc3554c1531b8425da925681b14f29a489ca35858851731ed85d7754f1
OPENCODE_ARCHIVE_Linux_aarch64 := linux-arm64.tar.gz 0dfa90d9c80b232d017b6d14432306e47ed491eb9e99efdf2a8c2b4e261ee184
OPENCODE_ARCHIVE_Linux_arm64 := $(OPENCODE_ARCHIVE_Linux_aarch64)
OPENCODE_ARCHIVE_Linux_x86_64 := linux-x64-baseline.tar.gz 528ca8f31e1260ac12e3a1898227637fec5254fd0286f0b56dbe740b8ba87217
# On a platform without a pinned archive these stay empty and the stock tests skip.
OPENCODE_ARCHIVE := $(OPENCODE_ARCHIVE_$(shell uname -s)_$(shell uname -m))
OPENCODE_BINARY := $(if $(OPENCODE_ARCHIVE),.tmp/opencode/$(OPENCODE_VERSION)/opencode)
STOCK_OPENCODE_ENV := $(if $(OPENCODE_BINARY),KINGDOM_OPENCODE_V2_TEST_BINARY=$(abspath $(OPENCODE_BINARY)))
STOCK_OPENCODE_NOTICE := $(if $(OPENCODE_BINARY),:,echo "No OpenCode release is pinned for this platform, so the stock OpenCode tests skip.")
# Requires native isolation on Linux and Windows and runs the pinned browser's
# tests. `make test-sandbox` runs the sandbox packages this way; `make test
# SANDBOX=1` runs every package this way, the preview tests included, as CI does.
SANDBOX_TEST_ENV := KINGDOM_TEST_LINUX_NATIVE_SANDBOX=1 KINGDOM_TEST_WINDOWS_SANDBOX=1 KINGDOM_TEST_BROWSER_CACHE=$(abspath .tmp/browser)

OPENAPI_SPEC ?= contracts/openapi/openapi.yaml
OPENAPI_GENERATED ?= internal/apigen/types.gen.go
WEB_OPENAPI_GENERATED ?= web/src/api/schema.ts
WEB_THEME_VALIDATOR ?= web/src/theme/manifest-validator.gen.js
# Core package coverage counts every test that runs core code, not only the core packages' own tests: much of the core
# is exercised through the API, planning and orchestration. `make test` records it as it runs.
CORE_COVERAGE_PACKAGES := ./internal/core/workflow,./internal/state,./internal/core/policyguard,./internal/core/schemas
CORE_COVERAGE_PROFILE := .tmp/core.cover.out
CORE_COVERAGE_MIN ?= 72.0

WORKDIR_ID := $(shell printf '%s' '$(CURDIR)' | cksum | awk '{print $$1}')
WEB_NODE_MODULES_STAMP := web/node_modules/.pnpm-ready-$(WORKDIR_ID).stamp
WEB_DIST_INDEX := web/dist/index.html
KD_BINARY := bin/kd
THEME_INPUTS := $(shell find contracts/theme -type f)

WEB_BUILD_INPUTS := $(shell find web/src web/public -type f) \
	$(shell find web -maxdepth 1 -type f \( -name '*.html' -o -name '*.json' -o -name '*.js' -o -name '*.ts' \)) \
	$(THEME_INPUTS) Makefile
KD_GO_SOURCES := $(shell find cmd internal web contracts policies -type f -name '*.go' ! -name '*_test.go')
EMBEDDED_ASSETS := $(shell find internal/bootstrapassets/files -type f) $(wildcard contracts/schemas/*.json policies/*.yaml)
DB_MIGRATIONS := $(shell find internal/dbmigrations -maxdepth 1 -type f -name '*.sql')

.PHONY: help install build dev-web test test-web lint-web test-race test-integration test-e2e test-github-smoke test-opencode-security-smoke test-sandbox vet fmt-check tidy-check vulncheck lint-ci coverage-core scripts-check verify contracts-generate contracts-check openapi-lint tool-versions

##@ Setup and Build
help: ## Show supported make targets
	@awk 'BEGIN {FS = ":.*## "} /^##@/ {if (printed++) printf "\n"; print substr($$0, 5) ":"; next} /^[a-zA-Z0-9_.-]+:.*## / {printf "  %-18s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

install: $(WEB_DIST_INDEX) ## Install `kd` with the embedded web UI
	$(GO) install ./cmd/kd
	@printf 'Installed kd to %s\nNext steps:\n  export PATH="$$PATH:%s"\n  kd init\n  kd summon\nPrerequisite: ensure opencode is installed and authenticated.\n' "$(GOBIN)" "$(GOBIN)"

build: $(KD_BINARY) ## Build the local `kd` binary into `bin/`

dev-web: $(WEB_NODE_MODULES_STAMP) ## Start the web app in Vite dev mode
	$(WEB_PNPM) dev

##@ Verification
test: $(WEB_DIST_INDEX) $(OPENCODE_BINARY) ## Run `go test ./...` and record core package coverage; SANDBOX=1 adds the sandbox tests
	@mkdir -p $(dir $(CORE_COVERAGE_PROFILE))
	@$(STOCK_OPENCODE_NOTICE)
	$(STOCK_OPENCODE_ENV) $(if $(SANDBOX),$(SANDBOX_TEST_ENV)) $(GO) test -coverpkg=$(CORE_COVERAGE_PACKAGES) -coverprofile=$(CORE_COVERAGE_PROFILE) ./...

test-web: $(WEB_NODE_MODULES_STAMP) ## Run the frontend unit test suite
	$(WEB_PNPM) test

lint-web: $(WEB_NODE_MODULES_STAMP) ## Run frontend lint with zero warnings
	$(WEB_PNPM) lint

# test-race exercises the planning + state packages under the race detector.
# Critical for the streaming sequence cursor and lease-fenced terminal writes -
# both are concurrent paths where a missed race would silently violate the
# UNIQUE(operation_id, seq) constraint or let a stale worker mark a terminal
# state. Scoped to the planning subtree to keep CI wall-clock reasonable;
# extend to ./... if you suspect regressions outside this area.
test-race: $(WEB_DIST_INDEX) ## Run the targeted race-enabled Go test suite
	$(GO) test -race ./internal/state/... ./internal/planning/... ./internal/api/...

test-integration: $(WEB_DIST_INDEX) ## Run the integration test suite
	$(GO) test ./tests/integration/...

test-e2e: $(WEB_DIST_INDEX) ## Run the end-to-end test suite
	$(GO) test ./tests/e2e/...

test-github-smoke: ## Run the opt-in live GitHub App smoke test
	KINGDOM_GITHUB_LIVE_SMOKE=1 $(GO) test ./internal/external/github -run '^TestLiveGitHubAppSmoke$$' -count=1 -v

test-opencode-security-smoke: ## Run the opt-in live adversarial planner containment test
	KINGDOM_LIVE_OPENCODE_SECURITY_TEST=1 $(GO) test ./internal/planning -run '^TestLiveAdversarialExternalPlannerContainment$$' -count=1 -v

test-sandbox: $(OPENCODE_BINARY) ## Run the sandbox tests, the pinned browser's included, and require native isolation on Linux and Windows
	@$(STOCK_OPENCODE_NOTICE)
	$(STOCK_OPENCODE_ENV) $(SANDBOX_TEST_ENV) $(GO) test -count=1 ./internal/processguardian/... ./internal/commandsandbox ./internal/providers/opencode ./internal/browserinstall ./internal/browserruntime ./internal/agentbrowser

vet: $(WEB_DIST_INDEX) ## Run `go vet ./...` for each supported operating system
	@for goos in $(VET_GOOS); do \
		echo "GOOS=$$goos $(GO) vet ./..."; \
		GOOS=$$goos $(GO) vet ./... || exit 1; \
	done

tidy-check: ## Check that go.mod and go.sum are tidy
	$(GO) mod tidy -diff

vulncheck: $(WEB_DIST_INDEX) ## Report known vulnerabilities that Kingdom's code reaches
	$(GO) run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

lint-ci: ## Lint the GitHub workflows and shell scripts (needs ShellCheck and pipx)
	$(GO) run github.com/rhysd/actionlint/cmd/actionlint@$(ACTIONLINT_VERSION)
	shellcheck scripts/*.sh .github/actions/*/*.sh
	pipx run zizmor==$(ZIZMOR_VERSION) .

fmt-check: ## Check that every Go file is gofmt-formatted
	@unformatted="$$($(GOFMT) -l $$(git ls-files '*.go'))" || exit 1; \
	if [ -n "$$unformatted" ]; then echo "gofmt -w these files:"; echo "$$unformatted"; exit 1; fi

coverage-core: test ## Check the core coverage gate
	@$(GO) tool cover -func=$(CORE_COVERAGE_PROFILE) | awk -v min=$(CORE_COVERAGE_MIN) ' \
		/^total:/ { total = $$3; sub(/%/, "", total) } \
		END { \
			if (total == "") { print "core coverage: no total in $(CORE_COVERAGE_PROFILE)"; exit 1 } \
			if (total + 0 < min + 0) { printf "core coverage %s%% is below the %s%% minimum\n", total, min; exit 1 } \
			printf "core coverage %s%% (minimum %s%%)\n", total, min \
		}'

scripts-check: ## Run lightweight script verification checks
	bash -n scripts/*.sh
	python3 -m unittest discover -s scripts/tests -p "test_*.py"

verify: test test-web lint-web test-race vet fmt-check tidy-check coverage-core contracts-check scripts-check ## Run the main verification sweep

##@ Contracts
contracts-check: $(WEB_NODE_MODULES_STAMP) ## Verify generated contracts are up to date
	$(WEB_NODE) ../scripts/generate_theme_contract.mjs --check
	$(WEB_NODE) ../scripts/generate_theme_validator.mjs --check
	@tmp_dir="$$(mktemp -d)"; trap 'rm -rf "$$tmp_dir"' EXIT; \
	$(GO) run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@$(OAPI_CODEGEN_VERSION) -generate types,client,spec -package apigen -o "$$tmp_dir/types.gen.go" $(OPENAPI_SPEC); \
	($(WEB_PNPM) exec openapi-typescript ../$(OPENAPI_SPEC) -o "$$tmp_dir/schema.ts"); \
	cmp -s "$$tmp_dir/types.gen.go" $(OPENAPI_GENERATED) || { diff -u $(OPENAPI_GENERATED) "$$tmp_dir/types.gen.go"; exit 1; }; \
	cmp -s "$$tmp_dir/schema.ts" $(WEB_OPENAPI_GENERATED) || { diff -u $(WEB_OPENAPI_GENERATED) "$$tmp_dir/schema.ts"; exit 1; }; \
	printf 'Generated OpenAPI contracts are current.\n'

openapi-lint: $(WEB_NODE_MODULES_STAMP) ## Lint the OpenAPI spec with Redocly
	$(WEB_PNPM) exec redocly lint ../$(OPENAPI_SPEC)

##@ Utilities
tool-versions: $(WEB_NODE_MODULES_STAMP) ## Print the tool versions Kingdom builds with
	@printf "Go: %s\nNode: %s\npnpm: %s\noapi-codegen: %s\ngovulncheck: %s\nactionlint: %s\nzizmor: %s\nOpenCode: %s\n" \
		"$$($(GO) env GOVERSION | sed 's/^go//')" \
		"$$($(WEB_NODE) --version | sed 's/^v//')" \
		"$$($(WEB_PNPM) --version)" \
		"$(OAPI_CODEGEN_VERSION)" "$(GOVULNCHECK_VERSION)" "$(ACTIONLINT_VERSION)" "$(ZIZMOR_VERSION)" "$(OPENCODE_VERSION)"

# Internal targets
contracts-generate: $(OPENAPI_GENERATED) $(WEB_OPENAPI_GENERATED) $(WEB_THEME_VALIDATOR)

ifneq ($(OPENCODE_BINARY),)
$(OPENCODE_BINARY):
	scripts/fetch_opencode.sh https://opencode.ai/files/bin/$(OPENCODE_VERSION)/opencode-$(word 1,$(OPENCODE_ARCHIVE)) $(word 2,$(OPENCODE_ARCHIVE)) $@
endif

$(OPENAPI_SPEC): contracts/theme/theme.schema.json scripts/generate_theme_contract.mjs | $(WEB_NODE_MODULES_STAMP)
	$(WEB_NODE) ../scripts/generate_theme_contract.mjs

$(WEB_THEME_VALIDATOR): contracts/theme/theme.schema.json scripts/generate_theme_validator.mjs $(WEB_NODE_MODULES_STAMP)
	$(WEB_NODE) ../scripts/generate_theme_validator.mjs

$(WEB_NODE_MODULES_STAMP): web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml Makefile
	rm -rf web/node_modules
	$(WEB_PNPM) install --frozen-lockfile
	touch $@

$(WEB_DIST_INDEX): $(WEB_BUILD_INPUTS) $(WEB_NODE_MODULES_STAMP)
	$(WEB_PNPM) build

$(KD_BINARY): $(KD_GO_SOURCES) $(EMBEDDED_ASSETS) $(DB_MIGRATIONS) $(THEME_INPUTS) go.mod go.sum $(WEB_DIST_INDEX)
	mkdir -p bin
	$(GO) build -o $@ ./cmd/kd

$(OPENAPI_GENERATED): $(OPENAPI_SPEC) Makefile
	$(GO) run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@$(OAPI_CODEGEN_VERSION) -generate types,client,spec -package apigen -o $(OPENAPI_GENERATED) $(OPENAPI_SPEC)

$(WEB_OPENAPI_GENERATED): $(OPENAPI_SPEC) $(WEB_NODE_MODULES_STAMP)
	$(WEB_PNPM) exec openapi-typescript ../$(OPENAPI_SPEC) -o src/api/schema.ts
