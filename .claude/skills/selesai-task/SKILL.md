---
name: selesai-task
description: Finish a task in fms-be. Tests the changed packages, updates docs, reviews big PRs, then opens the PR with "Closes #n". Run only when the user types /selesai-task.
disable-model-invocation: true
---

# Selesai task

Every result below comes from a command you ran now. Not run means "belum dites" plus the reason.

## 1. Lihat apa yang berubah

- `git fetch origin`, then `git diff --stat origin/main...HEAD` and `git status --short`.
- Issue number: from the branch name (`fix/12-...`) or ask.
- Uncommitted changes: commit them first (conventional commit, English).

## 2. Tes (only what changed; CI runs the full suite)

Run, in this order, and stop at the first failure to fix it:

1. `make fmt-check` and `make lint`.
2. Changed Go packages: `TEST_DATABASE_URL=... TEST_REDIS_URL=... go test -race -p 1 ./internal/<pkg>/... ./cmd/<x>/...` (each changed package; values from `make test-env N=<n>`, needs `make infra`). Without those two values the DB and Redis tests skip silently and the package still says `ok`: that counts as "belum dites", not "lulus".
3. Touched `db/` or `sqlc.yaml`: `make gen-check`.
4. Touched routes, DTOs or error codes: `make openapi-check`.
5. Touched float math: `make fma-check`.
6. Touched a handler or the worker: skill `parity` (offline `go run ./cmd/parity check` at least; worker: the `worker-replay` gate).

Never weaken, skip or delete an existing test to get green. If a test pins behaviour you changed on purpose, change it and name it in the PR.

## 3. Docs

- Grep the tracked `.md` files and `.claude/` for every name you changed (function, route, env var, make target, error code) and fix what became wrong.
- Learned a rule the team needs? Add it to the matching `.claude/rules/` file.
- New library? Log it in `docs/PROGRESS.md` (section "Pustaka tambahan").
- Phase finished? Update its summary in `docs/PROGRESS.md`.

## 4. Review (big PRs only)

Big = more than 400 changed lines, or more than 10 files, or any migration, worker or auth change. Small PRs skip this step.

1. Save the diff: `git diff origin/main...HEAD > <mktemp -d folder>/pr.diff`.
2. Start one Agent with `model: sonnet`. Give it only the path of that diff file and this brief: "Read only this diff. Report: (a) tests that were deleted, skipped, or made weaker (looser asserts, removed cases, bigger tolerances, t.Skip); (b) code changes with no matching docs change; (c) clear bugs. For each: file, line, one sentence. Say 'tidak ada' when a part is empty. Do not read other files."
3. Fix what is real. Mention what you decided not to fix, and why, in the PR.

## 5. PR

1. No Claude attribution: `git log --format=%B origin/main..HEAD` must not contain `Co-Authored-By` or "Generated with".
2. `git push -u origin HEAD`.
3. Body from `.github/pull_request_template.md`, filled in, with `Closes #<n>` and the test table from step 2.
4. `gh pr create --assignee marcoabelz --title "<conventional title>" --body-file <file>`. Not ready yet? Add `--draft`: CI does not run on drafts (saves minutes) and starts when you mark it ready (`gh pr ready`).
5. Never merge. Merging is the user's decision (the hook asks).

## 6. Laporan

Short, Indonesian, using the format in `docs/PROGRESS.md` ("Format laporan tiap task"): result, test table (exact commands and numbers), what the user must do, next steps. Include the PR URL.
