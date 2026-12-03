GOLANGCI_LINT_VERSION := v2.15.0
TOOL := go tool -modfile=tools/go.mod
LINT := bin/golangci-lint
LINT_VERSIONED := $(LINT)-$(GOLANGCI_LINT_VERSION)

# .env is read as Make syntax, so keep it to KEY=VALUE with no quotes and no $ or # in values.
# A bare export passes every variable from .env on, so a new setting needs no change here.
-include .env
export

.DEFAULT_GOAL := help
.PHONY: help setup dev doctor infra replay-up down migrate migrate-new seed reset fmt fmt-check lint fma-check test vuln check gen gen-check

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
	$(MAKE) migrate
	go run ./cmd/fmsctl seed --if-empty # rerunning setup never wipes existing data
	@echo "Siap. Jalankan: make dev"

dev: doctor infra migrate ## Postgres, Redis and the api with hot reload (the worker joins in a later phase)
	$(TOOL) air -c .air.toml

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

down: ## Stop the containers (data stays in the volumes)
	docker compose down

migrate-new: ## Create a migration file: make migrate-new name=add_something
	@echo "$$name" | grep -Eq '^[a-z0-9_]+$$' || { echo "Pakai: make migrate-new name=nama_migrasi (huruf kecil, angka, garis bawah)"; exit 1; }
	$(TOOL) dbmate --migrations-dir db/migrations new "$$name"

reset: ## Empty the local dev database, migrate and seed again (data is lost)
	scripts/recreate-db.sh
	$(MAKE) migrate
	$(MAKE) seed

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

migrate: ## Apply pending migrations to DATABASE_URL (run make infra first)
	go run ./cmd/fmsctl migrate up

seed: ## Isi ulang database dari fixture (PROFILE=bka|wbn). Data lama hilang!
	go run ./cmd/fmsctl seed $(if $(PROFILE),--profile $(PROFILE))

test: ## Run tests with the race detector (needs make infra and .env)
	@test -n "$$TEST_DATABASE_URL" && test -n "$$TEST_REDIS_URL" || { echo "isi TEST_DATABASE_URL dan TEST_REDIS_URL di .env, lalu jalankan make infra"; exit 1; }
	go test -race ./...

vuln: ## Scan dependencies and stdlib with govulncheck
	$(TOOL) govulncheck ./...

check: gen-check fmt-check lint fma-check test vuln ## Generated code, format check, lint, FMA check, tests, govulncheck (green before every commit)

fma-check: ## Fail if the arm64 build of our code has a fused multiply-add (JS parity, see CLAUDE.md)
	scripts/fma-check.sh

gen: ## Generate Go code from db/queries with sqlc (writes internal/dbgen)
	$(TOOL) sqlc generate

gen-check: ## Fail if internal/dbgen is out of date with db/migrations and db/queries
	@$(TOOL) sqlc diff || { echo "Kode sqlc belum di-generate. Jalankan: make gen"; exit 1; }
