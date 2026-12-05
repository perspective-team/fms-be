# fms-be Phase 4: Auth, SSE Hub, Tablet Endpoints, openapi.json Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `cmd/api` serves the 24 Phase 4 handlers (3 control room auth, 20 tablet, 1 control room SSE) exactly like the old Next.js backend, plus a Bearer token path and a committed `openapi.json` for the Android tablet app, and proves it: every handler passes the parity harness against the old backend running on an identical seeded database with a pinned clock, including table and Redis side effects.

**Architecture:** Four tracks. Track A (harness): an isolated parity stack (old web image built from `git archive dev`, two scratch databases, two Redis servers, pinned `sim:clock`, no worker, no simulator) and harness v2 (tablet logins, multi-step cases, setup SQL, table diffs, Redis side-effect capture, SSE cases, per-handler gate). Track B (foundation): pure ports with vectors (access, nav, live filter, assignment, P2H, fit check), the response and request context layer (site clock, schedule, display tz, extra error codes, `PublishOps`), sessions (`auth_session`, cookie and Bearer, Huma auth middleware, role access cache) and the SSE hub. Track C (domains): the slices of other domains the tablet calls (opsession, dispatch, breakdown, chat, master, material, operator photo, roads, geofences, unit publish helpers), then `internal/tablet` and `internal/auth` handlers. Track D: `openapi.json` with an Android guide, then the gate run.

**Tech Stack:** Go 1.27, Huma v2 on `net/http`, pgx v5 + sqlc, go-redis v9 on Redis 8, `golang.org/x/crypto/bcrypt` (already in `go.mod` through x/crypto; bcryptjs `$2a$`/`$2b$` hashes verify unchanged), existing `internal/{jsjson,jsmath,format,shift,geo,mining,opsession,alert,breakdown,dispatch,realtime,replay,parity,i18n,apperr,platform/*}`. No new Go dependencies. Old web image: `apps/web/Dockerfile` of the old repo, Node 24.

**Spec:** `docs/DESIGN.md` sections 7, 8, 8a, 9, 10, 12a (binding). Old code: `git -C <old> show dev:<path>`; "A:" = `apps/web/src/`, "M:" = `apps/web/src/server/modules/`, "D:" = `packages/domain/src/`, "S:" = `packages/shared/src/`, "DB:" = `packages/db/src/repo/`. Dependency inventory (which old function lives where, what it writes and publishes, what Go already has): `.superpowers/sdd/phase-4-inventory.md` (Task 0 saves it; cited as INV).

## Handlers in scope (gate list)

| Group | Handlers |
| --- | --- |
| Control auth (3) | `POST /api/auth/login`, `POST /api/auth/logout`, `GET /api/auth/me` |
| Control SSE (1) | `GET /api/stream` |
| Tablet (20) | `GET units`, `GET roster`, `GET operators/{id}/photo`, `POST login`, `POST logout`, `GET state`, `GET photo`, `POST p2h`, `POST fit-check`, `GET shift-summary`, `POST shift-end`, `POST status`, `POST start-work`, `POST breakdown`, `POST messages`, `POST messages/read`, `POST orders/{id}/ack`, `GET geofences`, `GET roads`, `GET stream` (all under `/api/tablet/`) |

## Global Constraints

- Old repo is read-only, ref `dev`. Scripts read it with `git show` and `git archive`; they never check out, install or write inside it.
- No behaviour change. Old bugs are copied and reported by the task; Task 14 writes them to `docs/QUESTIONS.md`.
- Paths, request and response JSON, status codes, error codes and messages (ID and EN), cookie names and attributes, SSE framing, Redis channels, stream entries and keys equal the old backend. The only intended contract additions: Bearer auth, `token` in the tablet login body (only with header `X-FMS-Client: android`), `Accept-Language` on Bearer requests (decisions D-P4-1 to D-P4-6 below).
- Error codes live only in `internal/apperr/codes.go` with their HTTP status (Task 3 adds the old custom codes). Messages through `i18n.Tr`; every new Indonesian string gets its English entry copied from the old `A:lib/i18n/en.ts` into `internal/i18n/en.go`.
- Response DTOs are handler types, never domain types. Instants are `jsjson.Time` (ISO, 3 ms digits, `Z`), fractional numbers `jsjson.Num` or `*float64` where the old value can be `null`. Field order follows the TS object literal (cite the TS line on the struct). Huma registers `jsjson.Time` as a `date-time` string and `jsjson.Num` as a number (Task 3).
- Auth and role checks are Huma operation middleware and run before input parsing, except where the old controller parsed first (`POST /api/tablet/login`, `GET roster`, `GET operators/{id}/photo` parse query first: copy the old order per handler and cite it).
- Redis names only from `internal/realtime/channels.go`. Payloads published to Redis go through `jsjson.Marshal`. `evt:ops` entries go through `realtime.PublishOps`, which validates with the existing `realtime.ParseOps` before XADD (old `publishOps` ran `opsEventSchema.parse`).
- "Now" for business logic is `siteclock.Now` (Redis `sim:clock.simTime`, wall clock fallback), exactly like old `siteNow`. Shift logic through the request's `shift.Calendar` (Task 3), never a global.
- Domains call each other through exported service functions, never another domain's repository (rule 1). Only `repository.go` imports `dbgen`. SQL is copied from the old repo text, only placeholders change. Every query has a context timeout.
- Logs never contain PINs, passwords, session tokens or token hashes.
- Shell rules for every agent: one simple command per call, no `$(...)`, backticks, loops or subshells in tool calls; read with Read/Grep; edit with Edit/Write; no `rm -rf` (use `mktemp -d` in the scratchpad). Scripts committed to the repo may use normal shell.
- Never touch the old demo stack (Postgres 5433, Redis 6380, web 3200) or the fms-be dev Redis 6390 from tests or the harness. Parity stack ports: old web 3291, new api 3292, Redis 6393 (old) and 6394 (new); databases `fms_parity_old` and `fms_parity_new` on the compose Postgres.
- **Test isolation for parallel agents.** Each parallel task gets a slot `N` (given in the brief) and runs `scripts/test-env.sh N` once, which creates database `fms_test_sN` and starts Redis container `fms-be-test-redis-N` on `127.0.0.1:64N0`; the agent then sets `TEST_DATABASE_URL=postgres://fms:fms_dev_pw@127.0.0.1:5442/fms_test_sN?sslmode=disable` and `TEST_REDIS_URL=redis://127.0.0.1:64N0/15` on its `go test` commands. Pub/sub is server-wide, so a Redis server per slot, not a DB number. Only one agent at a time runs the parity stack (`make parity*`); the controller schedules it. DB tests run with `-p 1`.
- Parallel-safety: only Task 1 edits `compose.yml` and `Makefile` targets `parity*` and `test-env`; only Task 3 edits `internal/apperr`, `internal/platform/httpx`, `cmd/api/main.go` (later tasks add one `Register` line each in `cmd/api/routes.go`, created by Task 3); only Task 4 adds migrations; only Task 12 edits `.github/workflows/ci.yml`; only Task 14 edits `docs/*.md`, `CLAUDE.md`, `README.md`. Each task adds only its own `db/queries/<package>.sql`. A new vector file is added to `testedModules` in `internal/testvec/testvec_test.go` by the task that adds it.
- Every task reports in its final message: files, test commands with output, old bugs copied, and anything for docs.

## Decisions (Task 14 copies them into `docs/QUESTIONS.md` under "Keputusan yang gua ambil tanpa nanya")

- D-P4-1 Sessions: one new table `auth_session` (`token_hash bytea primary key`, `kind text check in ('control','tablet')`, `user_id text`, `unit_id text`, `operator_id text`, `operator_session_id bigint`, `created_at timestamptz`, `expires_at timestamptz`, `revoked_at timestamptz`). Token = 32 random bytes, base64url without padding, stored as SHA-256. TTL 13 h. Tablet validity additionally needs the `operator_session` row open, like old `requireTablet`. Control validity reads role and `is_active` from `app_user` every request, like old `currentUser`.
- D-P4-2 Cookies: names `fms_session` and `fms_tablet`, attributes copied from iron-session as the old backend sets them (HttpOnly, SameSite=Lax, Path=/, Secure from `COOKIE_SECURE`, Max-Age and Expires computed the iron-session way: read `node_modules/iron-session` in the old repo and cite the line). Values differ by design; the harness compares names and attributes only (already the case).
- D-P4-3 Android token: `POST /api/tablet/login` adds `"token": "<token>"` to `data` only when the request has header `X-FMS-Client: android`. Without it the body is byte-identical to the old one (no allow entry needed). Reason: a token in a body is readable by browser JS, which would undo HttpOnly for the web.
- D-P4-4 Bearer: `Authorization: Bearer <token>` is accepted on every endpoint that accepts the cookie of the same kind; when both are present the Bearer wins. Logout and shift end revoke the token the request used.
- D-P4-5 Language on Bearer requests: `fms_lang` cookie first (old behaviour); if absent and the request carries `Authorization: Bearer`, the primary tag of `Accept-Language` (`en` gives English, anything else Indonesian). Cookie requests are unchanged.
- D-P4-6 Parity stack: both backends run on databases seeded from the same fixture with the same `--now`, `sim:clock` pinned (`paused=1`), the same `live:*` keys loaded from a fixture, no worker and no simulator. Events the tablet publishes to `evt:ops` stay unprocessed on both sides, which is equal by construction; the worker side is already covered by the Phase 3 replay gate.

## Review Focus

- A tablet on bad LTE repeats a request (double tap, lost response): `p2h`, `fit-check`, `start-work`, `shift-end`, `messages` with the same `clientId`, `orders/{id}/ack` give the old answers on the second call (replay result, 409, or 401) and publish nothing twice. Tests in Tasks 8, 9 and parity cases in Task 13.
- Two tablets log in at the same time for the same unit or operator: the advisory lock in `lockLogin` serialises them, exactly one open session remains, the other unit is held. Test in Task 8 (two goroutines, real Postgres).
- Redis down or slow: control login skips the rate limit with a warning, tablet login skips the PIN counter, `siteclock.Now` falls back to the wall clock, the access and schedule caches serve the old copy and reload after 30 s, version reads give up after 300 ms; SSE setup failure still releases the subscription. Tests in Tasks 3, 4, 6, 8 (stopped slot Redis or a closed client).
- A slow or dead SSE client: its queue passes 1 MiB and it is dropped while other clients keep receiving; a client that leaves during setup releases its listener; `srv.Shutdown` returns promptly with open streams. Tests in Task 5.
- Token abuse: an expired, revoked, unknown or malformed Bearer token, a tablet token whose `operator_session` was closed by another login, and a control token on a tablet endpoint all give the old 401 (`UNAUTHORIZED` or `TABLET_LOGIN_REQUIRED`); the token never appears in logs. Tests in Task 4.

---

## Parallel groups

| Wave | Tasks (run together) | Needs |
| --- | --- | --- |
| 0 | 0 (controller) | Phase 3 branch |
| 1 | 1, 2, 2P, 3, 5 (slots 1, 2, none, 3, 5) | 0 |
| 2 | 4, 7a, 7b (slots 4, 6, 7), 13a (parity stack) | 2P, 3 (4); 3 (7a, 7b); 1, 2 (13a) |
| 3 | 6, 7c (slots 1, 2) | 4, 5 (6); 4 (7c) |
| 4 | 8 (slot 3) | 4, 7a, 7b, 7c |
| 5 | 9, 10 (slots 4, 5) | 8; 5 (10) |
| 6 | 11, 12 | 6, 9, 10 |
| 7 | 13b (gate), 14 | all |

Each implementer works in its own worktree from `feat/phase-4`. A separate reviewer reads each task's diff against the old code before it merges into `feat/phase-4`.

---

### Task 0: Controller setup (no agent)

- [ ] Save the inventory from the planning session to `.superpowers/sdd/phase-4-inventory.md` (git-ignored folder, like Phase 3 research).
- [ ] Add the plan link and status to `docs/PLAN.md` row 4; commit `docs: phase 4 plan`.

### Task 1: Parity stack and test slots

**Files:**
- Create: `scripts/test-env.sh`, `tools/parity/build-old.sh`, `tools/parity/stack.sh`, `tools/parity/live-fixture.sh`, `parity/live-fixture.json`, `tools/parity/README.md`
- Modify: `compose.yml` (profile `parity`: `redis-parity-old` 6393, `redis-parity-new` 6394, `old-web` 3291), `Makefile` (`test-env`, `parity-build-old`, `parity-up`, `parity-reset`, `parity-down`, `parity`)

**Interfaces:**
- Produces: `scripts/test-env.sh <N>` (idempotent; creates `fms_test_sN`, starts `fms-be-test-redis-N` on `64N0`, prints the two env lines); `make parity-up` (old web on `127.0.0.1:3291`, new api `go run ./cmd/api` on `127.0.0.1:3292` in the background with a pid file under `tmp/parity/`); `make parity-reset` (both databases re-migrated with `fmsctl migrate up` and seeded with `fmsctl seed --profile bka --now $(PARITY_NOW) --yes`, both Redis flushed, then `HSET sim:clock simTime $(PARITY_NOW) speed 1 paused 1` and the live fixture loaded); `make parity` = `parity-reset` then `go run ./cmd/parity compare --old http://127.0.0.1:3291 --new http://127.0.0.1:3292 --old-db ... --new-db ... --old-redis ... --new-redis ...`. `PARITY_NOW` default `2026-12-03T02:00:00Z` (day shift of the bka fixture anchor), kept in the Makefile only.

- [ ] **Step 1:** `tools/parity/build-old.sh <old repo> [ref=dev]`: `git -C <old> archive <ref> | docker build -f apps/web/Dockerfile -t fms-parity-old-web:<short sha> -` and tag `fms-parity-old-web:current`; skip the build when the tag for that sha exists. Refuse when the old repo is not a git repo.
- [ ] **Step 2:** `compose.yml` service `old-web` (profile `parity`, image `fms-parity-old-web:current`, env `DATABASE_URL=postgres://fms:fms_dev_pw@db:5432/fms_parity_old`, `REDIS_URL=redis://redis-parity-old:6379`, `SESSION_SECRET` from `PARITY_SESSION_SECRET` with a 64-hex default generated by `stack.sh` into `tmp/parity/.env`, `COOKIE_SECURE=false`, `TRUST_PROXY=false`, `DEMO_PANEL_ENABLED=true`, port `127.0.0.1:3291:3200`). `make parity-up` names the services explicitly (never a bare `--profile parity up`, same reason as replay).
- [ ] **Step 3:** `tools/parity/live-fixture.sh` writes `parity/live-fixture.json` (`{key: value}` for `live:snapshot`, `live:kpi:shift`, `live:unit:*`) from the Redis snapshot of the replay golden (`testdata/replay/golden/bka-2026-11-05-DS`), shifting instants inside values by whole days so they fall on `PARITY_NOW`'s date with `replay.ShiftJSON`. The fixture is generated, never edited by hand.
- [ ] **Step 4:** `stack.sh` guards: refuses ports 5433, 6380, 6390, non-local hosts, and database names other than `fms_parity_old`/`fms_parity_new`.
- [ ] **Step 5: Verify.** `make parity-build-old parity-up parity-reset`, then `go run ./cmd/parity compare --old http://127.0.0.1:3291 --new http://127.0.0.1:3291` (old against itself) gives 0 diffs over the existing sample cases, and `curl -s http://127.0.0.1:3291/api/health` and `:3292/api/health` answer 200. Paste the outputs.
- [ ] **Step 6: Commit** `feat(parity): isolated parity stack and per-slot test env`.

### Task 2: Harness v2

**Files:**
- Modify: `internal/parity/case.go`, `compare.go`, `report.go`, `cmd/parity/main.go`, `parity/README.md`, `parity/roles.yaml`
- Create: `internal/parity/steps.go`, `internal/parity/sidefx.go` (tables and Redis capture), `internal/parity/sse.go`, `internal/parity/handlers.go`, `parity/handlers.yaml`, `parity/tables.yaml`, `tools/parity/handlers.sh`, tests next to each

**Interfaces:**
- Produces (case YAML, documented in `parity/README.md`):
  - roles: `kind: control` (default, existing fields) or `kind: tablet` with `unit`, `operator`, `pin`; a tablet role logs in through `POST /api/tablet/login` at the start of every case that uses it (fresh cookie jar per case), so each case starts from a fresh tablet session.
  - `setup_sql: [ "<sql>" ]` run on both databases before the case; `steps: [ {method, path, query, body, expect_status, headers} ]` sharing one session; the single-request form stays valid.
  - `tables: [name]`: after the case, rows of each table (all columns except those listed for it in `parity/tables.yaml` with a reason, ordered by primary key) are compared old against new.
  - Redis side effects are always captured per case: new `evt:ops` entries (XRANGE after the id seen before the case, compared as parsed JSON of field `d`, `StreamDataField`), messages on `ui:events`, `ui:unit:*` and `cmd:sim` (one PSUBSCRIBE per side opened before the first case, compared per channel in order as parsed JSON), and the values of keys named in `redis_keys: [pattern]`. Allow entries gain an optional `source: body|redis|table` (default `body`) and `channel`.
  - `sse: {path, read_events: N, timeout_ms, publish: [{channel, message}]}`: opens the stream on both sides, publishes the listed raw messages into both Redis after the first `read_events_before_publish` events, and compares the framed lines (`retry:` line, `data:` payloads as JSON, comment lines other than `: ping`).
  - `redis_setup: [[cmd, arg, ...]]` run on both Redis before the case (for example `HSET sim:clock simTime <iso>` for the early login window); the next `parity-reset` restores the pinned clock.
  - `parity/handlers.yaml` (generated by `tools/parity/handlers.sh <old repo>` from `git ls-tree dev apps/web/src/app/api` route files and their exported methods: 150 entries `METHOD /api/path/{param}`); every case maps to exactly one handler by method and path pattern, else load fails.
  - `parity compare --gate '<glob>[,<glob>]'`: exit 1 unless every handler matching a glob has at least one passing case with a 2xx status, every handler that requires a session has a passing 401 case, every handler with a body or required query has a passing 400 case, and no case of those handlers differs. `report.md` gains a per-handler table (handler, cases, statuses covered, pass or fail or not covered).
- Consumes: Task 1 stack for the live check only.

- [ ] **Step 1: Failing tests** in `internal/parity`: `TestLoadTabletRole`, `TestStepsShareSession`, `TestSetupSQLRunsOnBothDBs` (pgx against the slot DB), `TestTableDiffIgnoresListedColumns`, `TestRedisCaptureOpsAndPubSub` (two slot Redis DBs is not enough for pub/sub: start the second slot server with `scripts/test-env.sh` slot 9 in the test brief, or skip with a message when `TEST_REDIS_URL_B` is unset), `TestSSEFrameCompare` (two `httptest` servers that differ only in a `: ping` line give 0 diffs; differ in a `data:` payload give 1), `TestHandlerMatch` (`/api/tablet/orders/12/ack` maps to `POST /api/tablet/orders/{id}/ack`), `TestGateCoverage` (a handler with only a 200 case fails the gate with "no 401 case").
- [ ] **Step 2:** Implement; reuse `replay.Capture` and the `replay` table dump helpers where they fit instead of copying them (move a helper to an exported function only if needed).
- [ ] **Step 3:** Remove the "tables is not supported yet" refusal; update `parity/README.md` (case format, roles, side effects, gate) and add one tablet role per case group to `roles.yaml` (operators and PINs from the old `data/master/operators.json` `pin_demo`, units from `data/master/units.json` that have a tablet).
- [ ] **Step 4: Verify.** `go test -p 1 ./internal/parity/ ./cmd/parity/` with slot env; then on the stack, old against itself over the sample cases plus one new tablet login case gives 0 diffs including side effects. Commit `feat(parity): tablet roles, steps, side effects, SSE cases, handler gate`.

### Task 3: Request context and response layer

**Files:**
- Create: `internal/siteclock/siteclock.go`, `internal/sitestate/sitestate.go` (shift calendar, site profile, display tz caches), `cmd/api/routes.go`, tests
- Modify: `internal/apperr/codes.go`, `internal/apperr/error.go`, `internal/platform/httpx/huma.go`, `internal/platform/httpx/middleware.go`, `internal/realtime/publish.go`, `cmd/api/main.go`

**Interfaces:**
- Produces:
  - `apperr`: codes with their status, copied from the old backend: `CodeInvalidCredentials` 401 `INVALID_CREDENTIALS`, `CodeTooManyAttempts` 429 `TOO_MANY_ATTEMPTS`, `CodeTabletLoginRequired` 401, `CodeInvalidPin` 401, `CodePinCooldown` 429, `CodeHMBelowStart` 400, `CodeHMLargeGap` 400, `CodeP2HRequired` 409, `CodeFitCheckDone` 409, `CodeUnitBreakdown` 409, `CodeAlreadyOperating` 409, `CodeNoAssignment` 409, `CodeNoteRequired` 400 (wire values are the old strings: `TABLET_LOGIN_REQUIRED`, `INVALID_PIN`, `PIN_COOLDOWN`, `HM_BELOW_START`, `HM_LARGE_GAP`, `P2H_REQUIRED`, `FIT_CHECK_DONE`, `UNIT_BREAKDOWN`, `ALREADY_OPERATING`, `NO_ASSIGNMENT`, `NOTE_REQUIRED`). `Status(c)` covers them. Grep the old `M:` and `A:server` for every `new AppError(` and list any other code found in Phase 4 files.
  - `siteclock.Now(ctx context.Context, rdb redis.Cmdable) time.Time`: `HGET sim:clock simTime` with a 300 ms timeout; missing, unparsable or error gives `time.Now()`. Truncated to ms.
  - `sitestate.Provider` with `NewProvider(pool *pgxpool.Pool, rdb redis.Cmdable) *Provider` and `(p *Provider) Current(ctx) (State, error)`; `State{Calendar shift.Calendar; Profile string; DisplayTZ string}`. Same cache rules as old `A:server/shift-schedule.ts` (version key `shift:schedule:version`, 300 ms version read, 30 s fallback, single flight, old copy on DB error when one exists) and `display-tz.ts` (10 s TTL). Reuse `worker.LoadScheduleIntoProcess` loading logic by moving the DB-to-`shift.Schedule` part into `internal/shift` or a shared repository function, without changing worker behaviour (replay golden must stay 0 diff: run the CI golden diff).
  - `sitestate.Middleware(p *sitestate.Provider) func(huma.Context, func(huma.Context))` (moved from httpx by the Task 3 review; platform must not import sitestate): Huma middleware that stores `State` in the request context (old `handle()` synced schedule and tz before every handler); `sitestate.From(ctx) State`.
  - Locale: D-P4-5 in `httpx.Locale`.
  - Huma registry aliases: `jsjson.Time` as `time.Time`, `jsjson.Num` as `float64`.
  - `realtime.PublishOps(ctx, rdb redis.Cmdable, ev any) error`: marshal with `jsjson.Marshal`, round-trip through `realtime.ParseOps` (error = validation failure, nothing sent), then `XADD evt:ops MAXLEN ~ <old STREAM_MAXLEN.ops> * d <json>`. Constant for MAXLEN goes to `channels.go`.
  - `cmd/api/routes.go`: `func registerRoutes(api huma.API, mux *http.ServeMux, deps deps)`; `deps` holds pool, rdb, config, site state provider, the SSE hub (Task 5 fills it). Later tasks add one line each.
- [ ] **Step 1: Failing tests:** `TestSiteNowReadsSimClock`, `TestSiteNowFallsBackWhenRedisDown` (closed client), `TestSiteStateReloadsOnVersionBump`, `TestSiteStateFallbackAfter30s` (inject clock), `TestPublishOpsRejectsInvalid`, `TestPublishOpsXAdd`, `TestLocaleBearerAcceptLanguage`, `TestCustomCodeStatus`.
- [ ] **Step 2:** Implement; run `go test -count=1 ./internal/replay/... ./cmd/replay/` and the golden diff (`go run ./cmd/replay run --side new` for the CI window, then `diff` against `testdata/replay/golden/...`) after moving the schedule loader. Commit `feat(api): site clock, site state, custom error codes, ops publish`.

### Task 4: Sessions and auth middleware

**Files:**
- Create: `db/migrations/<ts>_fmsbe_auth_session.sql`, `db/queries/auth.sql`, `internal/auth/session.go`, `internal/auth/middleware.go`, `internal/auth/access.go`, `internal/auth/repository.go`, tests
- Modify: `internal/dbgen/*` (generated)

**Interfaces:**
- Consumes: Task 2 pure `access` (`access.Map`, `access.CanAccess`), Task 3 `apperr` codes, `siteclock`.
- Produces:
  - `auth.Store` with `NewStore(pool, rdb, cfg config.Config)`; `IssueControl(ctx, userID string) (token string, err error)`, `IssueTablet(ctx, unitID, operatorID string, operatorSessionID int64) (string, error)`, `Revoke(ctx, token string) error`, `SetCookie(w http.Header, kind Kind, token string)`, `ClearCookie(w http.Header, kind Kind)`.
  - `auth.ControlUser{UserID, Role, Name string}`, `auth.TabletSession{UnitID, OperatorID string; SessionID int64; Token string}`.
  - Huma middleware: `RequireUser(store)` (401 `UNAUTHORIZED` old message), `RequireAccess(store, keys ...string)` (401, then 403), `RequireTablet(store)` (401 `TABLET_LOGIN_REQUIRED` with the old message; on success writes `tablet:seen:<sid>` = `{"wall":<wall ms>,"sim":<siteclock ms>}` EX 86400 like old `touchTablet`). Context getters `auth.UserFrom(ctx)`, `auth.TabletFrom(ctx)`. Exported plain functions `auth.CurrentUser(ctx, r *http.Request)` and `auth.CurrentTablet(ctx, r)` for the raw SSE handlers.
  - `auth.AccessCache` with `Get(ctx) (access.Map, error)` and `Invalidate()`: old `A:server/auth/access.ts` rules (version `access:version`, 300 ms read, 30 s fallback, single flight, old copy on DB error) over `loadAccessMap` SQL (`DB:access.ts`).
- [ ] **Step 1: Failing tests** (port `A:server/auth/access.test.ts` and `session.test.ts` cases one to one, plus): `TestBearerWinsOverCookie`, `TestExpiredTokenUnauthorized`, `TestRevokedTokenUnauthorized`, `TestTabletTokenClosedOperatorSession`, `TestControlTokenOnTabletEndpoint`, `TestInactiveUserUnauthorized`, `TestRoleReadFromDB`, `TestCookieAttributesMatchIronSession` (expected attribute string taken from the old iron-session code, cited), `TestTokenNotLogged` (capture slog output during a failing and a passing request; the token and its hash do not appear).
- [ ] **Step 2:** Implement; `make gen`; commit `feat(auth): token sessions for cookie and bearer, auth middleware, role access cache`.

### Task 5: SSE hub

**Files:**
- Create: `internal/sse/hub.go`, `internal/sse/writer.go`, `internal/sse/tabletunits.go`, tests
- Not modified: `cmd/api` (Task 3 owns it in this wave; Task 6 wires the hub into `deps` and the shutdown hook).

**Interfaces:**
- Produces:
  - `sse.NewHub(rdb *redis.Client, log *slog.Logger) *Hub`; `(h *Hub) Subscribe(fn func(ev Event)) (unsubscribe func())`; `Event{Type string; Raw []byte; UnitID string}` (`UnitID` empty for `ui:events`); one lazy `SUBSCRIBE ui:events` plus `PSUBSCRIBE ui:unit:*` per process; unparsable JSON dropped; a panicking listener is logged and skipped (old `hub.ts`). `(h *Hub) Close()` for shutdown.
  - `sse.Serve(w http.ResponseWriter, r *http.Request, start func(s *Stream) (cleanup func()))`: headers `Content-Type: text/event-stream; charset=utf-8`, `Cache-Control: no-cache, no-transform`, `Connection: keep-alive`, `X-Accel-Buffering: no`; writes `retry: 3000\n\n` first, `Stream.Send(data []byte)` writes `data: <data>\n\n`, `Stream.Comment(c string)`, `Stream.Close()`; `: ping\n\n` every 15 s after setup; per-client bounded queue drained by a writer goroutine, client dropped once queued bytes exceed 1 MiB (old `MAX_BACKLOG`, high water 64 KiB); cleanup runs exactly once, also when the client leaves during setup.
  - `sse.NewTabletUnits(ownID string, initialOwn *UnitLite) func(units []UnitLite) []UnitLite` (port of `tablet-units.ts`, `NearM = 500`, `FarEvery = 5`, `jsmath.Hypot`, products wrapped for FMA). `UnitLite` decoded with the fields the filter needs plus the raw JSON kept for re-encoding unchanged.
- [ ] **Step 1: Failing tests:** port `sse.test.ts` (slow client dropped and unsubscribed; leave during setup releases; reading client kept) and `tablet-units.test.ts` (5 cases) one to one; plus `TestPingEvery15s` (injected ticker), `TestHubFanOutUnitChannel`, `TestShutdownClosesStreams` (server with an open stream, `Shutdown` returns within 1 s after `hub.Close`/`RegisterOnShutdown`).
- [ ] **Step 2:** Implement; commit `feat(sse): redis hub and bounded SSE writer`.

### Task 2P: Pure ports with vectors

(Wave 1; pure code, no slot needed.)

**Files:**
- Create: `internal/access/access.go`, `internal/access/nav.go`, `internal/access/filter.go`, `internal/mining/assignment_kind.go`, `internal/mining/p2h.go`, `internal/mining/fit.go`, tests, `tools/vectors/cases/{access,live-filter,assignment,p2h,fit-check}.ts`, `testdata/vectors/{access,live-filter,assignment,p2h,fit-check}.json`
- Modify: `.golangci.yml` (`domain-pure` adds `internal/access`), `internal/testvec/testvec_test.go`

**Interfaces:**
- Produces: `access.Map` (role to `Entry{FullAccess bool; HomeKey string; Keys []string}`, catalog order kept), `CanAccess(m Map, role, key string) bool`, `KeysOf(m Map, role string) []string` (old `accessKeysOf`), `SeesAllAlerts(role string) bool`, `HomeFor(m Map, role string) (href string, ok bool)` with the 22-entry key to href table copied from `A:lib/nav.ts:26-49` and the menu order from `ACCESS_CATALOG`, `FilterForRole(evType string, targetRoles []string, role string, m Map) bool` (old `A:lib/live/filter.ts`); `mining.AssignmentKind`, `SupportTaskLabel`, `StatusOnAck`, `AssignmentAcknowledged` (`D:assignment.ts`); `mining.P2HFindings`, `P2HAnswerGaps` (`D:p2h.ts`); `mining.FitRisks`, `FitAlertTitle` (`A:lib/fit-check.ts`, labels through the locale passed in, as the old code resolves them).
- [ ] **Step 1:** Case files cover the old unit tests of each function (`D:access.test.ts`, `A:lib/nav.test.ts` homeFor part, `A:lib/live/filter.test.ts`, `D:assignment.test.ts`, `D:p2h.test.ts`, `A:lib/fit-check.test.ts`) plus generated combinations (every role x key x event type for the filter). Generate with `tools/vectors/run.sh <old> <module>`.
- [ ] **Step 2:** Go tests through `testvec.Run`; implement; commit `feat(domain): access, nav, live filter, assignment, p2h and fit check ports`.

### Task 6: Control auth endpoints and `/api/stream`

**Files:**
- Create: `internal/auth/routes.go`, `internal/auth/handler.go`, `internal/auth/service.go` (login rate limit, audit), `internal/live/snapshot.go`, `internal/live/stream.go`, tests
- Modify: `cmd/api/routes.go`, `cmd/api/main.go` (hub start, `srv.RegisterOnShutdown(hub.Close)`; close the Phase 4 TODO item)

**Interfaces:**
- Consumes: Tasks 2P, 3, 4, 5.
- Produces: the 4 handlers. Login: old `M:auth/*` (lower-case username, rate limit keys `rl:login:<user>:<ip>` max 8 and `rl:login:<user>` max 20 in 300 s, client IP `direct` unless `TRUST_PROXY` then the right-most `X-Forwarded-For` entry, dummy bcrypt cost 10 for unknown users, audit rows `login`, `login_failed` with reason, `logout`; audit failure on the failure paths only logs; `redirectTo` from `access.HomeFor` or `/login`). `/api/stream`: auth before the stream (error JSON on 401), snapshot `{type:'snapshot',data:{units,kpi}}` then the clock event, then hub events with `UnitID == ""` passed through `access.FilterForRole`, access map reloaded on `site_changed` kind `access`.
- [ ] **Step 1: Failing tests:** `TestLoginOK` (cookie set, audit row), `TestLoginWrongPassword`, `TestLoginInactive`, `TestLoginRateLimitPerIP` (9th call 429), `TestLoginRateLimitPerUser`, `TestLoginRedisDownStillWorks`, `TestLogoutRevokes`, `TestMeAccessKeys`, `TestStreamSnapshotThenEvents`, `TestStreamFiltersByRole`, `TestStreamReloadsAccess`, `TestStreamUnauthorizedJSON`.
- [ ] **Step 2:** Implement; commit `feat(auth): control login, logout, me and control room stream`.

### Task 7a: Sessions, dispatch and unit publish helpers

**Files:**
- Create: `internal/unitops/unitops.go` (old `tablet-hold.ts` and `tablet-assignment.ts`: `PublishTabletStatus`, `HoldUnit`, `NotifyOperatorChanged`, `NotifyAssignmentChanged`, `RecordAssignmentAck`), `internal/dispatch/api_service.go`, `internal/dispatch/api_repository.go`, `db/queries/dispatch_api.sql`, `db/queries/opsession_api.sql`, tests
- Modify: `internal/opsession/opsession.go` (export `OpenSessions(ctx, db, Filter{UnitID, OperatorID, Source string})`, `FillMissingHmEnd`, `UnitKind`, `ParseTabletSeen`)

**Interfaces:**
- Produces: `dispatch.AssignmentFor(ctx, db, unitID) (TabletAssignment, error)` (`DB:assignments.ts:66`, EMPTY shape at :24), `dispatch.AcknowledgeAssignment(ctx, db, AckInput) (*time.Time, error)`, `dispatch.OpenOrdersForUnit(ctx, unitID) ([]OrderDTO, error)`, `dispatch.FleetLoaders(ctx) (*jsjson.Object[*string], error)` (id to `loaderUnitId`, insertion order of old `fleets()`), `dispatch.AckFromTablet(ctx, orderID int64, t TabletRef) (AckResult, error)` (`M:dispatch/dispatch.service.ts:345-381`, order of publishes kept: `order_acked` ops, `cmd:sim order`, status, assignment ack). `unitops` functions take `(ctx, rdb, db, ...)` and publish in the old order; `HoldUnit` checks the open breakdown through `breakdown.OpenForUnit` (Task 7b). 7a and 7b run in parallel, so 7a defines the interface `OpenBreakdown func(ctx, unitID string) (*int64, error)` as a parameter.
- [ ] **Step 1: Failing tests:** port `M:tablet/tablet-session.test.ts` `holdUnit` cases, `M:dispatch/dispatch-ack.test.ts` tablet-ack cases (assign_fleet, every `statusOnAck` kind, resume acks the assignment, go_to/follow_route without ack, open breakdown keeps status), and `DB:assignments.test.ts` (`assignmentFor` fleet, loader, support, none; `acknowledgeAssignment` idempotent per session).
- [ ] **Step 2:** Implement; commit `feat(dispatch): tablet ack, assignments and unit publish helpers`.

### Task 7b: Breakdown, chat, master, material slices

**Files:**
- Create: `internal/breakdown/api_service.go`, `internal/breakdown/api_repository.go`, `internal/chat/{chat.go,service.go,repository.go,schema.go}`, `internal/master/{service.go,repository.go,categories.go}`, `internal/material/{service.go,repository.go}`, matching `db/queries/*.sql`, tests
- Modify: `tools/sitedata/sync.sh` (also copy `data/master/breakdown-categories.json` into `internal/master/data/`)

**Interfaces:**
- Produces: `breakdown.Create(ctx, in CreateInput, actor, source, operatorID string) (BreakdownDTO, error)`, `breakdown.EnsureForUnit(ctx, in EnsureInput, actor, source, operatorID string) (int64, error)`, `breakdown.Get(ctx, id int64) (BreakdownDTO, error)` (the full `getBreakdown` SELECT), `breakdown.OpenForUnit(ctx, unitID string) (*int64, error)`; `chat.SendFromOperator(ctx, unitID, operatorID string, in SendInput) (MessageDTO, error)`, `chat.Read(ctx, convID, reader string) (ReadResult, error)`, `chat.ListMessages(ctx, convID string, limit int) ([]MessageDTO, error)`, `chat.SendInput` Huma body type with the old `sendMessageSchema` rules; `master.QuickMessagesByKind(ctx) (*jsjson.Object[[]QuickMessage], error)` (keys in the order the old reduce inserts them), `master.BreakdownCategories() []Category` (embedded JSON); `material.List(ctx) ([]MaterialDTO, error)`. Leave a comment at `breakdown.update`'s future call site: the resolve path will call `tablet.EndSessionsAfterRepair` through an injected function (old circular import), Phase 5.
- [ ] **Step 1: Failing tests:** `TestCreateBreakdownPublishes` (ops `breakdown_reported` and `cmd:sim breakdown`, then the DTO), `TestCreateBreakdownConflictWhenOpen`, `TestEnsureForUnitAppends`, `TestSendFromOperatorIdempotentClientID` (port of `chat.repository.test.ts`), `TestReadPublishesOnlyWhenChanged`, `TestQuickMessagesGrouped`, `TestMaterialsOrder`.
- [ ] **Step 2:** Implement; commit `feat(api): breakdown, chat, master and material slices for the tablet`.

### Task 7c: Read endpoints: roads, geofences, operator photo

**Files:**
- Create: `internal/road/{routes.go,handler.go,service.go,repository.go}`, `internal/geofence/{routes.go,handler.go,repository.go}`, `internal/operator/{photo.go,repository.go}`, matching `db/queries/*.sql`, tests
- Modify: `cmd/api/routes.go`

**Interfaces:**
- Produces: `GET /api/tablet/roads` (raw `{data:{segments,signs}}`, `Cache-Control: no-store`, `round7` coordinates, the STA computation kept even though dropped, as the old code), `GET /api/tablet/geofences` (all rows incl. inactive, `ST_AsGeoJSON(geom,7)`), both behind `auth.RequireTablet`; `operator.Photo(ctx, id string) (*Photo, error)` and `operator.WritePhoto(w http.ResponseWriter, p *Photo)` (`Content-Type` from the row, `Cache-Control: private, max-age=86400`, `Last-Modified` in `http.TimeFormat`, no ETag, no 304).
- [ ] **Step 1: Failing tests:** `TestTabletRoadsShape` (segment and sign properties and key order from `M:roads/roads.service.ts:303`), `TestTabletRoadsNeedsTablet`, `TestTabletGeofencesIncludesInactive`, `TestPhotoHeaders`, `TestPhotoNotFound`.
- [ ] **Step 2:** Implement; commit `feat(api): tablet roads, geofences and operator photo`.

### Task 8: `internal/tablet` session handlers

**Files:**
- Create: `internal/tablet/{tablet.go,routes.go,handler.go,service.go,repository.go,schema.go}`, `db/queries/tablet.sql`, tests
- Modify: `cmd/api/routes.go`

**Interfaces:**
- Consumes: Tasks 3, 4, 7a, 7b, 7c.
- Produces: handlers `GET units`, `GET roster`, `GET operators/{id}/photo`, `POST login`, `POST logout`, `GET photo`; service functions used by Tasks 9 and 10: `(s *Service) OpenSessionOf(ctx, t auth.TabletSession) (opsession.OpenRow, error)` (401 when closed), `CloseWithSummary(ctx, db, p CloseInput) (closed bool, summary opsession.Summary, err error)` (last seen from `opsession.ParseTabletSeen`), `EndSessionsAfterRepair(ctx, unitID string, at time.Time, actor string) (bool, error)`, `Live(ctx, unitID) (*UnitLive, error)` (`live:unit:<id>`, raw JSON kept for `state.live`), the full repository of `M:tablet/tablet.repository.ts` (all 16 functions, SQL copied). Login: old order (unit has tablet, PIN counter `tablet:pin_fail:<op>` 5 fails then 30 s, bcrypt, one transaction with `lockLogin` and the replace loop, `touchTablet`, held and sim units, `operator_session` ops, `cmd:sim tablet`, Standby S04 unless breakdown, assignment and operator notifications), then `store.IssueTablet`, cookie, and `token` per D-P4-3.
- [ ] **Step 1: Failing tests:** port `tablet-login.test.ts` (all cases listed in INV section 4, against real Postgres and the slot Redis instead of mocks; assert published messages through a PSUBSCRIBE in the test), `tablet-roster.test.ts`, `tablet-session.test.ts` (touch, lastSeen, workStarted, replaced with last seen); plus `TestConcurrentLoginSameUnit` (two goroutines), `TestLoginAndroidToken` (header gives `token`, no header gives the old body), `TestLogoutRevokesAndHolds`.
- [ ] **Step 2:** Implement; commit `feat(tablet): roster, login, logout, photo`.

### Task 9: Tablet work flow handlers

**Files:**
- Create: `internal/tablet/service_flow.go`, `internal/tablet/handler_flow.go`, tests
- Modify: `internal/tablet/routes.go` (one registration line per handler), `internal/tablet/schema.go`

**Interfaces:**
- Produces: `POST p2h`, `POST fit-check`, `GET shift-summary`, `POST shift-end`, `POST status`, `POST start-work`, `POST breakdown` (201), `POST messages` (201), `POST messages/read`, `POST orders/{id}/ack`; bodies per `M:tablet/tablet.schema.ts` (Huma tags: `pin` pattern `^\d{4,6}$`, `hm` 0 to 999999.9, record keys `^[a-z0-9_]{1,16}$`, reasons max 200 after trim, note max 300, `honest` must be `true` with the old message, status enum without `offline`/`breakdown` with the old refine message, `reasonCode` `^[SDMFRP]\d{2}$` nullable, `categoryCode` `^B\d{2}$`, breakdown note max 500). Messages exactly as `tablet.service.ts` (HM messages through `format.HmInput` and `format.Number` with the request locale). `P2H_BREAKDOWN_CATEGORY = "B09"` as a named constant. `shift-end` destroys the cookie and revokes the token; `breakdown` and `messages` answer 201.
- [ ] **Step 1: Failing tests:** port `start-work.test.ts`, `shift-end.test.ts`, `fit-check.test.ts` one to one (real Postgres, slot Redis), plus `TestP2HReplayNoSideEffects`, `TestShiftEndTwiceUnauthorized`, `TestMessageBlockedWhenMoving` (speed above `rules.chat.block_free_text_over_kmh` from `siteconfig`), `TestStatusOperatingIsStartWork`.
- [ ] **Step 2:** Implement; commit `feat(tablet): p2h, fit check, start work, status, breakdown, messages, ack, shift end`.

### Task 10: Tablet state and tablet stream

**Files:**
- Create: `internal/tablet/service_state.go`, `internal/tablet/handler_state.go`, `internal/tablet/stream.go`, tests
- Modify: `internal/tablet/routes.go`

**Interfaces:**
- Produces: `GET /api/tablet/state` (every field and its order from `tablet.service.ts:709-816`: `now`, `shift{code,name,date,theme,endsAt}`, `session`, `unit`, `operator` with `photoUpdatedAt`, `fleet` with `haulSteps`/`retSteps` from `geo.RouteManeuvers` (errors give `[]`), `live` raw, `delayCodes`, `quickMessages`, `breakdownCategories`, `messages` (50), `broadcasts` (all plus fleet, sorted by `createdAt` stable, last 5), `breakdown`, `rules`, `orders`, `orderRoute`, `assignment`, `p2h{done,lastHm,template}`, `fitCheck{done}`, `loaders`); a per-process road graph cache like `M:routes/road-graph.ts` (5 s fingerprint recheck). `GET /api/tablet/stream`: `auth.CurrentTablet` before the stream (JSON 401), snapshot `{type:'snapshot',data:{units,kpi:null}}` from `live:snapshot`, clock from `sim:clock` (`speed` as number, default 1; `paused` `"1"`), session check every 60 s (`touchTablet` or close), forwarding rules of `A:app/api/tablet/stream/route.ts` (own unit channel, `units` through `sse.NewTabletUnits`, `clock`, `site_changed` kinds `road` and `timezone`).
- [ ] **Step 1: Failing tests:** `TestStateShapeAndOrder` (golden JSON produced by the old service is not available in Go tests, so assert key order and types; equality is proven by parity), `TestStateBeforeP2HSendsTemplate`, `TestStateBroadcastsLastFive`; port `app/api/tablet/stream/route.test.ts` (4 cases) plus `TestTabletStreamUnitsFilter`.
- [ ] **Step 2:** Implement; commit `feat(tablet): state and tablet stream`.

### Task 11: `openapi.json` and Android guide

**Files:**
- Create: `cmd/api/openapi.go` (`go run ./cmd/api openapi` prints the spec without connecting), `docs/api/openapi.json`, `docs/api/tablet-android.md`
- Modify: `Makefile` (`openapi`, `openapi-check`, added to `check`), `cmd/api/routes.go` (SSE operations added to the spec by hand: `text/event-stream`, event list)

**Interfaces:**
- Produces: security schemes `tabletCookie` (`fms_tablet`), `controlCookie` (`fms_session`), `bearer`; every tablet operation tagged `tablet` with summary and description in English, request and response schemas, documented error codes per operation (from the codes it can return). `docs/api/tablet-android.md` in plain Indonesian for Bang Kholil: login with `X-FMS-Client: android`, keeping the token, Bearer on every call, `Accept-Language`, reconnecting the SSE stream (`retry`, snapshot first, event types and their `data`), error handling by HTTP status plus `code`, the PIN cooldown, idempotent retries (`clientId`, double tap rules), what changes for him later (nothing in the paths).
- [ ] **Step 1:** `TestOpenAPIHasTabletOperations` (all 20 tablet paths, the bearer scheme, `jsjson.Time` fields as `date-time`).
- [ ] **Step 2:** Implement; `make openapi`; commit `feat(api): openapi.json and android tablet guide`.

### Task 12: CI

**Files:**
- Modify: `.github/workflows/ci.yml` (`openapi-check` step; the parity gate is not in CI, it needs the old image and runs locally, evidence in `docs/PROGRESS.md`)

- [ ] **Step 1:** Add the step; run `make check` locally; commit `ci: openapi check`.

### Task 13a: Parity cases (written early, against old only)

**Files:**
- Create: `parity/cases/auth/*.yaml`, `parity/cases/tablet/*.yaml`, `parity/cases/stream/*.yaml`
- Modify: `parity/roles.yaml`, `parity/tables.yaml`

**Interfaces:**
- Consumes: Tasks 1 and 2 only. Validated old against old on the stack (0 diffs, `record` shows every expected status), so cases are ready before the Go handlers exist.
- Produces, per handler: the 2xx case, 401 (no session, and expired session where the handler needs one), 400 (bad body: one field wrong at a time, see the Huma field order TODO), 404 and 409 where the old code has them, and the flows: login, p2h ok, p2h with X (breakdown), fit check safe and risky, start work and every 409, status with and without reason, shift end with each HM error and success, logout, double submit of p2h, shift end, start work and message with the same `clientId`, PIN failures to cooldown (an operator used by no other case, so the counter left in Redis cannot leak into another case), order ack with a `sent` order inserted by `setup_sql`, roster and photo for the early login window (`redis_setup` sets `sim:clock` to 50 min before the next shift), SSE cases for both streams (snapshot and clock first, published `ui:unit:<id>`, `units` filtering, `site_changed` road forwarded and geofence not, control role filtering of `alert` and `message`). `tables:` on every writing case (`operator_session`, `fleet_assignment`, `breakdown`, `message`, `alert`, `alert_activity`, `audit_log`; `tables.yaml` ignores `audit_log.ts` and every `now()`-filled column with a reason).
- [ ] **Step 1:** Write cases; `go run ./cmd/parity compare` of old `:3291` against a second old container with its own database and Redis (not `--old :3291 --new :3291`: with the db flags that double-counts, see `tools/parity/README.md`), with `parity-reset` before it: 0 diffs. Commit `test(parity): phase 4 cases for auth, tablet and streams`.

### Task 13b: Gate run

- [ ] **Step 1:** `make parity PARITY_GATE='POST /api/auth/*,GET /api/auth/*,GET /api/stream,* /api/tablet/*'`. Every diff is either fixed in the Go code (the default) or, when the old behaviour cannot be reproduced at all (token and cookie values, `now()` columns, `tablet:seen` wall time), an allow entry with a reason marked "needs Abel". Rerun until the gate passes. Save `parity/out/report.md` excerpt (per-handler table) for Task 14.
- [ ] **Step 2:** `make check` green.

### Task 14: Docs and phase gate

**Files:**
- Modify: `docs/PLAN.md`, `docs/PROGRESS.md`, `docs/TODO.md` (close the Phase 4 items done: response layer, shutdown hook, locale, auth middleware order, table diffs, per-handler report, B-1 body rule if done; add what is left), `docs/QUESTIONS.md` (decisions D-P4-1..6, old bugs copied), `CLAUDE.md` (packages `auth`, `sse`, `tablet`, `live`, `unitops`, `siteclock`, `sitestate`, `access`; test slots; parity stack targets), `README.md` (make targets, Android guide link), `docs/DESIGN.md` (SSE paragraph: the 500 m tablet filter is old behaviour), `parity/README.md` and `tools/parity/README.md` (`PARITY_GATE`, Task 13b result, `jq`)
- [ ] **Step 1:** Run the `docs-sweep` agent with the changed file list; apply its findings.
- [ ] **Step 2:** Commit `docs: phase 4 gate`.

## Phase gate

`make parity` with the Phase 4 gate globs passes (24 of 24 handlers covered and passing, allow entries listed with reasons), `make check` green, `docs/api/openapi.json` committed and `make openapi-check` clean, a whole-branch review finds no blocker. Push and PR still wait for Abel (feat/phase-3 is not pushed yet).

## Open questions (Task 14 copies them into `docs/QUESTIONS.md`)

- Q-P4-1: Android sends `X-FMS-Client: android` to get the token in the login body (D-P4-3). Bang Kholil needs to know; alternative is a separate path `POST /api/tablet/token`. Default: the header.
- Q-P4-2: Bearer requests choose the language with `Accept-Language` (D-P4-5). Alternative: a per-operator language setting. Default: the header.
- Q-P4-3: The 14 Dec target: Phase 4 alone is about 15 tasks; Phases 5 to 7 remain. Recommendation: treat 14 Dec as the date for Phase 4 (tablet and auth usable by Android), and agree a new date for Phases 5 to 7.
