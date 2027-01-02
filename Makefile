GOLANGCI_LINT_VERSION := v2.15.0
TOOL := go tool -modfile=tools/go.mod
LINT := bin/golangci-lint
LINT_VERSIONED := $(LINT)-$(GOLANGCI_LINT_VERSION)

# .env is read as Make syntax, so keep it to KEY=VALUE with no quotes and no $ or # in values.
# A bare export passes every variable from .env on, so a new setting needs no change here.
-include .env
export

.DEFAULT_GOAL := help
.PHONY: help setup dev worker ingest doctor infra openapi openapi-check replay-up replay replay-data replay-golden down migrate migrate-new site-add site-list seed reset fmt fmt-check lint fma-check test vuln check gen gen-check test-env mapconv-build mapconv parity-build-old parity-up parity-reset parity-down parity

# Replay recordings over 25 MB live in this GitHub release (checked against the committed .sha256 files).
REPLAY_RELEASE := replay-2026-12-03
RECORDING ?= testdata/replay/bka-2026-11-05-DS.stream.ndjson.gz
REPLAY_OUT ?= parity/out/replay
# CI golden: old-side output of the first 2 h of the bka DS shift (starts 22:00Z recorded time), gzipped per file.
# Keep GOLDEN_UNTIL equal to --until in the worker-replay job of .github/workflows/ci.yml.
GOLDEN_RECORDING := testdata/replay/bka-2026-11-05-DS.stream.ndjson.gz
GOLDEN := testdata/replay/golden/bka-2026-11-05-DS
GOLDEN_UNTIL := 2026-11-05T00:00:00Z

# Parity stack (tools/parity/README.md). PARITY_NOW is the pinned clock of both sides: the day shift of the bka fixture
# anchor. The committed parity/live-fixture.json is generated for this value (tools/parity/live-fixture.sh --check).
PARITY_NOW ?= 2026-12-03T02:00:00Z
OLD_REPO ?= ../perspective-fms

help: ## Show this list
	@grep -E '^[a-zA-Z_./-]+:.*## ' $(firstword $(MAKEFILE_LIST)) | awk -F':.*## ' '{printf "  %-14s %s\n", $$1, $$2}'

setup: doctor ## One-time setup after clone: tools, .env, git hooks, infra, migrations
	@test -f .env || { cp .env.example .env && echo "Membuat .env dari .env.example"; }
	go mod download
	$(TOOL) sqlc version
	$(TOOL) air -v
	$(TOOL) govulncheck -version
	$(TOOL) dbmate --version
	$(MAKE) $(LINT)
	git config core.hooksPath .githooks
	docker compose up -d --wait --no-recreate db redis # keeps containers that another clone already started
	$(MAKE) site-add SITE=bka # sub-make, because .env may not have existed when this make started
	@echo "Siap. Jalankan: make dev"

dev: doctor infra migrate ## Postgres, Redis, one worker per active site and the api with hot reload (restart make dev after worker changes)
	scripts/workers.sh & pid=$$!; trap 'kill $$pid 2>/dev/null' EXIT INT TERM; $(TOOL) air -c .air.toml

worker: ## Run only the workers (streams, timers), one per active site (SITE=<id>: only that one)
	scripts/workers.sh $(SITE)

ingest: ## Run the McEasy GPS webhook receiver for every site on INGEST_PORT (needs MCEASY_WEBHOOK_SECRET in .env)
	go run ./cmd/ingest

doctor: ## Check Go, Docker and Docker Compose are installed and running
	@command -v go >/dev/null || { echo "Go belum terpasang. Jalankan: brew install go"; exit 1; }
	@command -v docker >/dev/null || { echo "Docker belum terpasang. Jalankan: brew install --cask docker"; exit 1; }
	@docker compose version >/dev/null 2>&1 || { echo "Docker Compose tidak ditemukan. Update Docker Desktop ke versi terbaru."; exit 1; }
	@docker info >/dev/null 2>&1 || { echo "Docker belum jalan. Buka Docker Desktop dulu, tunggu sampai ikon paus diam, lalu ulangi."; exit 1; }
	@echo "OK: Go, Docker dan Docker Compose siap."

infra: ## Start Postgres and Redis in Docker and wait until healthy
	docker compose up -d --wait db redis

replay-up: ## Start only the two replay Redis servers (cmd/replay); naming them leaves db and redis alone
	docker compose --profile replay up -d --wait redis-replay-old redis-replay-new

replay-data: ## Download the large replay recordings (GitHub release) and check their SHA-256
	cd testdata/replay && gh release download $(REPLAY_RELEASE) --skip-existing && shasum -a 256 -c *.sha256

replay: replay-up ## Replay a recorded shift on the old and the new worker, then diff (RECORDING=..., UNTIL=ISO time)
	go run ./cmd/replay run --side old --recording $(RECORDING) --out $(REPLAY_OUT)/old $(if $(UNTIL),--until $(UNTIL))
	go run ./cmd/replay run --side new --recording $(RECORDING) --out $(REPLAY_OUT)/new $(if $(UNTIL),--until $(UNTIL))
	go run ./cmd/replay diff $(REPLAY_OUT)/old $(REPLAY_OUT)/new --report $(REPLAY_OUT)/report.md

replay-golden: replay-up ## Old worker on the first 2 h of bka into the CI golden (gzipped per file, none over 25 MB; needs the old repo)
	@case "$(GOLDEN)" in *..*|*' '*) echo "GOLDEN tidak boleh berisi .. atau spasi: $(GOLDEN)"; exit 1;; testdata/replay/golden/?*) ;; *) echo "GOLDEN harus di bawah testdata/replay/golden/: $(GOLDEN)"; exit 1;; esac
	rm -rf $(GOLDEN)
	go run ./cmd/replay run --side old --recording $(GOLDEN_RECORDING) --until $(GOLDEN_UNTIL) --out $(GOLDEN)
	find $(GOLDEN) -type f ! -name '*.gz' -exec gzip -9n {} +
	@big=$$(find $(GOLDEN) -type f -size +25M); test -z "$$big" || { echo "Lebih dari 25 MB, tidak boleh di-commit: $$big"; exit 1; }
	du -sh $(GOLDEN)

test-env: ## Test slot N=1..9: database fms_test_sN and Redis fms-be-test-redis-N on 64N0 (idempotent), prints the two exports
	@scripts/test-env.sh "$(N)"

mapconv-build: ## Build the old mapconv image fms-mapconv:current from `git archive dev` of OLD_REPO (skipped when built)
	tools/mapconv/build.sh $(OLD_REPO)

mapconv: ## Start mapconv (basemap conversion, old image MAPCONV_IMAGE) for SITE=<id> (run make infra first); maps in data/local/site-maps/<id>
	scripts/mapconv.sh $(SITE)

parity-build-old: ## Build the old web image from `git archive dev` of OLD_REPO (skipped when that commit is already built)
	tools/parity/build-old.sh $(OLD_REPO)

parity-up: ## Start the parity stack: old web :3291, new api :3292, Redis :6393 and :6394 (needs make infra and parity-build-old)
	OLD_REPO=$(OLD_REPO) tools/parity/stack.sh up

parity-reset: ## Make fms_parity_ms_old and fms_parity_ms_new again with site bka (PARITY_NOW), flush both Redis, pin sim:clock, load the live fixture
	OLD_REPO=$(OLD_REPO) PARITY_NOW=$(PARITY_NOW) tools/parity/stack.sh reset

parity-down: ## Stop the api and remove old-web and the two parity Redis servers (databases stay)
	tools/parity/stack.sh down

parity: parity-reset ## Reset the parity stack, then compare old and new over parity/cases (stack must be up; PARITY_GATE='METHOD /path,...' gates those handlers)
	go run ./cmd/parity compare --site bka --old http://127.0.0.1:3291 --new http://127.0.0.1:3292 \
		--old-db "postgres://fms:fms_dev_pw@127.0.0.1:5442/fms_parity_ms_old?sslmode=disable&search_path=bka,public" \
		--new-db "postgres://fms:fms_dev_pw@127.0.0.1:5442/fms_parity_ms_new?sslmode=disable&search_path=bka,public" \
		--old-redis redis://127.0.0.1:6393/1 --new-redis redis://127.0.0.1:6394/1 $(if $(PARITY_GATE),--gate "$(PARITY_GATE)")

down: ## Stop the containers (data stays in the volumes)
	docker compose --profile mapconv down

migrate-new: ## Create a migration file: make migrate-new name=add_something
	@echo "$$name" | grep -Eq '^[a-z0-9_]+$$' || { echo "Pakai: make migrate-new name=nama_migrasi (huruf kecil, angka, garis bawah)"; exit 1; }
	$(TOOL) dbmate --migrations-dir db/migrations new "$$name"

reset: ## Empty the local dev database (every site), then add SITE again (default bka) with its data
	scripts/recreate-db.sh
	$(MAKE) site-add SITE=$(or $(SITE),bka)

$(LINT): $(LINT_VERSIONED) ## Point bin/golangci-lint at the pinned version
	ln -sf $(notdir $(LINT_VERSIONED)) $(LINT)

# Keyed on the version, so bumping GOLANGCI_LINT_VERSION installs the new one by itself.
$(LINT_VERSIONED):
	rm -f $(LINT)
	curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/$(GOLANGCI_LINT_VERSION)/install.sh | sh -s -- -b bin $(GOLANGCI_LINT_VERSION)
	mv $(LINT) $(LINT_VERSIONED)

fmt: $(LINT) ## Format code (gofumpt + goimports)
	$(LINT) fmt

fmt-check: $(LINT) ## Fail if any file is not formatted
	@out=$$($(LINT) fmt --diff 2>&1) || { echo "$$out"; echo "Formatter gagal jalan."; exit 1; }; test -z "$$out" || { echo "$$out"; echo "Ada file yang belum rapi atau formatter memberi peringatan. Jalankan: make fmt"; exit 1; }

lint: $(LINT) ## Run golangci-lint
	$(LINT) run ./...

migrate: ## Apply pending migrations to schema core and to every site (run make infra first)
	go run ./cmd/fmsctl migrate up

site-add: ## Create, migrate and register a site, then seed it when it is empty: make site-add SITE=bka|wbn|mbma (safe to repeat)
	go run ./cmd/fmsctl site add $(SITE)

site-list: ## Sites in core.site with their Redis number
	go run ./cmd/fmsctl site list

seed: ## Isi ulang satu site dari fixture: make seed SITE=bka|wbn|mbma. Data lama site itu hilang!
	go run ./cmd/fmsctl seed --profile $(SITE)

test: ## Run tests with the race detector (needs make infra and .env)
	@test -n "$$TEST_DATABASE_URL" && test -n "$$TEST_REDIS_URL" || { echo "isi TEST_DATABASE_URL dan TEST_REDIS_URL di .env, lalu jalankan make infra"; exit 1; }
	@# -p 1: packages share one test Redis db, so parallel packages see each other's PUBLISH/XADD
	go test -race -p 1 ./...

vuln: ## Scan dependencies and stdlib with govulncheck
	$(TOOL) govulncheck ./...

check: gen-check openapi-check fmt-check lint fma-check test vuln ## Generated code, OpenAPI, format check, lint, FMA check, tests, govulncheck (green before every commit)

openapi: ## Write docs/api/openapi.json from the registered routes (no DB or Redis needed)
	go run ./cmd/api openapi > docs/api/openapi.json.tmp || { rm -f docs/api/openapi.json.tmp; exit 1; }
	mv docs/api/openapi.json.tmp docs/api/openapi.json

openapi-check: ## Fail if docs/api/openapi.json is out of date with the routes
	@go run ./cmd/api openapi | diff -u docs/api/openapi.json - || { echo "docs/api/openapi.json belum diperbarui. Jalankan: make openapi"; exit 1; }

fma-check: ## Fail if the arm64 build of our code has a fused multiply-add (JS parity, see .claude/rules/domain.md)
	scripts/fma-check.sh

gen: ## Generate Go code from db/queries with sqlc (writes internal/dbgen)
	$(TOOL) sqlc generate

gen-check: ## Fail if internal/dbgen is out of date with db/migrations and db/queries
	@$(TOOL) sqlc diff || { echo "Kode sqlc belum di-generate. Jalankan: make gen"; exit 1; }
