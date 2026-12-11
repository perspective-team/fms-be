---
name: mulai-task
description: Start work on a GitHub issue of fms-be. Use when someone says "mulai", "kerjain issue #n", "ambil task", or begins any code change that has no branch yet. Makes the branch from origin/main, assigns the issue, and reads the rules for the area.
---

# Mulai task

Input: an issue number. No number? Run `gh issue list --assignee @me --state open` and ask which one. No issue at all? Use skill `catat` to make one first: every branch belongs to an issue.

1. Read the issue: `gh issue view <n> --comments`. Unclear goal or "selesai kalau" missing? Ask in the chat (or comment on the issue) before writing code.
2. Clean tree check: `git status --short`. Uncommitted work from another task: stop and ask, do not stash it away silently.
3. Branch from the latest main:
   - `git fetch origin`
   - `git switch -c <type>/<n>-<short-slug> origin/main` with type `feat`, `fix`, `chore`, `docs` or `test` (example `fix/12-alert-dedupe`).
4. Take the issue: `gh issue edit <n> --add-assignee @me`.
5. Read the area rules that match the files you will touch (`.claude/rules/*.md`, see the table in CLAUDE.md) and the parts of `docs/DESIGN.md` the issue names.
6. Big or risky change (new migration, worker logic, more than ~5 files)? Write a short plan (files, tests, parity impact) and show it before coding.
7. Pick a test slot if you will run DB tests next to someone else: `make test-env N=<1-9>`.

Tell the user in 2 to 3 lines: branch name, what you will do first, open questions.
