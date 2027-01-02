# Design: fms-be (Go) and fms-fe (Next.js)

Status: draft for Abel's approval, 2 December 2026.
Visual version (plain language, Express to Go mapping): https://claude.ai/artifact/BXF2oZ7922NsKdRa9CbH7w

## 1. Why

Perspective FMS must handle 200 to 300 units with live dashboards and an Android native tablet app (built by Bang Kholil). The current demo (`perspective-fms`) works, but its backend lives inside Next.js. Abel decided to rebuild the backend in Go and connect a web front end to it, as fast as possible, without lowering quality.

## 2. Goals

- `fms-be`: a Go backend that behaves exactly like the current `perspective-fms` backend: same API paths, request and response JSON, error codes and messages, SSE events, Redis messages, database schema and derived numbers.
- `fms-fe`: the current `perspective-fms` web UI, moved to its own repo and talking to `fms-be` over `/api`.
- A parity harness that proves sameness, run in CI. An endpoint is done only when it passes its own tests, the parity check, and a review by a second agent.
- A stable API contract (`openapi.json`) for the Android tablet app, published first.
- `make setup` after clone installs everything; `make dev` runs locally; `make up-prod` runs on the server.
- Tracking files in each repo: `docs/PLAN.md`, `docs/PROGRESS.md`, `docs/TODO.md`, `docs/QUESTIONS.md`.

## 3. Non-goals

- No change to `perspective-fms`, `be-fms` or `fe-fms`. `perspective-fms` stays the pitching demo and the parity reference.
- No new features and no behaviour changes during the migration. Bugs found in the old backend are logged in `QUESTIONS.md`, copied as-is, and fixed after parity is reached, on Abel's decision.
- No rewrite of the simulator: the existing `perspective-fms-simulator` image is reused.
- No redesign of the UI.

## 4. Anti-goals

- Shortcuts that would not survive production: skipped tests, disabled lint rules, hardcoded values, `TODO` code paths shipped as done, parity "accepted" by loosening the comparison.
- Claiming done without evidence (command output in `PROGRESS.md`).

## 5. Constraints

- Deadline pressure: target 14 December 2026. Scope is cut, quality is not. Whatever is not parity-proven by then is not used.
- Same PostgreSQL schema: migrations are copied from `perspective-fms/infra/db/migrations` unchanged; new migrations only add (TimescaleDB, River tables).
- Team knows Go; Abel does not, so docs and reports are in plain Indonesian.
- Stack changes need Abel's approval (approved: Go stack in the design artifact).

## 6. Approaches considered

| Approach | Trade-off | Decision |
| --- | --- | --- |
| A. Go backend + current web UI moved to `fms-fe` | UI already finished and tested; only `/api` target changes. Fastest path to a full product | **Chosen** |
| B. Go backend + continue `fe-fms` (paused at P4 Task 7) | Cleaner template, but most screens still to build | Rejected: too slow |
| C. Keep Node backend (`be-fms`) | No rewrite risk | Rejected by Abel: Go chosen |

## 7. What the contract is

Measured on 2 December 2026 in `perspective-fms`:

- 120 route files, 150 handlers under `apps/web/src/app/api`. All are called by the UI (some through built URLs such as master CRUD `${endpoint}/${key}` and unit detail tabs). None are dead. Old `dev` at `09a6923` (7 December) has 168 handlers (base maps, overlays, map tiles, site and tablet map, unit assign, order cancel). The catch-up to old `1b7ae31` (old `dev` merge `cb54d43`, 12 December) adds the two road-node handlers: 170. The second catch-up to old `2258cc9e` (old `dev` merge `f32ebee`, same content, 23 December) adds `GET /api/brand/{file}` and `GET /api/map/site/{file}`: 172 handlers, the parity target until then. Old `6c092b5` (30 December) has 201, the parity target now (D-P5-10 and D-P5-15 in `docs/QUESTIONS.md`).
- 2 UI files read the database directly (`app/(app)/layout.tsx`, `app/(app)/units/[id]/page.tsx`); in `fms-fe` they call the API instead.
- SSE: `/api/stream` (control room) and `/api/tablet/stream` (tablet), event names and payloads in `docs/04-architecture.md`.
- Redis: names in `packages/shared/src/channels.ts`, message shapes in `packages/shared`.
- Error body `{ error: { code, message } }`; the message is Indonesian or English through the existing dictionary, so `fms-be` carries the same message catalogue.
- Session cookies `fms_session` and `fms_tablet` (iron-session). For the Android app see question Q-3.

## 8. Architecture of fms-be

As in the design artifact:

- Programs: `cmd/api` (REST + SSE, stateless, can run 2), `cmd/worker` (telemetry, one active per site with a Postgres advisory lock), `cmd/fmsctl` (migrate, site add, site list, seed, health), `cmd/ingest` (McEasy GPS webhook, one process for all sites, writes `tlm:raw`).
- Package per domain under `internal/<domain>/` with `routes.go`, `handler.go`, `service.go`, `repository.go`, `<domain>.go`.
- Libraries: Huma v2 on `net/http` ServeMux, pgx v5 + sqlc, dbmate (embedded), go-redis v9 with Redis 8 (minimum 7.0: `EXPIRE NX` in the login limit), River, caarlos0/env, excelize, x/crypto, x/sync, x/text (collate), modernc.org/sqlite (pure Go, reads MBTiles map tiles; D-P5-10). Tests: `testing` + testify. Tools pinned in `tools/go.mod`; golangci-lint as pinned binary.
- Pure domain code (`mining`, `shift`, `geo`) ported from `packages/domain` with test vectors exported from the TypeScript tests.
- Realtime: same SSE behaviour as today (section 12a), per-client bounded queue so one slow tablet cannot block others.

Multi-site (old `6c092b5`, 30 December): one database with schema `core` (accounts, roles, sessions, sites) and one schema per site; the api and each worker connect as `fms_core` or `fms_site_<id>`, a site account reads core only through the views of `db/link`. Each site has its own Redis number and channel prefix (`<site>:...`); number 0 holds what all sites share. The front router in `cmd/api` takes the site from the address (`/<site>/api/...`), one worker runs per site. Details: `.claude/rules/api.md` and `worker.md`.

## 8a. Coding rules (agreed with Abel, 30 Nov and 2 Dec 2026)

These go into `fms-be/CLAUDE.md` (short) and `.claude/rules/` and are enforced by lint and CI where possible.

1. Layers: route (`routes.go`) -> handler -> service -> repository, one package per domain. Auth and role checks run as Huma operation middleware, before the input is parsed (the old backend ran `requireAccess` before it read the body, so a wrong role gets 403 even with a bad body). Handler: input, response. Service: logic, transactions, publish. Repository: SQL only. Domains call each other through services, never another domain's repository (checked in review: service and repository share one package, so depguard cannot tell them apart; `depguard` does keep `internal/platform` free of domain imports).
2. No hardcode. Error codes in one file `internal/apperr/codes.go` (`apperr.CodeNotFound`, value `"NOT_FOUND"`, same codes as the old backend). Other values by kind: Redis names in `internal/realtime/channels.go`, status enums in their domain, per-server settings in `.env` via `config.Config`, business rules in `site_setting`, user-facing text in the message catalogue, fixed technical numbers as named constants in the file that uses them. Lint: `goconst`, `mnd`.
3. Go naming: MixedCaps, never ALL_CAPS; initialisms upper case (`userID`, `apiURL`). Lint: `revive`.
4. SQL hand-written in `db/queries/*.sql`, code generated by sqlc, always parameterised. No ORM. Heavy aggregation in SQL, business formulas in pure packages.
5. Schema changes are new migration files only; existing migrations are never edited.
6. API response `{ data }` or `{ error: { code, message } }` with correct HTTP status; same as the old backend.
7. Time stored UTC; shift logic WITA through `internal/shift`; `time/tzdata` embedded.
8. Every query has a context timeout; no queries in loops; logs are JSON and never contain PINs, tokens or passwords.
9. Libraries: the ones in section 8, plus any library that is actively maintained, has a permissive license, is clearly better than hand-written code, and passes the same tests and parity (Abel, 2 Dec). Each addition is logged in `docs/PROGRESS.md` with the reason. Small things (under ~100 lines) stay hand-written.
10. Tests: pure code and services unit-tested; endpoints and queries tested against real Postgres and Redis from Docker; parity for every handler.
11. `make check` (format, lint, tests, govulncheck) green before every commit; CI runs the same.
12. Conventional commits in English, no Claude attribution lines, no `.env` committed; PR assignee `marcoabelz`.
13. Docs follow code in the same PR; progress, todo and questions logged in `docs/`.
14. Auth: session tokens are random 32 bytes stored as SHA-256 hashes; the same token is accepted as cookie (web) or `Authorization: Bearer` (Android). Revocable at any time.

## 9. Parity harness

Lives in `fms-be/parity/`.

1. Start both backends against two copies of the same seeded database (profiles `bka` and `wbn`) and the same fixed clock.
2. Request suite: every handler gets cases for success, validation error, unauthorised, forbidden and not found, per role. Cases come from the existing Vitest route tests and e2e flows plus hand-written ones.
3. Run each case on both, compare status, headers that matter (content type, set-cookie names) and JSON body field by field. Allowed differences are listed per field with a reason (for example generated ids), reviewed by Abel.
4. Writes: after each mutating case, compare the affected tables in both databases.
5. Worker: replay a recorded `tlm:raw` and `evt:ops` stream (one full shift) into both workers and compare derived tables (cycles, alerts, fuel, unit state) and published UI events.
6. SSE: subscribe to both streams during the replay and compare event sequences after normalising timing.
7. Excel exports: compare cell values sheet by sheet.

The report lists per handler: pass, fail, or not yet covered.

## 10. Work breakdown

Each phase ends with a gate. Phases 4 and 5 run in parallel agents, one domain per agent, each followed by a separate review agent and the parity check.

| Phase | Content | Gate |
| --- | --- | --- |
| 0 | Repos, `make setup`, `make dev`, CI, Docker image, config, logging, apperr, Huma skeleton | Fresh clone: `make setup` then `make dev` works; `make check` green |
| 1 | Parity harness skeleton running against the old backend | Harness records old responses for 10 sample handlers |
| 2 | Migrations, TimescaleDB, sqlc, seed (bka, wbn), `mining`/`shift`/`geo` | All exported test vectors pass |
| 3 | Worker pipeline and detectors | Worker replay parity passes; `sim-check` matches |
| 4 | Auth, SSE hub, tablet endpoints, `openapi.json` for Bang Kholil | Tablet handlers 100% parity |
| 5 | Remaining domains (dispatch, alerts, breakdowns, chat, fuel, production, safety, reports + Excel, site editor, master, settings, access, activity, demo) | 172 of 172 handlers parity pass at old `2258cc9e`; 201 at old `6c092b5`, all pass on 31 Dec: 1087 cases, 0 diffs (150 when measured on 2 Dec, 168 at old `09a6923`, 170 at `cb54d43`) |
| 6 | `fms-fe`: copy web app, remove API and server modules, proxy `/api` to `fms-be`, fix 2 direct-DB pages | Existing e2e suite passes against `fms-be` |
| 7 | Load test 300 units / 350 connections, backup and restore, server runbook | Targets met, runbook reviewed |

## 11. Agent workflow

- Orchestrated with the Workflow tool, one module per implementer agent, isolated git worktrees.
- Every implementer brief includes: the old route files and service code to mirror, the parity cases, the definition of done, and the shell rules.
- A separate reviewer agent reads the diff against the old code, never the implementer's summary.
- Nothing merges to `main` without: `make check` green, parity pass for the module, review pass.
- Daily report to Abel in plain Indonesian: phases, handler parity count, blockers, questions.

## 12. Open questions

- Q-1: exact PoC date and must-have modules.
- Q-2: GPS brand and protocol (needed by about 15 December for `cmd/ingest`).
- Q-3 (decided 2 Dec): Android uses `Authorization: Bearer`, web keeps cookies, same session table (rule 14). Bang Kholil to be informed.
- Q-4: real site map data from the client.
- Q-5: raw telemetry retention (default 12 months).

## 12a. Decisions after the builder check (2 Dec)

Calls made by Claude, open for Abel to overrule:

- **Sessions.** The old control room cookie is a sealed iron-session; the tablet cookie is checked against `operator_session`. `fms-be` adds one new table `auth_session` (additive migration, allowed). Tokens are random and stored hashed, so no `SESSION_SECRET` (iron-session password) is needed; it was dropped on purpose. Since multi-site the control room sessions are in `core.auth_session` and the tablet sessions in `auth_session` of the site schema. Cookie names, attributes and TTL (13 h) stay the same; cookie values differ, so parity compares names and attributes only. Tablet login keeps its JSON body and adds one field `token` for Android (only with header `X-FMS-Client: android`, case-insensitive): the only intended contract difference, listed in the parity allow-list. The language comes from the `fms_lang` cookie first, exactly like the old backend. Without the cookie, a request with `Authorization: Bearer` or `X-FMS-Client: android` (Android, also the login screen; Q-P4-4) uses the primary tag of `Accept-Language` (`en` gives English, anything else Indonesian) (D-P4-5).
- **No mixed backends.** No proxying of unported paths to the old Next backend. `fms-fe` + `fms-be` go live only as a whole, after all handlers pass (172 of 172 at old `2258cc9e`, 201 of 201 at old `6c092b5` on 31 Dec). Until then `perspective-fms` stays the system in use, including on 14 December if needed.
- **`GET /api/ui/context` (new, fms-fe Phase 6).** The old Next pages read the site profile, the zone and the shift schedule straight from the database before rendering, also the login and tablet screens without a session. `fms-fe` has no database, so this one route gives them, without a session: the profile, the site zone (one zone per site since old c59b2fa9), the active brand id (`brand.Active`, so fms-fe and fms-be cannot disagree on `FMS_BRAND`), nothing secret, and only the schedule version in force now. With a valid control room token (cookie or Bearer) it also returns the user, the menu keys of the role, the home page and every scheduled version, so one call serves the layout, the login redirect and the menu. It has no old counterpart, so no parity case; its test is `TestUIContext`.
- **SSE.** Same behaviour as old: snapshot and clock first, one SSE message per `ui:events` message, `retry: 3000`, `: ping` every 15 s. The 1-second batching from the design artifact is a post-parity improvement, not part of this migration. The tablet unit filter (own unit and units within 500 m every event, far units every 5th) is old behaviour (`tablet-units.ts`) and is ported (`internal/sse/tabletunits.go`).
- **Deploy.** `fms-be` runs as a separate stack with its own DB and Redis. It never shares the old worker's consumer group. Cutover = dump of the live DB restored into the new stack, then TimescaleDB conversion, rehearsed first on a copy.
- **Libraries.** Turf functions (`booleanPointInPolygon`, `distance`, `length`) are hand-ported because Go geo libraries use a different Earth radius than Turf and the numbers must match. For the DXF import, a maintained Go DXF library is used if one parses the same entities; otherwise the 99 lines are ported. Rule 9 applies.
- **Seed.** `fmsctl seed` loads SQL fixtures dumped from the TypeScript seed (profiles `bka`, `wbn`, `mbma`), so both backends in the parity harness start from identical rows. The random history generator is not ported.
- **Error codes.** The old backend uses 7 generic codes plus the custom ones below (`UNAUTHORIZED` 401, `FORBIDDEN` 403, `NOT_FOUND` 404, `BAD_REQUEST` 400, `CONFLICT` 409, `VALIDATION` 400, `INTERNAL` 500; `apps/web/src/server/http.ts`) with a translated message. `apperr` mirrors these and also the custom codes of the old auth and tablet services (`INVALID_CREDENTIALS` 401, `TOO_MANY_ATTEMPTS` 429, `TABLET_LOGIN_REQUIRED` 401, `INVALID_PIN` 401, `PIN_COOLDOWN` 429, `HM_BELOW_START` 400, `HM_LARGE_GAP` 400, `P2H_REQUIRED` 409, `FIT_CHECK_DONE` 409, `UNIT_BREAKDOWN` 409, `ALREADY_OPERATING` 409, `NO_ASSIGNMENT` 409, `NOTE_REQUIRED` 400), plus the control room codes of Phase 5 (71, `TestCustomCodeStatusPhase5`) the catch-up (13, `TestCustomCodeStatusCatchUp`) and the site editor catch-up (8: `URGENT_TYPE`, `URGENT_MATERIAL`, `URGENT_TARGET`, `DESTINATION_MOVE_OVERLAP`, `NODE_OFF_ROAD` 400; `NODE_ROUTE_CONFIRM`, `ROAD_ROUTE_CONFIRM`, `NODE_EXISTS` 409; `TestCustomCodeStatusSiteEditor`), each with the status of the old `AppError` call, so rule 2's example becomes `apperr.CodeNotFound` = `"NOT_FOUND"`. Parity compares status, code and message exactly, except the Zod-generated detail after the colon in `VALIDATION` messages: there the prefix and field path must match and the detail is an allowed difference.
- **Clock.** "Now" comes from Redis `sim:clock` as in the old backend; the harness pins it. Columns filled by SQL `now()` are normalised, each listed.

## 13. Left to the builder

Exact package names inside domains, test case data, normalisation rules (each listed and reviewed), CI job layout, Makefile details.
