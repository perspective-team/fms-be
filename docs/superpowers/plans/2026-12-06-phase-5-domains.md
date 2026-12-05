# fms-be Phase 5: Remaining Domains Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** `cmd/api` serves the remaining 125 handlers of the old Next.js backend (control room: dispatch, fleets, alerts, breakdowns, chat, fuel, production, safety, reports and Excel exports, site editor, master data, operators, attendance, units, settings, access, activity, demo) exactly like the old backend, so that `make parity PARITY_GATE='* /api/*'` proves 150 of 150 handlers, side effects included.

**Architecture:** Same shape as Phase 4. Wave 1 builds what every domain shares (harness v3 for files and Excel, all remaining error codes and the full message catalogue, the Excel writer and report period, small shared reads). Waves 2 to 4 port one domain group per agent, in dependency order (dispatch before fleets and routes, fleets before geofences, replacements and fleet import; report reads before units, alerts and Excel reports). After each wave the controller merges, regenerates generated files and runs the parity gate for that wave on the single parity stack. Wave 5 is the 150-handler gate, the docs sweep and the final review.

**Tech Stack:** Go 1.27, Huma v2 on `net/http`, pgx v5 + sqlc, go-redis v9, `github.com/xuri/excelize/v2` (listed in DESIGN section 8, first added to `go.mod` by Task 3), existing `internal/{apperr,i18n,jsjson,jsmath,jsstr,format,shift,geo,mining,siteconfig,sitectx,siteclock,sitestate,auth,access,sse,realtime,unitops,dispatch,breakdown,chat,master,material,operator,road,geofence,alert,opsession,tablet,parity,testvec}`. No other new Go dependency. Old code tools: Node 24 (vectors and the i18n dump only).

**Spec:** `docs/DESIGN.md` sections 7, 8, 8a, 9, 10, 12a (binding), `CLAUDE.md` (rules, packages, definition of done). Old code: `git -C <old> show dev:<path>`; "A:" = `apps/web/src/`, "M:" = `apps/web/src/server/modules/`, "R:" = `apps/web/src/app/api/`, "D:" = `packages/domain/src/`, "S:" = `packages/shared/src/`, "DB:" = `packages/db/src/repo/`. Style and granularity template: `docs/superpowers/plans/2026-12-05-phase-4-auth-sse-tablet.md`.

## Handler inventory

`parity/handlers.yaml` (generated from the old route files) lists 150 handlers, the same number as DESIGN section 7. Ported so far: 24 in Phase 4 (3 auth, 1 control SSE, 20 tablet) and `GET /api/health` (Phase 0). **Remaining: 125.** The table assigns every one of them to exactly one task (counts add up to 125).

| Task | Old module(s) | Handlers | n |
| --- | --- | --- | --- |
| 5 | `M:dispatch` | `GET /api/dispatch/board`, `GET /api/dispatch/orders`, `GET /api/dispatch/preview`, `POST /api/dispatch/orders`, `POST /api/dispatch/suggestions/{id}/{decision}`, `POST /api/fleets/{id}/{action}` | 6 |
| 6 | `M:reports` (reads) | `GET /api/production`, `GET /api/production/cycles`, `GET /api/fuel`, `GET /api/fuel/units/{id}/hourly`, `GET /api/safety`, `PATCH /api/safety/overspeed/{id}`, `GET /api/breakdowns/stats` | 7 |
| 7 | `M:operators`, `M:attendance` | `GET /api/operators`, `PATCH /api/operators/{id}`, `GET`/`PUT`/`DELETE /api/operators/{id}/photo`, `GET /api/attendance`, `GET /api/attendance/export`, `GET /api/attendance/operator/{id}` | 8 |
| 8 | `M:breakdowns` | `GET /api/breakdowns`, `POST /api/breakdowns`, `PATCH /api/breakdowns/{id}`, `GET /api/breakdowns/{id}/suggestion` | 4 |
| 9 | `M:chat` | `GET /api/conversations`, `GET`/`POST /api/conversations/{id}/messages`, `POST /api/conversations/{id}/read`, `POST /api/broadcast` | 5 |
| 10 | `M:settings`, `M:site-profile`, `M:weather` | `GET`/`PUT /api/settings`, `GET`/`POST /api/settings/site-profile`, `GET /api/map/layout`, `GET`/`POST /api/weather` | 7 |
| 11 | `M:shifts` | `GET /api/shifts`, `POST /api/shifts`, `POST /api/shifts/preview`, `DELETE /api/shifts/scheduled`, `GET /api/site/shift-schedule` | 5 |
| 12 | `M:materials` | `GET`/`POST /api/materials`, `PATCH`/`DELETE /api/materials/{code}` | 4 |
| 13 | `M:master` | `GET /api/master/overview`; `GET`/`POST /api/master/delay-codes`, `PATCH`/`DELETE .../{code}`; `GET`/`POST /api/master/quick-messages`, `PATCH`/`DELETE .../{code}`; `GET`/`POST /api/master/operators`, `PATCH`/`DELETE .../{id}`; `POST /api/master/units`, `PATCH`/`DELETE .../{id}` | 16 |
| 15 | `M:fleets` | `GET`/`POST /api/fleets`, `GET /api/fleets/setting`, `POST /api/fleets/preview`, `PATCH`/`DELETE /api/fleets/{id}` | 6 |
| 16 | `M:routes` | `GET`/`POST /api/site/routes`, `POST /api/site/routes/preview`, `DELETE /api/site/routes/{id}`, `POST /api/site/routes/{id}/send` | 5 |
| 17 | `M:units`, `M:site` | `GET /api/units`, `GET /api/units/summary`, `GET /api/units/export`, `GET /api/units/{id}`, `GET /api/units/{id}/{fuel,history,maintenance,performance,safety,track}`, `GET /api/site/trail` | 11 |
| 18 | `M:alerts`, `M:corrective-actions` | `GET /api/alerts`, `GET /api/alerts/{id}`, `POST /api/alerts/{id}/{action}`, `GET`/`POST /api/corrective-actions`, `PATCH /api/corrective-actions/{id}` | 6 |
| 19 | `M:reports` (Excel) | `GET /api/reports/overview`, `GET /api/reports/{type}` | 2 |
| 20 | `M:access`, `M:activity` | `GET`/`PUT /api/access`, `GET /api/access/history`, `GET /api/activity` | 4 |
| 21 | `M:roads` (roads, points) | `GET`/`POST /api/site/roads`, `PATCH`/`DELETE /api/site/roads/{id}`, `GET`/`POST /api/site/road-points`, `PATCH`/`DELETE /api/site/road-points/{id}` | 8 |
| 22 | `M:roads` (signs, DXF) | `POST /api/site/road-signs`, `PATCH`/`DELETE /api/site/road-signs/{id}`, `POST /api/site/road-signs/import/preview`, `POST /api/site/road-signs/import` | 5 |
| 24 | `M:fleets` (import) | `GET /api/fleets/import/template`, `POST /api/fleets/import/preview`, `POST /api/fleets/import` | 3 |
| 25 | `M:geofences` | `GET`/`POST /api/site/geofences`, `PATCH`/`DELETE /api/site/geofences/{id}`, `POST /api/site/geofences/{id}/destination` | 5 |
| 26 | `M:replacements` | `GET /api/dispatch/replacements`, `POST /api/dispatch/replace`, `POST /api/dispatch/replace/return` | 3 |
| 27 | `M:demo` | `GET /api/demo/scenarios`, `POST /api/demo/reset`, `POST /api/demo/scenarios/{id}/run`, `POST /api/demo/speed`, `POST /api/demo/weather` | 5 |

Excel responses (5): attendance export, units export, reports `{type}`, activity (`format=xlsx`), fleet import template. Uploads (3 kinds): raw image body (`PUT /api/operators/{id}/photo`), multipart xlsx (`POST /api/fleets/import/preview`), multipart DXF (`POST /api/site/road-signs/import/preview`). Harness v3 (Task 1) adds both.

## Global Constraints

- Old repo is read-only, ref `dev`. Scripts read it with `git show` and `git archive`; they never check out, install or write inside it.
- No behaviour change. Old bugs are copied and reported by the task in its final message; Task 30 writes them to `docs/QUESTIONS.md`.
- Paths, request and response JSON, status codes, error codes and messages (ID and EN), headers `Content-Type` and `Content-Disposition` (Excel filename), Redis channels, stream entries and keys equal the old backend.
- Layers per CLAUDE.md rule 1. Every control route takes `auth.RequireUser` or `auth.RequireAccess(d.store, <keys>)` as Huma operation middleware, with the access keys the old controller passed to `requireAccess` (cite the controller line). 401 comes before 403, 403 before body parsing. Where the old controller parsed input before `requireAccess`, copy that order and cite it.
- Error codes live only in `internal/apperr/codes.go` (Task 2 adds all of Phase 5). Messages through `i18n.Tr`; English comes from the synced catalogue (Task 2), so domain tasks never edit `internal/i18n`.
- Response DTOs are handler types (names unique across the api, prefixed with the domain, e.g. `FleetCardDTO`), never domain types. Instants `jsjson.Time`, fractions `jsjson.Num` or `*float64` where the old value can be `null`, field order as the TS object literal (cite the TS line). Every new `jsjson.Object[V]` in a response needs its alias in `internal/platform/httpx/huma.go` (only Task 2 edits that file; a domain task that needs a new alias names it in its final message and the controller adds it at merge).
- SQL copied from the old repo text (`M:*/*.repository.ts`, `DB:*`), only placeholders change. Query names in `db/queries/*.sql` are prefixed with the package (`FleetList`, `ShiftPlanSave`) because sqlc names are global. Each task adds only its own `db/queries/<package>_<topic>.sql`. Only `*repository.go` files import `dbgen`. Dynamic SQL (variable filters, sort) is hand-written pgx in a `*repository.go`, parameterised, listed in the task report.
- No new migrations: the schema is the old one. A task that believes it needs one stops and reports.
- Writes run in one transaction like the old `db.begin`; publishes the old code did after commit (`afterCommit`) run after commit. `evt:ops` through `unitops.PublishOps` / `realtime.PublishOps`, UI events through the existing publisher in `internal/realtime`, `cmd:sim` through `unitops.SendSimTablet`'s sibling for plain commands (Task 4 adds `unitops.SendSim`).
- "Now" is `siteclock.Now`; shift logic through `sitestate.From(ctx).Calendar`; display zone through `sitestate.From(ctx).DisplayTZ`.
- Site editor writes (roads, points, signs, geofences, routes, shifts) call `deps.roads.Reset()` where the old code called `resetRoadGraph()`, and bump `shift:schedule:version` where the old code did.
- Upload routes read `RawBody []byte` and parse with stdlib `mime/multipart`; each sets `huma.Operation.MaxBodyBytes = uploadMaxBytes` (8 MiB, named constant in the package) so the old size checks (`FLEET_IMPORT_TOO_BIG` 2 MiB, `DXF_TOO_BIG` 5 MiB, photo 200 KiB) answer, not Huma's own 413.
- Excel files are written with `internal/xlsx` (Task 3) only.
- Shell rules for every agent: one simple command per call, no `$(...)`, backticks, loops or subshells in tool calls; read with Read/Grep/Glob; edit with Edit/Write; no `rm -rf` (use `mktemp -d` in the scratchpad). Scripts committed to the repo may use normal shell.
- **Test slots.** Each parallel task gets slot `N` (in the wave table), runs `make test-env N=<N>` once and passes the two printed values: `TEST_DATABASE_URL=... TEST_REDIS_URL=... go test -race -p 1 ./internal/<pkg>/` and `make check TEST_DATABASE_URL=... TEST_REDIS_URL=...`. Never the dev Redis 6390, the old demo (5433, 6380, 3200) or the parity stack.
- **Parity stack.** Only the controller runs `make parity*` (wave gate tasks 14, 23, 28, 29). Domain tasks write cases and check them offline with `go run ./cmd/parity check` (Task 1).
- **Parity cases per handler** in `parity/cases/<task-dir>/`: a 2xx case; a 401 case (no session) for every `session: true` handler; a 403 case (a role whose access map lacks the key, with an invalid body where the handler reads one, to prove 403 comes first) for every `RequireAccess` route; a 400 case for every handler with `body: true` or `query: true` (one field wrong per case); every 404, 409, 413 and 422 the old service throws that is reachable on the seeded data. Writing cases list `tables:` (the tables the old service writes) and only change rows they create themselves (in `setup_sql` or an earlier step of the same case) or rows no other case directory reads, because all cases run in one database in path order.
- **Shared files and merges.** Domain tasks touch these shared files only as stated: `cmd/api/routes.go` (one `Register` line per package in the domain block, plus `deps` fields if the task says so), `parity/tables.yaml` (append under a `# Task N` comment), `parity/roles.yaml` (append only). Generated files `internal/dbgen/*` and `docs/api/openapi.json` are regenerated by each task (`make gen`, `make openapi`) and, on merge conflicts, regenerated again by the controller on the merged tree, never hand-merged. Only Task 1 edits `internal/parity`, `cmd/parity`, `tools/parity`; only Task 2 edits `internal/apperr`, `internal/i18n`, `internal/platform/httpx`; only Task 27 edits `internal/platform/config` and `.env.example`; only Task 30 edits `docs/*.md`, `CLAUDE.md`, `README.md`.
- Every task's final message lists: files, test commands with output, old bugs copied, allow entries proposed (none expected), aliases or shared-file lines the controller must add, and anything for docs.

## Decisions (Task 30 copies them into `docs/QUESTIONS.md` under "Keputusan yang gua ambil tanpa nanya")

- D-P5-1 Message catalogue: the whole old dictionary (`A:lib/i18n/en.ts` `EN`, plus `EN_DATA` and `EN_PATTERNS` of `translateData`) is dumped by a script into `internal/i18n/data/en.json` and embedded, instead of copying strings by hand per handler. `internal/i18n/en.go` keeps only fms-be entries (zod texts). Reason: 21 domain tasks would otherwise edit one map and miss strings. Unused entries cost nothing.
- D-P5-2 All Phase 5 error codes are added in one task (Task 2) with the status the old `AppError` call uses.
- D-P5-3 Excel parity compares, per workbook: sheet names and order, and per cell the raw value and its type (string, number, bool, date serial, empty), plus `Content-Type` and `Content-Disposition`. Styles, widths, fonts, merges, freeze panes and document metadata (`created`) are not compared (DESIGN 9.7: "cell values"). `internal/xlsx` unit tests pin the number formats, header row, merges and autofilter to the old `excel.ts`.
- D-P5-4 DXF: the old code uses the npm `dxf-parser`; Go gets a hand-written reader for the subset it reads (ENTITIES section: `INSERT`, `POINT`, `TEXT`, `MTEXT`, others counted as skipped), proven by vectors made from the old `parseDxf` (DESIGN 12a allows the port; rule 9: under 100 lines stays hand-written).
- D-P5-5 Uploads: `RawBody []byte` plus stdlib `mime/multipart` (see Global Constraints), so every old size and file error keeps its code and text.
- D-P5-6 Site profile switch in parity: the harness capture subscribes to `cmd:worker` too, so `POST /api/settings/site-profile` reaches its 2xx path on both sides (one receiver, the harness). `503 WORKER_OFFLINE` is covered by a Go test only. No worker runs, so the queued job stays and later cases see `SITE_PROFILE_BUSY` (both sides equal).
- D-P5-7 Demo cases live in `parity/cases/zz-demo/`, so they run last: `POST /api/demo/reset` rewrites rows other cases read.
- D-P5-8 Wave gates: implementers do not run the parity stack (one stack, fixed ports). The controller merges a wave, runs the wave gate and sends each diff back to the task that owns the handler.
- D-P5-9 `GET /api/units` and `/api/units/{id}` read the same `live:*` keys as the old code; the parity stack has them from `parity/live-fixture.json` (Phase 4), so live values are equal by construction.

## Review Focus

- Wrong role or no session on a control route with a bad body: 401 first, then 403, and never a 400 (old `requireAccess` ran before parsing). Every task's `TestAccess<Domain>` loops over its routes with no session (401) and with a role whose access map lacks the key plus an invalid body (403).
- Two people edit the same record: the second save with an old `updatedAt` gets the old 409 (`MASTER_STALE`, `GEOFENCE_STALE`, `SHIFT_PLAN_STALE`, `ACCESS_STALE`, `REPLACE_RETURN_CHANGED`) and writes nothing. Tests `TestUpdateStale*` in Tasks 11, 13, 20, 25, 26.
- A site edit must reach the tablet and dispatch at once: after a road, point, sign, geofence or route write the next `road.GraphCache.Get` rebuilds (`Reset` called) and `site_changed` is published with the old kind; after a shift plan save `shift:schedule:version` is incremented and `sitestate` reloads. Tests `TestEditResetsRoadGraph` (Tasks 21, 25, and 16 if the old routes service resets) and `TestSaveBumpsScheduleVersion` (Task 11).
- Bad uploads: empty file, wrong type, missing `file` field, a non-zip `.xlsx`, a sheet with more than 50 rows, a DXF with more than 500 candidates, a photo over 200 KiB or of a wrong type: the old code and text (`FLEET_IMPORT_FILE`, `FLEET_IMPORT_TOO_BIG` 413, `FLEET_IMPORT_INVALID`, `DXF_EMPTY`, `DXF_INVALID`, `DXF_TOO_MANY`, `DXF_TOO_BIG` 413, photo text from `A:lib/master-records.ts:118-120`), never a panic, a Huma 413 or a 422. Tests `TestImportBadFiles` (Task 24), `TestDxfBadFiles` (Task 22), `TestPhotoRejects` (Task 7).
- Report periods and time zones: custom period over 92 days or `to` before `from` gives the old 400 text; a production day across a shift-time change is 23 or 25 h; Excel date cells are the wall clock of the display zone (WITA, WIB, WIT), not UTC. Vectors `period` (Task 3), `TestExcelDatesWallClock` (Task 3), `TestReportDisplayZone` (Task 19).

---

## Parallel groups

| Wave | Tasks (slot) | Needs |
| --- | --- | --- |
| 0 | 0 (controller) | `feat/phase-4` |
| 1 | 1 (slots 1 and 2), 2 (3), 3 (4), 4 (5) | 0 |
| 2 | 5 (1), 6 (2), 7 (3), 8 (4), 9 (5), 10 (6), 11 (7), 12 (8), 13 (9) | 2, 3, 4 |
| 2g | 14 (controller, parity stack) | 1, wave 2 merged |
| 3 | 15 (1), 16 (2), 17 (3), 18 (4), 19 (5), 20 (6), 21 (7), 22 (8) | 5 (15, 16); 6, 7, 13 (17); 6, 8 (18); 6 (19) |
| 3g | 23 (controller) | wave 3 merged |
| 4 | 24 (1), 25 (2), 26 (3), 27 (4) | 15 (24, 25, 26); 16 (25); 5, 8 (26); 5, 9, 10, 21 (27) |
| 4g | 28 (controller) | wave 4 merged |
| 5 | 29 (controller), then 30, then 31 | all |

Each implementer works in its own worktree from `feat/phase-5`. A separate reviewer reads each task's diff against the old code before it merges. Merge order inside a wave: by task number; after each merge `make gen`, `make openapi`, `go build ./...`.

---

### Task 0: Controller setup (no agent)

- [ ] Add the plan link to `docs/PLAN.md` row 5; commit `docs: phase 5 plan` (done with this plan).
- [ ] Before each wave: brief every implementer with its task text, Global Constraints, Decisions, the shell rules and its slot.

### Task 1: Harness v3 (files, Excel, offline check)

**Files:**
- Modify: `internal/parity/case.go`, `internal/parity/compare.go`, `internal/parity/sidefx.go`, `cmd/parity/main.go`, `parity/README.md`, `tools/parity/README.md`
- Create: `internal/parity/xlsx.go`, `internal/parity/body.go`, tests next to each, `parity/cases/data/README.md`

**Interfaces:**
- Produces (case YAML, documented in `parity/README.md`):
  - request bodies besides `body`: `body_file: <path>` (raw bytes; `Content-Type` from `headers`) and `multipart: {<field>: <path>}` (one file part per field, filename = base name, part `Content-Type` from the extension: `.xlsx` the spreadsheet type, `.dxf` `application/dxf`, else `application/octet-stream`). Paths are relative to `parity/cases/data/`. At most one of `body`, `body_file`, `multipart`. Same fields in `steps`.
  - `Content-Disposition` joins the compared headers.
  - A response whose `Content-Type` is `application/vnd.openxmlformats-officedocument.spreadsheetml.sheet` on both sides is compared with `CompareXLSX(old, new []byte) []Diff` (D-P5-3): diff paths `xlsx.sheets` (names and order) and `xlsx.<sheet>!<cell>` (raw value and type). Other non-JSON bodies keep the byte compare.
  - The Redis capture also subscribes `cmd:worker` (D-P5-6), compared like `cmd:sim`.
  - `go run ./cmd/parity check [--cases dir]`: loads cases, roles, handlers and tables without network, fails on a case that matches no handler, an unknown role, a missing data file, or two body kinds; prints per handler which of 2xx, 401, 403, 400 is present for the cases loaded.
- Consumes: excelize (Task 3 adds it to `go.mod`; if Task 1 merges first it adds the `require` line itself, same version).

- [ ] **Step 1: Failing tests** in `internal/parity`: `TestBodyFileSent` (httptest server sees the exact bytes and the header), `TestMultipartFilePart` (field `file`, filename, part type), `TestCompareXLSXEqualIgnoresStyle` (two workbooks with same values, one bold and wider: 0 diffs), `TestCompareXLSXCellDiff` (`B5` 12 vs "12": one diff `xlsx.Sheet1!B5` naming both types), `TestCompareXLSXSheetOrder`, `TestContentDispositionCompared`, `TestCaptureCmdWorker` (slot A and B Redis; a publish on `cmd:worker` is captured and its receiver count is 1), `TestCheckCommandFindsMissingFile`.
- [ ] **Step 2:** Implement. Read workbooks with excelize `GetRows` is not enough (it formats); iterate `GetCellValue(sheet, cell, excelize.Options{RawCellValue: true})` plus `GetCellType`. Check the excelize API with Context7 before writing.
- [ ] **Step 3: Verify.** `TEST_DATABASE_URL=... TEST_REDIS_URL=... TEST_DATABASE_URL_B=... TEST_REDIS_URL_B=... go test -race -p 1 ./internal/parity/ ./cmd/parity/` (slots 1 and 2); `go run ./cmd/parity check` passes on the Phase 4 cases. Commit `feat(parity): file bodies, xlsx compare, cmd:worker capture, offline check`.

### Task 2: Error codes, message catalogue, data translation

**Files:**
- Modify: `internal/apperr/codes.go`, `internal/apperr/codes_test.go`, `internal/i18n/i18n.go`, `internal/i18n/en.go`, `internal/i18n/i18n_test.go`, `internal/testvec/testvec_test.go`
- Create: `tools/i18n/sync.sh`, `tools/i18n/dump.ts`, `internal/i18n/data/en.json` (generated), `internal/i18n/data.go`, `tools/vectors/cases/i18n-data.ts`, `testdata/vectors/i18n-data.json`

**Interfaces:**
- Produces:
  - `apperr` constants for every custom code thrown in `M:` and `A:server` that is not there yet, with `Status`. From the old code (grep `AppError(` single and multi-line; the list below is the planning grep, the task re-greps and reports any extra): 400 `FLEET_INVALID`, `FLEET_IMPORT_FILE`, `FLEET_IMPORT_INVALID`, `MATERIAL_UNIT_KIND`, `MATERIAL_UNKNOWN`, `MATERIAL_MODEL_UNKNOWN`, `ACCESS_INVALID`, `MASTER_MODEL_UNKNOWN`, `SIGN_TEXT_REQUIRED`, `SIGN_NO_ROAD`, `SIGN_LIMIT_REQUIRED`, `STA_NO_ROAD`, `DXF_EMPTY`, `DXF_TOO_MANY`, `DXF_ROW_INVALID`, `DXF_INVALID`, `ROAD_SAME_ANCHOR`, `ROAD_TOO_SHORT`, `DESTINATION_PARENT`, `DESTINATION_EMPTY`, `DESTINATION_OVERLAP`, `DESTINATION_TOO_FAR`, `DESTINATION_LOCKED`, `GEOFENCE_NODE_TYPE`, `GEOFENCE_NODE_FAR`, `SHIFT_INVALID`; 409 `FLEET_IN_USE`, `FLEET_NAME_TAKEN`, `FLEET_LOADER_IN_USE`, `FLEET_ROUTE_CONFIRM`, `PAYLOAD_LAST`, `MATERIAL_EXISTS`, `MATERIAL_LOCKED`, `MATERIAL_IN_ACTIVE_FLEET`, `MATERIAL_IN_USE`, `REPLACE_NO_FLEET`, `REPLACE_NOT_BREAKDOWN`, `REPLACE_ALREADY`, `REPLACE_NOT_ELIGIBLE`, `REPLACE_RETURN_NOT_READY`, `REPLACE_RETURN_CHANGED` (status to confirm in `M:replacements/replacements.service.ts`), `ACCESS_STALE`, `SITE_PROFILE_ACTIVE`, `SITE_PROFILE_BUSY`, `MASTER_EXISTS`, `MASTER_BUILT_IN`, `MASTER_IN_USE`, `MASTER_STALE`, `UNIT_LOADER_ACTIVE`, `UNIT_IN_SESSION`, `OPERATOR_IN_SESSION`, `NIK_TAKEN`, `ROAD_CODE_EXISTS`, `ROAD_IN_FLEET`, `ROAD_CUTS_OFF`, `ROAD_SITE`, `ROAD_USED`, `ROUTE_ROAD_INACTIVE`, `DESTINATION_EXISTS`, `DESTINATION_DELETE`, `GEOFENCE_STALE`, `GEOFENCE_IN_FLEET`, `GEOFENCE_ROUTE_CONFIRM`, `SHIFT_PLAN_STALE`, `SHIFT_TRANSITION_STARTED`, `SHIFT_NOTHING_SCHEDULED`; 413 `FLEET_IMPORT_TOO_BIG`, `DXF_TOO_BIG`; 422 `NO_ROUTE`, `DESTINATION_NO_ROAD`, `GEOFENCE_NODE_NO_ROUTE`; 503 `WORKER_OFFLINE`. Go names `Code` + MixedCaps of the wire value (`CodeFleetImportTooBig`). If one code is thrown with two statuses, stop and report (Status has one answer per code).
  - `tools/i18n/sync.sh <old repo> [ref=dev] [--check]`: runs `tools/i18n/dump.ts` with Node 24 against `git archive <ref>` of the old repo (same archive and Node guard as `tools/vectors/run.sh`; reuse its helper functions, do not copy them), writes `internal/i18n/data/en.json` = `{"en": {...EN}, "data": {...EN_DATA}, "patterns": [[source, flags, replacement], ...]}` in source key order; `--check` writes nothing and exits 1 on a difference.
  - `i18n.Tr` looks up `en.go` first, then the embedded `en`; the `|context` suffix rule of old `translate` (`/\|[a-z]+$/` stripped from the Indonesian text) holds.
  - `i18n.TranslateData(s string) string` (old `translateData`, no cache needed) and `i18n.TrData(ctx, s string) string` (old `trData`: English locale only). `EN_PATTERNS` compiled once at package init of a read-only table (allowed: lookup table); JS `$1` replacements converted to Go `${1}`. A pattern RE2 cannot compile fails `TestPatternsCompile` and is reported, not skipped.
- [ ] **Step 1: Failing tests:** `TestCustomCodeStatusPhase5` (table of every new code to its status), `TestTrFromCatalogue` (a string only in `en.json`, e.g. `"Produksi & Ritase"` gives `"Production & Trips"`), `TestTrContextSuffix`, `TestGoOnlyEntriesNotShadowed` (every `en.go` key that is also in `en.json` has the same value, else fail with the key), `TestPatternsCompile`, vectors `i18n-data` (every `EN_DATA` key, plus 3 samples per pattern from the old `A:lib/i18n/*.test.ts` and generated text) through `testvec.Run(t, "i18n-data", ...)`.
- [ ] **Step 2:** Implement; run `tools/i18n/sync.sh ../perspective-fms` and `tools/vectors/run.sh ../perspective-fms i18n-data`; delete from `en.go` the entries that `en.json` now carries with the same value.
- [ ] **Step 3: Verify** `go test -race ./internal/apperr/ ./internal/i18n/ ./internal/testvec/`, `tools/i18n/sync.sh ../perspective-fms --check` exits 0, `make check` (slot 3). Commit `feat(api): phase 5 error codes and full message catalogue`.

### Task 3: Excel writer and report period

**Files:**
- Create: `internal/xlsx/xlsx.go`, `internal/xlsx/xlsx_test.go`, `internal/report/period.go`, `internal/report/period_test.go`, `tools/vectors/cases/period.ts`, `testdata/vectors/period.json`
- Modify: `go.mod`, `go.sum` (excelize), `internal/testvec/testvec_test.go`, `.golangci.yml` (`domain-pure` adds `internal/report` only if `period.go` stays IO-free; repository files arrive in Task 6, so do not add it)

**Interfaces:**
- Produces:
  - `xlsx.Column{Header, Key string; Width float64; NumFmt, PlanKey string}` (`Width` 0 = old default `min(40, max(10, len(header)+2))`), `xlsx.Sheet{Name, Note string; Columns []Column; Rows []map[string]any}` (values: `string`, `float64`, `int64`, `bool`, `time.Time`, `nil`), constants `xlsx.FmtInt "#,##0"`, `FmtDec1 "#,##0.0"`, `FmtDec2 "#,##0.00"`, `FmtPct "0.0%"`, `FmtDT "dd mmm yyyy hh:mm"`, `xlsx.Build(ctx context.Context, title, periodLabel, siteName string, sheets []Sheet) ([]byte, error)`: port of `M:reports/excel.ts:27-80` (sheet name cut to 31 UTF-16 units with `jsstr.Slice`, row 1 merged title `"<title>: <sheet>"`, row 2 `i18n.Tr(ctx, "{0}, periode {1}", siteName, periodLabel)`, row 3 note, header row 4 with the old fill and border colours, data from row 5, `i18n.TranslateData` on string values when the locale is English, dates through `WallClock`, `planKey` colouring, autofilter when rows exist, freeze at row 4). `xlsx.WallClock(t time.Time, tz *time.Location) time.Time` (old `wallClock`, zone = display zone). `xlsx.ContentType` = the spreadsheet MIME; `xlsx.Attachment(name string) string` = `attachment; filename="<name>"`.
  - `report.PeriodPreset` values `shift, today, 7d, 30d, mtd, custom`; `report.MaxCustomDays = 92`; `report.PeriodQuery{Period, From, To string}` Huma query struct with the old zod rules and the refine text `"Periode custom maksimal 92 hari, tanggal akhir tidak boleh sebelum tanggal awal"` at path `to` (`Resolve` method, like `tablet.hmValue`); `report.Period{Preset string; From, To time.Time; Label string}`; `report.ResolvePeriod(ctx context.Context, q PeriodQuery, now time.Time, cal shift.Calendar) Period` (port of `M:reports/period.ts:51-...`, labels through `i18n.Tr`/`TrData`, dates through `format`).
- Consumes: Task 2 `i18n.TranslateData`, `TrData`. Task 3 merges after Task 2; until then it builds on Task 2's branch.
- [ ] **Step 1: Failing tests:** port `M:reports/excel.test.ts` one to one (read back with excelize), plus `TestExcelDatesWallClock` (an instant `2026-12-03T00:30:00Z` in WITA is cell value `2026-12-03 08:30` as date serial, in WIB `07:30`), `TestExcelSheetNameCut`, `TestExcelPlanColours`, `TestExcelEnglishTranslatesData`; vectors `period` from `M:reports/period.test.ts` cases plus a generated sweep (every preset, `now` at each hour across 3 days including a shift-time change from the bka schedule fixture, custom ranges 0, 91, 92 days and reversed) via `testvec.Run(t, "period", ...)`.
- [ ] **Step 2:** Implement; check excelize API (`NewFile`, `NewStyle`, `MergeCell`, `SetPanes`, `AutoFilter`, `SetColWidth`) with Context7 first.
- [ ] **Step 3: Verify** `go test -race ./internal/xlsx/ ./internal/report/ ./internal/testvec/`, `make check` (slot 4). Commit `feat(api): excel writer and report period`.

### Task 4: Shared reads and helpers

**Files:**
- Create: `internal/settings/{settings.go,repository.go}`, `internal/weather/{weather.go,repository.go}`, `internal/road/between.go`, `internal/operator/nik.go`, `internal/operator/nik_repository.go`, `internal/master/files.go`, `db/queries/settings.sql`, `db/queries/weather.sql`, `db/queries/operator_nik.sql`, tests next to each
- Modify: `internal/unitops/unitops.go` (add `SendSim`), `tools/sitedata/sync.sh` (copy the master files the old `masterFiles` reads: `data/master/operators.json`, `delay-codes.json`, `quick-messages.json` into `internal/master/data/`)

**Interfaces:**
- Produces:
  - `settings.NewService(pool, rdb)`, `(*Service) EffectiveConfig(ctx) (siteconfig.Config, error)`: old `M:settings/settings.service.ts:18-33` (embedded config of the active profile, `site_setting` overrides through `siteconfig.MergeRules`/`MergeTargets`).
  - `weather.NewService(pool)`, `Spans(ctx, from, to time.Time) ([]Span, error)`, `Rain(ctx, from, to time.Time, unitID *string) (RainTime, error)` (`DB:` `weatherSpans`, `rainTime`; SQL copied).
  - `road.RouteBetween(g *geo.RoadGraph, from, to string) (RouteBetween, bool)` with `RouteBetween{Edges []geo.EdgeRef; NodeIDs []string; LengthM float64; Coordinates [][2]float64}` (port of `M:routes/road-graph.ts:63-76`; `lengthM` and coordinates rounded with `jsmath.Round`, products wrapped in `float64(...)`).
  - `operator.NikTaken(ctx, db dbgen.DBTX, nik string, exceptID *string) (bool, error)` (old `nikTaken` in `M:operators/operators.service.ts`).
  - `master.BuiltIn` (old `masterFiles` sets: unit ids from `siteconfig`, operators, delay codes, quick message codes, from the embedded JSON).
  - `unitops.SendSim(ctx, rdb, cmd any) error` (old `sendSim`, `jsjson.Marshal`, `PUBLISH cmd:sim`).
- [ ] **Step 1: Failing tests:** `TestEffectiveConfigOverrides` (a `site_setting` row changes one rule, others from the base), `TestRainOverlap` (port `DB:` weather tests if any, else spans overlapping the window edges), `TestRouteBetweenSameNode` (null), `TestRouteBetweenLength` (bka nodes from the fixture, length rounded 0.1), `TestNikTakenExcept`, `TestBuiltInSets`, `TestSendSimPayload`.
- [ ] **Step 2:** Implement; `make gen`; run `tools/sitedata/sync.sh ../perspective-fms --check` after the sync. Commit `feat(api): shared reads for settings, weather, routes, nik and master files`.

### Task 5: Dispatch board and orders

**Handlers:** see inventory (6). Old: `R:dispatch/**`, `R:fleets/[id]/[action]/route.ts`, `M:dispatch/dispatch.{controller,service,repository,schema}.ts`.

**Files:**
- Create: `internal/dispatch/{routes.go,handler.go,board_service.go,order_service.go,board_repository.go,schema.go}`, `internal/route/{route.go,repository.go}`, `db/queries/dispatch_board.sql`, `db/queries/route_read.sql`, tests, `parity/cases/dispatch/*.yaml`
- Modify: `cmd/api/routes.go`

**Interfaces:**
- Consumes: `breakdown.Service.OpenForUnit`, `unitops.*`, `road.GraphCache`, `road.RouteBetween` (Task 4), `dispatch.APIService` (Phase 4).
- Produces (used by Tasks 15, 16, 26, 27): `(*dispatch.APIService) CreateOrder(ctx, in CreateOrderInput, actor string) (OrderDTO, error)` (old `createOrder`), `PrepareOrder`, `AnnounceOrder` (old names, same split as `dispatch.service.ts`), `SetFleet(ctx, fleetID string, active bool, actor string, unitIDs []string) error` (old `setFleet`, used by demo), `dispatch.IsUniqueViolation(err error) bool`; `route.FindOne(ctx, id int64) (*Route, error)` (old `M:routes/routes.repository.ts` `findOne`; Task 16 adds the rest of the package).
- [ ] **Step 1: Failing tests:** port `M:dispatch/dispatch.schema.test.ts` one to one; `TestBoardShape` (keys and order from the old service), `TestCreateOrderPublishes` (`evt:ops` `order_created`, `cmd:sim` order, `ui:events` in the old order), `TestCreateOrderNoRoute422`, `TestSuggestionDecision` (accept and reject), `TestFleetActionToggles`, `TestAccessDispatch`.
- [ ] **Step 2:** Implement; `make gen`; register `dispatch.RegisterRoutes(api, ...)` in `routes.go`.
- [ ] **Step 3: Parity cases** `parity/cases/dispatch/`: per handler as Global Constraints; flows: order created then listed; suggestion accept and reject on a suggestion row inserted by `setup_sql`; fleet action on a fleet no other directory reads (or restored in the same case). `tables: [dispatch_order, dispatch_suggestion, fleet, fleet_assignment, audit_log]` as the old service writes. `go run ./cmd/parity check --cases parity/cases/dispatch`.
- [ ] **Step 4: Verify** slot 1 `go test` and `make check`. Commit `feat(dispatch): board, orders, suggestions and fleet actions`.

### Task 6: Report reads (production, fuel, safety, breakdown stats)

**Handlers:** 7 (inventory). Old: `M:reports/reports.{controller,service,repository}.ts` (all except `overviewController` and `reportController`), `M:reports/reports-targets.test.ts`.

**Files:**
- Create: `internal/report/{routes.go,handler.go,service.go,repository.go,schema.go}`, `db/queries/report.sql`, tests, `parity/cases/reports-read/*.yaml`
- Modify: `cmd/api/routes.go`

**Interfaces:**
- Consumes: Task 3 `report.ResolvePeriod`, Task 4 `settings.EffectiveConfig`, `weather.Rain`, `mining` formulas.
- Produces (used by Tasks 17, 18, 19): the whole port of `reports.repository.ts` as `report.Repository` methods with the old names in MixedCaps (`ProductionByFleet`, `CyclesOfUnit`, `FuelByUnit`, `Overspeeds`, ...; list them in the task report), and service methods `Overview(ctx, p Period) (OverviewDTO, error)`, `FleetHourlyReport(ctx, p Period) (...)`, `TargetShifts(...)` exported for Task 19 (port now, routes in Task 19).
- [ ] **Step 1: Failing tests:** port `reports.service.test.ts` and `reports-targets.test.ts` one to one (real Postgres, slot 2), plus `TestProductionShape`, `TestFuelUsesEffectiveConfig`, `TestOverspeedPatch` (writes and publishes as old), `TestCyclesRequiresUnit` (required query: 400 with old text), `TestAccessReports`.
- [ ] **Step 2:** Implement; heavy aggregation stays in SQL as in the old repository.
- [ ] **Step 3: Parity cases** `parity/cases/reports-read/`: each preset at least once over the 7 handlers (`shift`, `today`, `7d`, `custom` valid and over 92 days), overspeed patch on a row inserted by `setup_sql`. `check`.
- [ ] **Step 4: Verify** (slot 2). Commit `feat(report): production, fuel, safety and breakdown stats`.

### Task 7: Operators and attendance

**Handlers:** 8. Old: `M:operators/*`, `M:attendance/*`, `A:lib/master-records.ts:112-125`.

**Files:**
- Create: `internal/operator/{routes.go,handler.go,service.go,profile_repository.go,schema.go}`, `internal/attendance/{routes.go,handler.go,service.go,rows.go,repository.go,schema.go}`, `db/queries/operator_profile.sql`, `db/queries/attendance.sql`, tests, `parity/cases/operators/*.yaml`, `parity/cases/data/photo-ok.png`, `photo-big.jpg`, `photo.gif`
- Modify: `cmd/api/routes.go`

**Interfaces:**
- Consumes: Task 3 `xlsx`, `report.ResolvePeriod`; Task 4 `operator.NikTaken`.
- Produces: `attendance.Rows(...)` (port of `attendance.rows.ts`, pure, used by Task 17 unit tabs) with its exact signature in the report; `operator.Service.PutPhoto(ctx, id string, mime string, body []byte, actor string) error`, `DeletePhoto`.
- [ ] **Step 1: Failing tests:** port `attendance.rows.test.ts` and `attendance.test.ts` one to one; `TestPhotoRejects` (wrong type, over 200 KiB declared and actual, empty: the old texts), `TestPhotoPutThenGet` (bytes, `Content-Type`, `photo_updated_at`), `TestAttendanceExportXLSX` (sheet names and header row from the old service, `Content-Disposition` filename), `TestAccessOperators`.
- [ ] **Step 2:** Implement; photo route uses `RawBody []byte` and `MaxBodyBytes = uploadMaxBytes`.
- [ ] **Step 3: Parity cases** `parity/cases/operators/`: photo put/get/delete on an operator inserted by `setup_sql` (OPR-1030 and OPR-1031 belong to the Phase 4 photo cases), attendance list, operator detail, export (xlsx compare), PATCH with `NIK_TAKEN`. Data files committed (smallest valid PNG, a JPEG over 200 KiB, a GIF). `check`.
- [ ] **Step 4: Verify** (slot 3). Commit `feat(api): operators, photos and attendance`.

### Task 8: Breakdowns (control room)

**Handlers:** 4. Old: `M:breakdowns/*` (4 test files), `R:breakdowns/**` except `stats`.

**Files:**
- Create: `internal/breakdown/{routes.go,handler.go,board_service.go,board_repository.go,schema.go}`, `db/queries/breakdown_board.sql`, tests, `parity/cases/breakdowns/*.yaml`
- Modify: `internal/breakdown/api_service.go` (resolve path), `internal/alert/` (one exported service function the old `breakdowns.service.ts` calls from `alerts.repository`: add it in `internal/alert/api.go` + `api_repository.go`, SQL copied), `cmd/api/routes.go`

**Interfaces:**
- Consumes: `tablet.Service.EndSessionsAfterRepair` injected as `func(ctx, unitID string, at time.Time, actor string) (bool, error)` into `breakdown.NewService` options (tablet imports breakdown, so no import back), wired in `routes.go`.
- Produces (used by Tasks 18, 26): `(*breakdown.Service) List(ctx, f ListFilter) ([]BreakdownDTO, error)`, `Update(ctx, id int64, in UpdateInput, actor string) (BreakdownDTO, error)`, `Suggestion(ctx, id int64) (SuggestionDTO, error)`, `OpenRepo`-free helpers the old `alerts.service.ts` and `replacements.service.ts` call (`breakdowns.repository` functions they import: export as service methods with the old names).
- [ ] **Step 1: Failing tests:** port `breakdown-category.test.ts`, `breakdown-eta.test.ts`, `breakdown-hm.test.ts`, `breakdown-race.test.ts` one to one; `TestResolveEndsTabletSessions` (fake injected function called once with the old arguments), `TestCreateFromControlRoom` (201, publishes), `TestAccessBreakdowns`.
- [ ] **Step 2:** Implement; remove the Phase 5 comment in `api_service.go`.
- [ ] **Step 3: Parity cases** `parity/cases/breakdowns/`: create on a unit no other directory uses (EX or support unit from the seed, name it in a comment), stage updates through resolve, suggestion, list filters, 409 open breakdown exists. `tables: [breakdown, alert, alert_activity, operator_session, audit_log]`. `check`.
- [ ] **Step 4: Verify** (slot 4). Commit `feat(breakdown): control room list, create, update and suggestion`.

### Task 9: Chat (control room) and broadcast

**Handlers:** 5. Old: `M:chat/*` (controller parts not used by the tablet), `R:conversations/**`, `R:broadcast/route.ts`.

**Files:**
- Create: `internal/chat/{routes.go,handler.go,control_service.go,control_repository.go}`, `db/queries/chat_control.sql`, tests, `parity/cases/chat/*.yaml`
- Modify: `internal/chat/schema.go` (control room message body), `cmd/api/routes.go`

**Interfaces:**
- Produces (used by Task 27): `(*chat.Service) SendFromControl(ctx, convID string, in SendInput, actor string) (MessageDTO, error)`, `Broadcast(ctx, in BroadcastInput, actor string) (BroadcastDTO, error)`, `Conversations(ctx, user auth.ControlUser) ([]ConversationDTO, error)`.
- [ ] **Step 1: Failing tests:** remaining cases of `chat.repository.test.ts` (control side), `TestBroadcastFleetAndAll` (targets and publishes as old), `TestReadMarksForControl`, `TestConversationsOrder`, `TestAccessChat`.
- [ ] **Step 2:** Implement.
- [ ] **Step 3: Parity cases** `parity/cases/chat/`: list, messages, send with and without `clientId`, read, broadcast to all and to one fleet, 400 empty and too long. `tables: [conversation, message, message_read, audit_log]` (names as in the schema). `check`.
- [ ] **Step 4: Verify** (slot 5). Commit `feat(chat): control room conversations and broadcast`.

### Task 10: Settings, site profile, map layout, weather

**Handlers:** 7. Old: `M:settings/*`, `M:site-profile/*` (incl. `site-profile.controller.test.ts`), `M:weather/*` (incl. `weather.controller.test.ts`).

**Files:**
- Create: `internal/settings/{routes.go,handler.go,service.go,schema.go}`, `internal/siteprofile/{routes.go,handler.go,service.go,repository.go}`, `internal/weather/{routes.go,handler.go,service.go}`, `db/queries/settings_write.sql`, `db/queries/siteprofile.sql`, tests, `parity/cases/settings/*.yaml`
- Modify: `cmd/api/routes.go`, `internal/sitestate` only if the display-zone cache needs an `Invalidate()` the old `invalidateDisplayTimeZone` maps to (one method, named in the report)

**Interfaces:**
- Produces (used by Task 27): `(*weather.Service) SetWeather(ctx, condition string, actor string) error` (old `setWeather`: `cmd:sim weather`, then `evt:ops weather_changed`), `State(ctx)`.
- [ ] **Step 1: Failing tests:** port `settings.service.test.ts`, `site-profile.controller.test.ts`, `weather.controller.test.ts` one to one; `TestSaveSettingsPublishes` (`rules_changed`, `site_changed` rules, and timezone only when changed), `TestSiteProfileWorkerOffline` (no subscriber: 503, job key restored), `TestSiteProfileBusy`, `TestMapLayoutPublic` (no session needed, like `handlers.yaml`), `TestAccessSettings`.
- [ ] **Step 2:** Implement. `GET /api/map/layout` registers without auth middleware but below `sitestate.Middleware`.
- [ ] **Step 3: Parity cases** `parity/cases/settings/`: settings get and save (restore the old values in a second step), site profile get, switch (D-P5-6) then busy, active-profile 409, weather get and set. `redis_keys: [site_profile:job]`. `check`.
- [ ] **Step 4: Verify** (slot 6). Commit `feat(api): settings, site profile, map layout and weather`.

### Task 11: Shifts

**Handlers:** 5. Old: `M:shifts/*` (incl. `shifts.service.test.ts`), `R:site/shift-schedule/route.ts`.

**Files:**
- Create: `internal/shiftplan/{routes.go,handler.go,service.go,repository.go,schema.go}`, `db/queries/shiftplan.sql`, tests, `parity/cases/shifts/*.yaml`
- Modify: `cmd/api/routes.go`

**Interfaces:**
- Consumes: `sitectx.ShiftSchedule` loader, `shift` package, `sitestate.Provider`.
- Produces: nothing used by later tasks. Closes two `docs/TODO.md` items: `shift.Plan.Field` `""` is sent as `null`, and `-infinity` `effective_from` is sent the way the old endpoint sends it (check the old controller; record in the report).
- [ ] **Step 1: Failing tests:** port `shifts.service.test.ts` one to one; `TestSaveBumpsScheduleVersion` (`INCR shift:schedule:version`, `SET shift:schedule` with the old wire JSON), `TestUpdateStalePlan` (`SHIFT_PLAN_STALE`), `TestCancelNothingScheduled`, `TestPlanFieldEmptyIsNull`, `TestAccessShifts`.
- [ ] **Step 2:** Implement.
- [ ] **Step 3: Parity cases** `parity/cases/shifts/`: get, preview, save a future plan, delete it again (state restored for the next directories), stale save, transition started (clock set with `redis_setup`). `tables: [shift_schedule, audit_log]`, `redis_keys: [shift:schedule, shift:schedule:version]`. `check`.
- [ ] **Step 4: Verify** (slot 7). Commit `feat(api): shift schedule plans`.

### Task 12: Materials

**Handlers:** 4. Old: `M:materials/*` (incl. `materials.service.test.ts`).

**Files:**
- Create: `internal/material/{routes.go,handler.go,admin_service.go,admin_repository.go,schema.go}`, `db/queries/material_admin.sql`, tests, `parity/cases/materials/*.yaml`
- Modify: `cmd/api/routes.go`

**Interfaces:** none used later.
- [ ] **Step 1: Failing tests:** port `materials.service.test.ts` one to one; `TestMaterialDeleteInActiveFleet`, `TestAccessMaterials`.
- [ ] **Step 2:** Implement (publishes as old, e.g. `site_changed`).
- [ ] **Step 3: Parity cases** `parity/cases/materials/`: list (replaces the sample `materials-list`), create, patch, delete a material made in the same case, every 409 reachable. `check`.
- [ ] **Step 4: Verify** (slot 8). Commit `feat(material): material admin`.

### Task 13: Master data

**Handlers:** 16. Old: `M:master/*` (incl. `master.service.test.ts`), `A:lib/master-records.ts`.

**Files:**
- Create: `internal/master/{routes.go,handler.go,admin_service.go,admin_repository.go,schema.go,records.go}`, `db/queries/master_admin.sql`, tests, `parity/cases/master/*.yaml`
- Modify: `cmd/api/routes.go`

**Interfaces:**
- Consumes: Task 4 `master.BuiltIn`, `operator.NikTaken`.
- Produces (used by Task 17): `(*master.Service) DelayCodes(ctx) ([]DelayCode, error)`, `Operators(ctx) ([]OperatorRow, error)` (old `master.repository` `delayCodes`, `operators`).
- [ ] **Step 1: Failing tests:** port `master.service.test.ts` one to one; `TestUpdateStaleMaster` (`MASTER_STALE`), `TestDeleteBuiltIn` (`MASTER_BUILT_IN`), `TestDeleteInUse`, `TestUnitInSession`, `TestAccessMaster`.
- [ ] **Step 2:** Implement the one generic service the old code has (kinds unit, operator, delay, quick), not four copies.
- [ ] **Step 3: Parity cases** `parity/cases/master/`: per kind list, create, patch, stale patch, delete own record, delete built-in, delete in use; overview. Records made by the case (codes `PX*`, ids `PARITY-*`). Replaces the sample `master-delay-codes-list` and `master-quick-messages-list`. `check`.
- [ ] **Step 4: Verify** (slot 9). Commit `feat(master): master data admin`.

### Task 14: Wave 2 gate (controller)

- [ ] **Step 1:** Merge Tasks 5 to 13 in order; after each `make gen`, `make openapi`, `go build ./...`; one commit per merge.
- [ ] **Step 2:** Validate the new case directories old against a second old container (`tools/parity/README.md`); 0 diffs.
- [ ] **Step 3:** `make parity PARITY_GATE='* /api/dispatch/board,* /api/dispatch/orders,* /api/dispatch/preview,* /api/dispatch/suggestions/*,POST /api/fleets/{id}/{action},* /api/production*,* /api/fuel*,* /api/safety*,GET /api/breakdowns/stats,* /api/operators*,* /api/attendance*,GET /api/breakdowns,POST /api/breakdowns,* /api/breakdowns/{id}*,* /api/conversations*,POST /api/broadcast,* /api/settings*,GET /api/map/layout,* /api/weather,* /api/shifts*,GET /api/site/shift-schedule,* /api/materials*,* /api/master/*'` plus the Phase 4 globs. Send each diff to the owning task's implementer; rerun until `Lulus`. `make check` green. Record the gate line in the task log for Task 30.

### Task 15: Fleets

**Handlers:** 6. Old: `M:fleets/fleets.{controller,service,repository,schema}.ts` (not `fleet-import.ts`), `fleets.service.test.ts`.

**Files:**
- Create: `internal/fleet/{routes.go,handler.go,service.go,repository.go,schema.go}`, `db/queries/fleet.sql`, tests, `parity/cases/fleets/*.yaml`
- Modify: `cmd/api/routes.go`

**Interfaces:**
- Consumes: Task 5 `dispatch.APIService.CreateOrder`, `dispatch.IsUniqueViolation`; Task 4 `road.RouteBetween`; `road.GraphCache`.
- Produces (used by Tasks 24, 25, 26): `(*fleet.Service) ActiveFleetsAtArea(ctx, areaID string) ([]FleetAtArea, error)`, `RefreshFleetRoutes(ctx, tx pgx.Tx, ids []string, actor string) error`, `ReplaceFleetLoader(...)`, `ReturnFleetLoader(...)`, `ImportContext(ctx) (ImportCtx, error)` and `CreateMany(ctx, items []ImportItem, actor string) (...)` for the import (old names; exact signatures in the report).
- [ ] **Step 1: Failing tests:** port `fleets.service.test.ts` one to one (cases not about import), plus `TestFleetNameTaken`, `TestRouteConfirm409`, `TestDeleteInUse`, `TestAccessFleets`.
- [ ] **Step 2:** Implement.
- [ ] **Step 3: Parity cases** `parity/cases/fleets/`: list, setting, preview, create a new fleet, patch it (route change needing confirm, then confirmed), delete it. `tables: [fleet, fleet_assignment, dispatch_order, audit_log]`. `check`.
- [ ] **Step 4: Verify** (slot 1). Commit `feat(fleet): fleet setting and edits`.

### Task 16: Custom routes

**Handlers:** 5. Old: `M:routes/routes.{controller,service,repository,schema}.ts`.

**Files:**
- Create: `internal/route/{routes.go,handler.go,service.go,schema.go}`, `db/queries/route.sql` (move `FindOne` there if Task 5 put it in `route_read.sql`), tests, `parity/cases/routes/*.yaml`
- Modify: `internal/route/repository.go`, `cmd/api/routes.go`

**Interfaces:**
- Consumes: Task 5 `CreateOrder` (send route), `road.GraphCache`.
- [ ] **Step 1: Failing tests:** `TestRoutePreviewNoRoute` (`NO_ROUTE` 422), `TestRouteSendCreatesOrder`, `TestRouteRoadInactive`, `TestEditResetsRoadGraph` (only if the old routes service resets; otherwise state so), `TestAccessRoutes`.
- [ ] **Step 2:** Implement.
- [ ] **Step 3: Parity cases** `parity/cases/routes/`: list, preview ok and 422, create, send to a unit no other directory uses, delete. `check`.
- [ ] **Step 4: Verify** (slot 2). Commit `feat(route): custom routes`.

### Task 17: Units and trail

**Handlers:** 11. Old: `M:units/*` (`units.controller.ts`, `units.service.ts`, `live.service.ts`, `unit-tabs.*`, `history.*`, `unit-period.ts`, `units-export.ts` and their 5 test files), `M:site/*` (`trail.*`).

**Files:**
- Create: `internal/unit/{routes.go,handler.go,service.go,tabs_service.go,history_service.go,export.go,period.go,repository.go,tabs_repository.go,history_repository.go,schema.go}`, `internal/trail/{routes.go,handler.go,service.go,repository.go}`, `db/queries/unit*.sql`, `db/queries/trail.sql`, `tools/vectors/cases/unit-period.ts`, `testdata/vectors/unit-period.json`, tests, `parity/cases/units/*.yaml`
- Modify: `cmd/api/routes.go`, `internal/testvec/testvec_test.go`

**Interfaces:**
- Consumes: Task 6 `report.Repository`, Task 7 `attendance.Rows`, Task 13 `master.Service.DelayCodes`/`Operators`, Task 4 `weather.Rain`, Task 3 `xlsx`, `report.ResolvePeriod`, `internal/live` snapshot readers.
- [ ] **Step 1: Failing tests:** port `units.test.ts`, `unit-tabs.test.ts`, `history.test.ts`, `units-export.test.ts`, `trail.test.ts` one to one; vectors `unit-period` from `unit-period.test.ts` plus a preset sweep; `TestUnitNotFound` (old message), `TestAccessUnits`.
- [ ] **Step 2:** Implement.
- [ ] **Step 3: Parity cases** `parity/cases/units/`: every handler for one hauler, one loader, one support unit and one unknown id, each unit period, export (xlsx compare), trail with and without filters. Replaces the samples `units-list`, `unit-detail-found`, `unit-detail-not-found`. `check`.
- [ ] **Step 4: Verify** (slot 3). Commit `feat(unit): unit list, detail tabs, history, export and trail`.

### Task 18: Alerts and corrective actions

**Handlers:** 6. Old: `M:alerts/*`, `M:corrective-actions/*` (2 test files).

**Files:**
- Create: `internal/alert/{routes.go,handler.go,service.go,list_repository.go,schema.go}`, `internal/corrective/{routes.go,handler.go,service.go,repository.go,schema.go}`, `db/queries/alert_list.sql`, `db/queries/corrective.sql`, tests, `parity/cases/alerts/*.yaml`
- Modify: `cmd/api/routes.go`

**Interfaces:**
- Consumes: Task 8 breakdown service methods, Task 6 `report.Repository`, Task 3 period, `access.AlertVisibleTo`, `access.SeesAllAlerts`.
- [ ] **Step 1: Failing tests:** port `corrective-actions.repository.test.ts`, `corrective-actions.service.test.ts` one to one; `TestAlertActionAckResolve` (each `{action}` value, publishes `alert_updated` and ops as old), `TestAlertListRoleFilter` (safety vs dispatcher), `TestAlertUnknownAction` (old 400 or 404), `TestAccessAlerts`.
- [ ] **Step 2:** Implement.
- [ ] **Step 3: Parity cases** `parity/cases/alerts/`: list per role (replaces sample `alerts-list`), detail found and not found, every action on alerts inserted by `setup_sql`, corrective action create, list, patch. `tables: [alert, alert_activity, corrective_action, audit_log]`. `check`.
- [ ] **Step 4: Verify** (slot 4). Commit `feat(alert): alerts and corrective actions`.

### Task 19: Report overview and Excel reports

**Handlers:** 2. Old: `M:reports/reports.controller.ts:22-25` and `:58-372` (`reportController` and its sheet builders), `reports.service.ts` `overview`, `fleetHourlyReport`.

**Files:**
- Create: `internal/report/{excel_handler.go,excel_sheets.go}`, tests, `parity/cases/reports-excel/*.yaml`
- Modify: `internal/report/routes.go`, `internal/report/handler.go`

**Interfaces:**
- Consumes: Tasks 3 and 6.
- [ ] **Step 1: Failing tests:** `TestAccessReportsExcel`, `TestReportTypes` (every `{type}` value the old controller accepts gives its sheet list and filename; an unknown type gives the old error), `TestReportDisplayZone` (WIB setting moves date cells one hour), `TestOverviewShape`.
- [ ] **Step 2:** Implement one sheet builder per old builder, same column keys, headers, formats and `planKey`.
- [ ] **Step 3: Parity cases** `parity/cases/reports-excel/`: overview per preset, each report type for `today` and one `custom` range, English locale once (`Cookie: fms_lang=en`). `check`.
- [ ] **Step 4: Verify** (slot 5). Commit `feat(report): overview and excel reports`.

### Task 20: Access and activity

**Handlers:** 4. Old: `M:access/*` (incl. `access.service.test.ts`), `M:activity/*` (incl. `activity.service.test.ts`).

**Files:**
- Create: `internal/accessadmin/{routes.go,handler.go,service.go,repository.go,schema.go}`, `internal/activity/{routes.go,handler.go,service.go,repository.go,schema.go}`, `db/queries/accessadmin.sql`, `db/queries/activity.sql`, tests, `parity/cases/access/*.yaml`
- Modify: `cmd/api/routes.go`

**Interfaces:**
- Consumes: `auth.Store.Access().Invalidate()`, Task 3 `xlsx`, period.
- [ ] **Step 1: Failing tests:** port `access.service.test.ts`, `activity.service.test.ts` one to one; `TestSaveAccessBumpsVersion` (`INCR access:version`, `site_changed` access, cache invalidated), `TestUpdateStaleAccess` (`ACCESS_STALE`), `TestActivityXLSX`, `TestAccessAccessAdmin`.
- [ ] **Step 2:** Implement.
- [ ] **Step 3: Parity cases** `parity/cases/access/`: get (replaces sample `access-list-forbidden`), save and restore, stale, invalid, history, activity JSON with filters and `format=xlsx`. `tables: [role_access, audit_log]` (schema names). `check`.
- [ ] **Step 4: Verify** (slot 6). Commit `feat(api): access admin and activity log`.

### Task 21: Site editor: roads and road points

**Handlers:** 8. Old: `M:roads/roads.{controller,service,repository,schema}.ts`, `road-points.*` (incl. `roads.service.test.ts`, `road-points.test.ts`).

**Files:**
- Create: `internal/road/{editor_routes.go,editor_handler.go,editor_service.go,editor_repository.go,points_service.go,points_repository.go,editor_schema.go}`, `db/queries/road_editor.sql`, tests, `parity/cases/roads/*.yaml`
- Modify: `cmd/api/routes.go` (`road.RegisterEditorRoutes(api, ..., d.roads)`)

**Interfaces:**
- Produces (used by Task 27): `(*road.EditorService) ...` methods the old demo reset calls (name them in the report).
- [ ] **Step 1: Failing tests:** port `roads.service.test.ts`, `road-points.test.ts` one to one; `TestEditResetsRoadGraph` (a cached graph is rebuilt after a write), `TestRoadCutsOff`, `TestAccessRoadEditor`.
- [ ] **Step 2:** Implement.
- [ ] **Step 3: Parity cases** `parity/cases/roads/`: list, create road between two new points, patch, delete it, 409s reachable on seeded roads without changing them. `tables: [road_segment, road_node, audit_log]` (schema names). `check`.
- [ ] **Step 4: Verify** (slot 7). Commit `feat(road): site editor roads and points`.

### Task 22: Site editor: road signs and DXF import

**Handlers:** 5. Old: `M:roads/road-signs.*`, `dxf-import.*` (3 test files, fixture `__fixtures__/mini.dxf`), `roads.controller.ts:77-110`.

**Files:**
- Create: `internal/road/{signs_routes.go,signs_handler.go,signs_service.go,signs_repository.go,signs_schema.go,dxf.go}`, `tools/vectors/cases/dxf.ts`, `testdata/vectors/dxf.json`, `db/queries/road_signs.sql`, tests, `parity/cases/road-signs/*.yaml`, `parity/cases/data/mini.dxf` (copied from the old fixture), `data/dxf-too-many.dxf`, `data/not-a-dxf.dxf`
- Modify: `cmd/api/routes.go`, `internal/testvec/testvec_test.go`

**Interfaces:**
- Produces: `road.ParseDxf(text string) (DxfResult, error)` with `DxfResult{Candidates []DxfCandidate; Skipped int}`, `DxfCandidate{Kind string; Block *string; X, Y float64; Text *string}` (D-P5-4).
- [ ] **Step 1: Failing tests:** port `road-signs.test.ts`, `dxf-import.test.ts`, `dxf-import.service.test.ts` one to one; vectors `dxf` (old `parseDxf` over `mini.dxf` and generated files: MTEXT codes, text exactly 10 m away, unknown entities, 501 candidates); `TestDxfBadFiles`, `TestAccessRoadSigns`.
- [ ] **Step 2:** Implement the reader (group code / value pairs, ENTITIES section only).
- [ ] **Step 3: Parity cases** `parity/cases/road-signs/`: sign create, patch, delete own sign; import preview with each data file; import of the preview rows. `check`.
- [ ] **Step 4: Verify** (slot 8). Commit `feat(road): road signs and dxf import`.

### Task 23: Wave 3 gate (controller)

- [ ] Same steps as Task 14 for Tasks 15 to 22, gate globs `GET /api/fleets,POST /api/fleets,* /api/fleets/setting,* /api/fleets/preview,PATCH /api/fleets/{id},DELETE /api/fleets/{id},* /api/site/routes*,* /api/units*,GET /api/site/trail,* /api/alerts*,* /api/corrective-actions*,* /api/reports/*,* /api/access*,GET /api/activity,* /api/site/roads*,* /api/site/road-points*,* /api/site/road-signs*` plus every glob of Task 14 and Phase 4 (regressions).

### Task 24: Fleet import

**Handlers:** 3. Old: `M:fleets/fleet-import.ts`, `fleet-import.test.ts`, `fleets.controller.ts:16-46`.

**Files:**
- Create: `internal/fleet/{import.go,import_handler.go}`, tests, `internal/fleet/testdata/*.xlsx` (written by `TestWriteImportFixtures` under `-update`), `parity/cases/fleet-import/*.yaml`, `parity/cases/data/fleet-import-*.xlsx` (same files)
- Modify: `internal/fleet/routes.go`

**Interfaces:**
- Consumes: Task 15 import helpers, Task 3 `xlsx` (template), excelize reader.
- [ ] **Step 1: Failing tests:** port `fleet-import.test.ts` one to one (workbooks built in the test like the old one builds them), `TestImportBadFiles` (Review Focus list), `TestTemplateXLSX` (sheets, header row, note text with `IMPORT_MAX_ROWS` 50), `TestAccessFleetImport`.
- [ ] **Step 2:** Implement.
- [ ] **Step 3: Parity cases** `parity/cases/fleet-import/`: template, preview with ok, invalid rows, 51 rows, not-a-zip, over 2 MiB, missing field; import of the ok rows (new fleet names). `check`.
- [ ] **Step 4: Verify** (slot 1). Commit `feat(fleet): excel fleet import`.

### Task 25: Site editor: geofences

**Handlers:** 5. Old: `M:geofences/*` (incl. `geofences.service.test.ts`).

**Files:**
- Create: `internal/geofence/{editor_routes.go,editor_handler.go,editor_service.go,editor_repository.go,editor_schema.go}`, `db/queries/geofence_editor.sql`, tests, `parity/cases/geofences/*.yaml`
- Modify: `cmd/api/routes.go`

**Interfaces:**
- Consumes: Task 15 `ActiveFleetsAtArea`, `RefreshFleetRoutes`; `road.GraphCache`.
- [ ] **Step 1: Failing tests:** port `geofences.service.test.ts` one to one; `TestUpdateStaleGeofence`, `TestEditResetsRoadGraph`, `TestDestinationErrors` (each `DESTINATION_*` code), `TestAccessGeofences`.
- [ ] **Step 2:** Implement.
- [ ] **Step 3: Parity cases** `parity/cases/geofences/`: list, create area, patch, stale patch, destination on own area, delete; 409 in fleet on a seeded area without changing it. `check`.
- [ ] **Step 4: Verify** (slot 2). Commit `feat(geofence): site editor geofences and destinations`.

### Task 26: Loader replacements

**Handlers:** 3. Old: `M:replacements/*` (incl. `replacements.service.test.ts`).

**Files:**
- Create: `internal/replacement/{routes.go,handler.go,service.go,repository.go,schema.go}`, `db/queries/replacement.sql`, tests, `parity/cases/replacements/*.yaml`
- Modify: `cmd/api/routes.go`

**Interfaces:**
- Consumes: Task 5 `PrepareOrder`, `AnnounceOrder`, dispatch insert (through a dispatch service method, not its repository), Task 15 `ReplaceFleetLoader`, `ReturnFleetLoader`, Task 8 breakdown methods, `road.RouteBetween`.
- [ ] **Step 1: Failing tests:** port `replacements.service.test.ts` one to one; `TestUpdateStaleReturn` (`REPLACE_RETURN_CHANGED`), `TestAccessReplacements`.
- [ ] **Step 2:** Implement.
- [ ] **Step 3: Parity cases** `parity/cases/replacements/`: candidates for a loader in breakdown (made by `setup_sql`), replace, return not ready, return, each 409. `check`.
- [ ] **Step 4: Verify** (slot 3). Commit `feat(dispatch): loader replacements`.

### Task 27: Demo panel

**Handlers:** 5. Old: `M:demo/*` (incl. `demo.controller.test.ts`, `demo.service.test.ts`).

**Files:**
- Create: `internal/demo/{routes.go,handler.go,service.go,repository.go,scenarios.go}`, `db/queries/demo.sql`, tests, `parity/cases/zz-demo/*.yaml`
- Modify: `internal/platform/config/config.go` (`DemoPanelEnabled`, env `DEMO_PANEL_ENABLED`, exact `true`/`false` like `COOKIE_SECURE`), `.env.example`, `tools/parity/stack.sh` (new api gets `DEMO_PANEL_ENABLED=true`), `cmd/api/routes.go`

**Interfaces:**
- Consumes: Task 5 `SetFleet`, Task 9 chat service, Task 10 `weather.SetWeather`, Task 21 road editor methods, `road.GraphCache.Reset`, `unitops.SendSim`, `realtime.PublishOps`.
- [ ] **Step 1: Failing tests:** port `demo.controller.test.ts`, `demo.service.test.ts` one to one; `TestDemoDisabled404` (old `Errors.notFound('Demo Panel')` text), `TestResetPublishOrder` (`cmd:sim reset`, `demo_reset`, `order_updated` in the old order), `TestAccessDemo`.
- [ ] **Step 2:** Implement.
- [ ] **Step 3: Parity cases** `parity/cases/zz-demo/` (D-P5-7): scenarios, each scenario run, speed (pause, resume, speed), weather, reset last. `tables:` as the old reset writes. `check`.
- [ ] **Step 4: Verify** (slot 4). Commit `feat(demo): demo panel`.

### Task 28: Wave 4 gate (controller)

- [ ] Same steps as Task 14 for Tasks 24 to 27, globs `* /api/fleets/import*,* /api/site/geofences*,* /api/dispatch/replace*,* /api/demo/*` plus all earlier globs.

### Task 29: Phase gate (controller)

- [ ] **Step 1:** `make parity PARITY_GATE='* /api/*'` from a fresh `parity-reset`, twice. Expected: gate `Lulus`, 150 of 150 handlers; plain `make parity` exits 0 because the 8 sample cases now pass (closes Q-P4-5 as "hilang sendiri"). Any remaining diff is fixed in Go (default) or becomes an allow entry with a reason marked "needs Abel".
- [ ] **Step 2:** `make openapi`, `make openapi-check`, `make check`, `GOARCH=amd64 go test ./internal/report/ ./internal/xlsx/`; save outputs for Task 30. Commit `test(parity): phase 5 gate`.

### Task 30: Docs

**Files:**
- Modify: `docs/PLAN.md` (row 5 status), `docs/PROGRESS.md` (gate evidence, case and handler counts, wave log), `docs/TODO.md` (close: `shift.Plan.Field`, `-infinity`, `RequireAccess` first use, Q-P4-5 exit code, the 8 sample cases; add what is left), `docs/QUESTIONS.md` (D-P5-1..9, old bugs copied by each task, open questions below), `CLAUDE.md` (packages table "API (Phase 5)": `report`, `xlsx`, `settings`, `siteprofile`, `weather`, `shiftplan`, `fleet`, `route`, `unit`, `trail`, `corrective`, `accessadmin`, `activity`, `replacement`, `demo`, `attendance`; harness v3 fields; `tools/i18n/sync.sh`; `DEMO_PANEL_ENABLED`; make targets), `README.md`, `parity/README.md`, `tools/parity/README.md`
- [ ] **Step 1:** Run the `docs-sweep` agent with the changed file list; apply its findings.
- [ ] **Step 2:** Commit `docs: phase 5 gate`.

### Task 31: Final review

- [ ] Whole-branch review by a fresh reviewer against the old code (not the summaries), focused on the Review Focus list and on cross-domain calls going through services. Blockers fixed and re-reviewed. Push and PR wait for Abel.

## Phase gate

`make parity PARITY_GATE='* /api/*'` passes (150 of 150 handlers covered and passing, allow entries listed with reasons), `make check` green, `docs/api/openapi.json` committed and `make openapi-check` clean, the whole-branch review finds no blocker.

## Open questions (Task 30 copies them into `docs/QUESTIONS.md`; work proceeds on the default)

- Q-P5-1: The date for Phase 5 is still open (Q-P4-3). 31 tasks in 4 waves plus gates. Default: no date promised until Abel sets one.
- Q-P5-2: The demo panel ships in `fms-be` behind `DEMO_PANEL_ENABLED` (default `false`), like the old app. Default: port it (it is one of the 150 handlers); keep it off on a client server.
- Q-P5-3: Excel parity compares values, not styles (D-P5-3). Default: values only; styles are pinned by unit tests.
