GOLANGCI_LINT_VERSION := v2.15.0
TOOL := go tool -modfile=tools/go.mod
LINT := bin/golangci-lint

-include .env
export DATABASE_URL TEST_DATABASE_URL TEST_REDIS_URL

.DEFAULT_GOAL := help
.PHONY: help doctor infra down migrate fmt fmt-check lint test vuln check gen

help: ## Show this list
	@grep -E '^[a-zA-Z_./-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-14s %s\n", $$1, $$2}'

doctor: ## Check Go, Docker and Docker Compose are installed and running
	@command -v go >/dev/null || { echo "Go belum terpasang. Jalankan: brew install go"; exit 1; }
	@command -v docker >/dev/null || { echo "Docker belum terpasang. Jalankan: brew install --cask docker"; exit 1; }
	@docker compose version >/dev/null 2>&1 || { echo "Docker Compose tidak ditemukan. Update Docker Desktop ke versi terbaru."; exit 1; }
	@docker info >/dev/null 2>&1 || { echo "Docker belum jalan. Buka Docker Desktop dulu, tunggu sampai ikon paus diam, lalu ulangi."; exit 1; }
	@echo "OK: Go, Docker dan Docker Compose siap."

infra: ## Start Postgres and Redis in Docker and wait until healthy
	docker compose up -d --wait db redis

down: ## Stop the containers (data stays in the volumes)
	docker compose down

$(LINT): ## Install golangci-lint into bin/ (pinned version)
	curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/$(GOLANGCI_LINT_VERSION)/install.sh | sh -s -- -b bin $(GOLANGCI_LINT_VERSION)

fmt: $(LINT) ## Format code (gofumpt + goimports)
	$(LINT) fmt

fmt-check: $(LINT) ## Fail if any file is not formatted
	@out=$$($(LINT) fmt --diff 2>&1) || { echo "$$out"; echo "Formatter gagal jalan."; exit 1; }; test -z "$$out" || { echo "$$out"; echo "Ada file yang belum rapi atau formatter memberi peringatan. Jalankan: make fmt"; exit 1; }

lint: $(LINT) ## Run golangci-lint
	$(LINT) run ./...

migrate: ## Apply pending migrations to DATABASE_URL (run make infra first)
	go run ./cmd/fmsctl migrate up

test: ## Run tests with the race detector (needs make infra and .env)
	@test -n "$$TEST_DATABASE_URL" && test -n "$$TEST_REDIS_URL" || { echo "isi TEST_DATABASE_URL dan TEST_REDIS_URL di .env, lalu jalankan make infra"; exit 1; }
	go test -race ./...

vuln: ## Scan dependencies and stdlib with govulncheck
	$(TOOL) govulncheck ./...

check: fmt-check lint test vuln ## Format check, lint, tests, govulncheck (green before every commit)

gen: ## Code generation (sqlc is added in a later task)
	@:
