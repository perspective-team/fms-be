# fms-be Phase 0 and 1: Foundation and Parity Harness Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A Go repo where a fresh clone runs `make setup` then `make dev`, `make check` is green in CI, `GET /api/health` matches the old backend, and a parity harness records and compares responses of the old and new backends.

**Architecture:** One Go module `github.com/perspective-team/fms-be` with programs `cmd/api` and `cmd/fmsctl`. Shared infrastructure in `internal/platform/*`, error codes in `internal/apperr`, HTTP via Huma v2 on `net/http` ServeMux. Parity harness is a separate program `cmd/parity` with its cases in `parity/cases/`.

**Tech Stack:** Go 1.27, Huma v2, pgx v5, go-redis v9, dbmate v2 (library), caarlos0/env v11, testify; tools sqlc, air, govulncheck, dbmate CLI in `tools/go.mod`; golangci-lint v2 binary; Docker `timescale/timescaledb-ha` pg18, `redis:8`.

**Spec:** `docs/DESIGN.md` (sections 8, 8a, 9, 12a).

## Global Constraints

- Module path `github.com/perspective-team/fms-be`; `go 1.27` plus a `toolchain go1.27.x` line.
- Only libraries listed in DESIGN section 8; anything else needs Abel's approval (rule 9).
- Error body `{"error":{"code":"...","message":"..."}}`, success body `{"data":...}`; codes exactly `UNAUTHORIZED`, `FORBIDDEN`, `NOT_FOUND`, `BAD_REQUEST`, `CONFLICT`, `VALIDATION`, `INTERNAL`.
- Message for `INTERNAL`: `Terjadi kesalahan di server. Coba lagi sebentar lagi, kalau masih gagal hubungi admin.` (not translated, as in the old backend).
- Go names MixedCaps; no ALL_CAPS identifiers (revive `var-naming`).
- Every DB and Redis call takes a `context.Context` with a timeout.
- Commits: conventional, English, no Claude attribution lines; never commit `.env`.
- Docs in Indonesian for Abel (`README.md`, `docs/PROGRESS.md`, `docs/QUESTIONS.md`), code comments in English, one line, only the why.
- Old repos (`perspective-fms`, `be-fms`, `fe-fms`) are read-only references.

## Review Focus

- Docker not running during `make setup`: setup must stop with a clear Indonesian message naming the fix, not a stack trace. Test in Task 7.
- `.env` already present: `make setup` must not overwrite it. Test in Task 7.
- DB or Redis down while api runs: `/api/health` returns 503 with `degraded` and the down part, within 1.5 s per probe. Test in Task 5.
- Panic inside a handler: response is the `INTERNAL` JSON with 500, the process keeps serving, the panic is logged once. Test in Task 4.
- Parity comparison of a field listed as allowed difference must still fail if the field is missing on one side. Test in Task 9.

---

### Task 1: Repo skeleton, rules and tracking files

**Files:**
- Create: `go.mod`, `.gitignore`, `.editorconfig`, `CLAUDE.md`, `AGENTS.md` (symlink to `CLAUDE.md`), `README.md`, `docs/PLAN.md`, `docs/PROGRESS.md`, `docs/TODO.md`, `docs/QUESTIONS.md`

**Interfaces:**
- Produces: module path; the rule list every later task follows.

- [ ] **Step 1:** `go mod init github.com/perspective-team/fms-be`, then set `go 1.27` and a pinned `toolchain` line. Run `go version` inside the repo. Expected: Go 1.27.x (auto-downloaded if the local Go is older).
- [ ] **Step 2:** Write `CLAUDE.md`: DESIGN section 8a rules 1 to 14 verbatim, the shell rules from the user's global CLAUDE.md, the parity definition of done, the list of make targets. `README.md` in Indonesian: what this repo is, prerequisites (Docker Desktop, Go ≥ 1.21), `make setup`, `make dev`, `make check`.
- [ ] **Step 3:** `docs/PLAN.md`: the phase table from DESIGN section 10 with a link per phase to its plan file (this file for 0 and 1, "to be written" for 2 to 7). `docs/PROGRESS.md` with the report format from the user's global CLAUDE.md. `docs/TODO.md` (empty sections Now, Next, Later). `docs/QUESTIONS.md` with sections Terbuka and Sudah dijawab, prefilled with Q-1, Q-2, Q-4, Q-5 from DESIGN section 12 and Q-3 under Sudah dijawab.
- [ ] **Step 4:** `.gitignore` covers `.env`, `bin/`, `tmp/`, `coverage.out`, `parity/out/`.
- [ ] **Step 5:** Commit `chore: add repo skeleton, rules and tracking docs`.

### Task 2: Tooling, lint and `make check`

**Files:**
- Create: `tools/go.mod`, `tools/go.sum`, `.golangci.yml`, `Makefile`, `internal/version/version.go`, `internal/version/version_test.go`

**Interfaces:**
- Produces: make targets `doctor`, `check`, `lint`, `test`, `fmt`, `gen` (empty for now); variable `TOOL := go tool -modfile=tools/go.mod`; `bin/golangci-lint` pinned by `GOLANGCI_LINT_VERSION`.

- [ ] **Step 1:** Write `internal/version/version_test.go`: `TestString` asserts `version.String()` returns `"dev"` when `version.Commit` is empty and the commit value otherwise.
- [ ] **Step 2:** Run `go test ./internal/version/`. Expected: FAIL, package missing.
- [ ] **Step 3:** Implement `var Commit string` and `func String() string` in `internal/version/version.go` (set via `-ldflags` in the Docker build).
- [ ] **Step 4:** `tools/go.mod` with `tool` lines for `github.com/sqlc-dev/sqlc/cmd/sqlc`, `github.com/air-verse/air`, `golang.org/x/vuln/cmd/govulncheck`, `github.com/amacneil/dbmate/v2`; versions = latest at time of writing, recorded in the file.
- [ ] **Step 5:** `.golangci.yml` (v2 format): formatters gofumpt and goimports; linters at least `errcheck`, `govet`, `staticcheck`, `revive` (with `var-naming`), `goconst`, `mnd`, `depguard` (rule: `internal/platform/**` must not import domain packages; nothing imports `internal/dbgen` except `repository.go` files), `funlen` (80 lines), `cyclop` (15), `gosec`, `contextcheck`, `noctx`.
- [ ] **Step 6:** `Makefile` targets: `doctor` (checks `go`, `docker`, `docker compose`, Docker daemon running; on failure prints the install or start command in Indonesian and exits 1), `bin/golangci-lint` (official install script, pinned version), `fmt`, `lint`, `test` (`go test -race ./...`), `vuln` (`$(TOOL) govulncheck ./...`), `check: fmt-check lint test vuln`, `help` listing `##` comments.
- [ ] **Step 7:** Run `make check`. Expected: PASS, 1 test.
- [ ] **Step 8:** Commit `build: add tooling, lint config and make check`.

### Task 3: Config

**Files:**
- Create: `internal/platform/config/config.go`, `internal/platform/config/config_test.go`, `.env.example`

**Interfaces:**
- Produces: `type Config struct { HTTPAddr string; DatabaseURL string; RedisURL string; SiteTZ string; SessionSecret string; LogLevel string; ShutdownTimeout time.Duration }` and `func Load() (Config, error)`. Env names `HTTP_ADDR` (default `:4000`), `DATABASE_URL` (required), `REDIS_URL` (required), `SITE_TZ` (default `Asia/Makassar`), `SESSION_SECRET` (required, min 32 chars), `LOG_LEVEL` (default `info`), `SHUTDOWN_TIMEOUT` (default `15s`).

- [ ] **Step 1:** Tests: `TestLoadDefaults` (only required vars set; defaults as above), `TestLoadMissingRequired` (no `DATABASE_URL` gives an error naming `DATABASE_URL`), `TestLoadShortSecret` (31-char secret is rejected), `TestLoadBadTZ` (`SITE_TZ=Mars/Base` rejected).
- [ ] **Step 2:** Run `go test ./internal/platform/config/`. Expected: FAIL.
- [ ] **Step 3:** Implement with `env.ParseAs[Config]()` plus a `validate()` for secret length and `time.LoadLocation(SiteTZ)`. Import `_ "time/tzdata"` in this package.
- [ ] **Step 4:** `.env.example` lists exactly these keys with dev values and an Indonesian comment each. Run tests. Expected: PASS.
- [ ] **Step 5:** Commit `feat(config): load and validate settings from env`.

### Task 4: apperr, messages and the HTTP error contract

**Files:**
- Create: `internal/apperr/codes.go`, `internal/apperr/error.go`, `internal/apperr/error_test.go`, `internal/i18n/i18n.go`, `internal/i18n/en.go`, `internal/i18n/i18n_test.go`, `internal/platform/httpx/huma.go`, `internal/platform/httpx/middleware.go`, `internal/platform/httpx/httpx_test.go`

**Interfaces:**
- Produces:
  - `type Code string` with constants `CodeUnauthorized`, `CodeForbidden`, `CodeNotFound`, `CodeBadRequest`, `CodeConflict`, `CodeValidation`, `CodeInternal` (values as in Global Constraints); `func Status(Code) int`.
  - `type Error struct { Code Code; Message string; Err error }`, `func New(code Code, message string, err error) *Error`, `Error()`, `Unwrap()`, `GetStatus() int` (Huma `StatusError`), `MarshalJSON` producing `{"error":{"code","message"}}`.
  - Helpers mirroring the old `Errors`: `Unauthorized(ctx)`, `Forbidden(ctx)`, `NotFound(ctx, what string)`, `BadRequest(msg string)`, `Conflict(msg string)`.
  - `i18n.Tr(ctx context.Context, id string, args ...any) string` with `{0}`, `{1}` placeholders, English dictionary in `en.go` ported entry-for-entry from `perspective-fms/apps/web/src/lib/i18n/en.ts` as needed by each task; locale from `i18n.WithLocale(ctx, "id"|"en")`.
  - `httpx.NewAPI(mux *http.ServeMux) huma.API` that overrides `huma.NewError` so Huma's own validation errors become `CodeValidation` with message `Data yang dikirim tidak valid{0}: {1}.`; `httpx.Recover`, `httpx.RequestID`, `httpx.Locale` (reads the locale cookie name used by the old `lib/i18n/index.ts`, else `Accept-Language`) middlewares.

- [ ] **Step 1:** Tests in `error_test.go`: each code maps to the old status; `json.Marshal(apperr.NotFound(ctx,"Unit"))` equals `{"error":{"code":"NOT_FOUND","message":"Unit tidak ditemukan. Muat ulang halaman lalu coba lagi."}}`; with English locale the message is the `en.ts` translation.
- [ ] **Step 2:** Tests in `httpx_test.go` using `httptest`: a handler returning `apperr.Forbidden` gives 403 and the exact JSON; a handler that panics gives 500 `INTERNAL` with the exact message and the next request still succeeds (Review Focus); a request with an invalid path param gives 400 `VALIDATION`.
- [ ] **Step 3:** Run `go test ./internal/apperr/ ./internal/i18n/ ./internal/platform/httpx/`. Expected: FAIL.
- [ ] **Step 4:** Implement. Unknown errors become `CodeInternal` and are logged once with `slog` including the request id.
- [ ] **Step 5:** Run tests. Expected: PASS. Run `make check`. Expected: PASS.
- [ ] **Step 6:** Commit `feat(apperr): error codes, messages and HTTP error contract`.

### Task 5: Database, Redis, compose and health

**Files:**
- Create: `compose.yml`, `internal/platform/database/database.go`, `internal/platform/redisx/redisx.go`, `internal/health/routes.go`, `internal/health/handler.go`, `internal/health/handler_test.go`, `internal/platform/testenv/testenv.go`

**Interfaces:**
- Consumes: `config.Config`, `httpx.NewAPI`.
- Produces: `database.Open(ctx, url string) (*pgxpool.Pool, error)`; `redisx.Open(ctx, url string) (*redis.Client, error)`; `health.RegisterRoutes(api huma.API, h *health.Handler)`; `testenv.DB(t)` and `testenv.Redis(t)` returning clients for `TEST_DATABASE_URL` / `TEST_REDIS_URL`, skipping with a clear message when unset.

- [ ] **Step 1:** `compose.yml` services `db` (`timescale/timescaledb-ha:pg18` exact tag pinned after checking it contains PostGIS, healthcheck `pg_isready`), `redis` (`redis:8` pinned minor, healthcheck `redis-cli ping`), named volumes, ports from `.env`. Verify: `docker compose up -d --wait db redis`, then `psql` `SELECT postgis_full_version(), extversion FROM pg_extension WHERE extname='timescaledb';` returns both. Record the tag and versions in `docs/PROGRESS.md`.
- [ ] **Step 2:** Tests in `handler_test.go`: healthy gives 200 and body `{"data":{"status":"ok","db":"ok","redis":"ok","ts":"<RFC3339 with millis, UTC, Z>"}}` and header `Cache-Control: no-store`; with Redis pointing at a closed port, 503 and `"status":"degraded","redis":"down"`, returned in under 2 s (Review Focus).
- [ ] **Step 3:** Run them. Expected: FAIL.
- [ ] **Step 4:** Implement: probes run in parallel, each with a 1.5 s timeout, `ts` formatted like JavaScript `toISOString()` (`2006-01-02T15:04:05.000Z`).
- [ ] **Step 5:** Run tests with infra up. Expected: PASS.
- [ ] **Step 6:** Commit `feat(health): health endpoint matching the old backend`.

### Task 6: Migrations and `fmsctl`

**Files:**
- Create: `db/migrations/*.sql` (copied byte-for-byte from `perspective-fms/infra/db/migrations`, 41 files at time of writing), `db/embed.go`, `cmd/fmsctl/main.go`, `internal/migrate/migrate.go`, `internal/migrate/migrate_test.go`

**Interfaces:**
- Produces: `migrate.Up(ctx, databaseURL string) error` using dbmate with `db.FS` (embedded) and River's `rivermigrate` is **not** added yet (Phase 2); `fmsctl migrate up|status`.

- [ ] **Step 1:** Copy the files; add `scripts/check-migrations.sh` that compares each copied file's SHA-256 with the source path given as argument (used again when the old repo adds migrations). Run it. Expected: all match.
- [ ] **Step 2:** Test `TestUpOnEmptyDB`: on a fresh database from `testenv`, `migrate.Up` succeeds and `schema_migrations` has 41 rows; running it twice is a no-op.
- [ ] **Step 3:** Run. Expected: FAIL. Implement. Run. Expected: PASS.
- [ ] **Step 4:** Commit `feat(migrate): embed migrations and add fmsctl migrate`.

### Task 7: `cmd/api`, `make setup`, `make dev`

**Files:**
- Create: `cmd/api/main.go`, `.air.toml`, `.githooks/pre-commit`, `.githooks/commit-msg`, `scripts/setup-check.sh`
- Modify: `Makefile` (targets `setup`, `dev`, `infra`, `down`, `migrate`, `migrate-new`, `reset`)

**Interfaces:**
- Consumes: everything above.
- Produces: `cmd/api` serving `/api/health` on `HTTP_ADDR` with graceful shutdown (`SHUTDOWN_TIMEOUT`); `make setup` steps exactly as listed in the design artifact section "make setup" (seed step prints "seed belum tersedia, menyusul di Tahap 2").

- [ ] **Step 1:** `scripts/setup-check.sh` (run by CI and by hand): clones the repo into a temp dir, runs `make setup` with Docker stopped and asserts exit code 1 and the Indonesian message containing `Docker belum jalan`; then with Docker running asserts success; creates a `.env` with a marker line, reruns `make setup`, asserts the marker survives (Review Focus).
- [ ] **Step 2:** Run it. Expected: FAIL.
- [ ] **Step 3:** Implement the targets, `cmd/api/main.go` (load config, open pool and Redis, build API, `signal.NotifyContext` for SIGINT/SIGTERM, `server.Shutdown`), `.air.toml`, git hooks (pre-commit: `make fmt-check lint`; commit-msg: conventional commit regex and rejection of `Co-Authored-By: Claude` and `Generated with Claude`).
- [ ] **Step 4:** Run `scripts/setup-check.sh`. Expected: PASS. Run `make dev`, then `curl -s localhost:4000/api/health`. Expected: status ok JSON.
- [ ] **Step 5:** Commit `feat: add api program, make setup and make dev`.

### Task 8: Docker image and CI

**Files:**
- Create: `Dockerfile`, `.dockerignore`, `.github/workflows/ci.yml`, `.github/dependabot.yml`

**Interfaces:**
- Produces: image `ghcr.io/perspective-team/fms-be:<sha>` containing `/app/api` and `/app/fmsctl`, base `gcr.io/distroless/static-debian12:nonroot`, `CGO_ENABLED=0`, `-ldflags` setting `version.Commit`.

- [ ] **Step 1:** CI jobs: `check` (golangci-lint action pinned, `go test -race` with service containers for the timescaledb-ha image and redis, `govulncheck`), `setup` (runs `scripts/setup-check.sh` steps that do not need stopping Docker), `image` (build and push to GHCR on `main` only, using `GITHUB_TOKEN`, actions pinned by commit SHA), check that `git log` messages contain no Claude attribution.
- [ ] **Step 2:** Build locally: `docker build -t fms-be:dev .`, run `docker run --rm fms-be:dev /app/fmsctl --help`. Expected: usage text. Image size under 60 MB.
- [ ] **Step 3:** Push branch, open PR (assignee `marcoabelz`). Expected: all CI jobs green.
- [ ] **Step 4:** Commit `ci: add checks, setup test and image build`.

### Task 9: Parity harness

**Files:**
- Create: `cmd/parity/main.go`, `internal/parity/case.go`, `internal/parity/compare.go`, `internal/parity/compare_test.go`, `internal/parity/report.go`, `parity/cases/health.yaml`, `parity/cases/sample/*.yaml`, `parity/allow.yaml`, `parity/README.md`

**Interfaces:**
- Produces:
  - Case file format: `name`, `role` (login fixture to use or `none`), `method`, `path`, `query`, `body`, `expect_status`, optional `tables` (tables to diff after the call).
  - `parity.Compare(old, new Response, allow AllowList) []Diff` where `Response{Status int; Header http.Header; Body []byte}` and `Diff{Path string; Old, New string; Reason string}`.
  - `AllowList` from `parity/allow.yaml`: entries `{case_glob, json_path, rule}` with rules `ignore-value` (key must exist on both sides), `iso-time`, `uuid`, `prefix-until-colon` (for `VALIDATION` messages).
  - CLI: `parity record --base <oldURL> --out parity/out/old` and `parity compare --old <oldURL> --new <newURL> --report parity/out/report.md`.

- [ ] **Step 1:** Tests in `compare_test.go`: identical bodies give no diff; key order does not matter; number `1` vs `1.0` is equal; array order matters; allowed `ignore-value` path with different values gives no diff; the same allowed path missing on one side gives a diff (Review Focus); `prefix-until-colon` accepts `Data yang dikirim tidak valid (name): X` vs `... (name): Y` and rejects a different field.
- [ ] **Step 2:** Run. Expected: FAIL. Implement. Run. Expected: PASS.
- [ ] **Step 3:** Write cases for 10 sample handlers covering each verb and auth state: health, auth login (ok, wrong password, rate limited), auth me (no session), units list, unit detail (found, not found), master delay codes list, alerts list (forbidden role). Login fixtures use users from the TypeScript seed.
- [ ] **Step 4:** Run the old backend (`perspective-fms`, `make dev` on the seeded DB, port 3000), then `go run ./cmd/parity record --base http://localhost:3000`. Expected: 10 recorded responses in `parity/out/old`. Run `compare` with old against itself. Expected: 0 diffs. Record both outputs in `docs/PROGRESS.md`.
- [ ] **Step 5:** `parity/README.md` in Indonesian: how to run, how to add a case, how allow rules are approved (Abel reviews every new allow entry).
- [ ] **Step 6:** Commit `feat(parity): harness to record and compare old and new backends`.

---

## Phase gate

Phase 0 and 1 are done when: `scripts/setup-check.sh` passes, CI is green on `main`, `/api/health` passes parity, the harness records 10 old handlers, and `docs/PROGRESS.md` has the report with command outputs. Then the Phase 2 plan is written.
