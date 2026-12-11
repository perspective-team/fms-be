---
name: parity
description: Prove an fms-be endpoint or worker change behaves exactly like the old perspective-fms backend. Use after adding or changing a handler, DTO, error code, SQL behind an endpoint, a Redis publish, or worker output, and when someone says "cek parity", "parity gagal", or adds parity cases or allow entries.
---

# Parity

Full formats: `parity/README.md` and `.claude/rules/parity.md`. Old backend repo: `../perspective-fms` (read only, never changed from here).

## Endpoint (api)

1. Case exists? Search `parity/cases/` for the path. No case: add one `.yaml` per README "Menambah case". Every request must match exactly one handler of `parity/handlers.yaml`.
2. Offline check, no stack needed: `go run ./cmd/parity check`.
3. Stack (once per session): `make infra`, `make parity-build-old` (only when the old repo changed), `make parity-up`.
4. Compare: `make parity`. Only the changed handlers: `make parity PARITY_GATE='GET /api/units,POST /api/units'`.
5. Read `parity/out/report.md`. A difference is either a bug to fix, or an intended difference: then add a per-field entry to `parity/allow.yaml` with `reason` (and `source` / `channel` for redis and table effects). Intended differences need Abel's OK: make a `question` issue with skill `catat` and link it in the reason.
6. `make parity-down` when finished.

Never compare against the demo on :3200 for a done claim: only the isolated stack (:3291 old, :3292 new).

## Worker

1. Quick gate (what CI runs, about 4 min): the two commands of job `worker-replay` in `.github/workflows/ci.yml` (Go side over the first 2 h of bka, diff against `testdata/replay/golden/`).
2. Full shift: `make replay-up`, then `make replay` (needs the old repo and Node 24; about 2 h per side; `UNTIL=` stops early). Report: `parity/out/replay/report.md`.
3. Intended differences go in `parity/worker-allow.yaml`, each with a reason and Abel's approval (issue link).

Report: cases run, differences found, allow entries added (with reason). Quote the command output, never a guess.
