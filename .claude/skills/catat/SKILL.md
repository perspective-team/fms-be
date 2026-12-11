---
name: catat
description: Record a todo, a question for Abel, or a bug as a GitHub issue of fms-be. Use whenever you find work that is out of scope for the current task, a decision only Abel can make, an old-backend bug copied for parity, or when someone says "catat", "bikin issue", "tanya Abel". Do not write such lists into docs/ files.
---

# Catat (buat issue)

1. Look for a duplicate first: `gh issue list --state all --search "<2-3 key words>"`. Found one? Add a comment to it instead.
2. Pick the label:
   - `todo`: work that must be done later.
   - `question`: needs a decision from Abel (also every old-backend bug that is copied for parity and waits for "fix or keep").
   - `bug`: wrong behaviour in fms-be itself.
3. Write the body to a file in a `mktemp -d` folder, Indonesian, plain and short, with these headings:
   - `## Konteks`: what you saw, where (file:line, endpoint, test), why it matters.
   - `## Yang perlu dikerjakan` (todo/bug) or `## Pertanyaan` plus `## Pilihan` (question: 2 to 3 options, mark one `(saran)` with a one-line reason).
   - `## Selesai kalau`: a checkable result.
4. Create it: `gh issue create --title "<short Indonesian title>" --label <label> --assignee <who> --body-file <file>`. Questions are assigned to `marcoabelz`; todo and bug to the person who will do it, else `marcoabelz`.
5. Working on a task that is blocked by it? Mention the new issue in the current PR body ("Terkait #n").

Reply with one line: `#<n> <title> (<label>)`.
