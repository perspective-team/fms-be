#!/usr/bin/env bash
# CI path filter inside a job, so the job (and its check) still reports when its work is skipped.
# Usage: scripts/ci-changed.sh <extended regex> [--except]
# Writes run=true to $GITHUB_OUTPUT when a file changed by this PR or push matches the regex
# (with --except: when a file does NOT match it), else run=false. When the list cannot be
# read (first push of a branch, API error, 300 files or more) it writes run=true, so work is never
# skipped by mistake. Needs GH_TOKEN, BASE and HEAD (commit SHAs).
set -euo pipefail

pattern=$1
mode=${2:-}
out=${GITHUB_OUTPUT:-/dev/stdout}

decide() {
	echo "run=$1" >>"$out"
	echo "ci-changed: run=$1 ($2)"
	exit 0
}

if [ -z "${BASE//0/}" ]; then
	decide true "no base commit"
fi
if ! files=$(gh api "repos/$GITHUB_REPOSITORY/compare/$BASE...$HEAD" --jq '.files[] | .filename, (.previous_filename // empty)'); then
	decide true "compare API failed"
fi
count=$(printf '%s\n' "$files" | grep -c . || true)
if [ "$count" -ge 300 ]; then
	decide true "$count files, list may be cut"
fi
if [ "$mode" = "--except" ]; then
	matched=$(printf '%s\n' "$files" | grep -Ev "$pattern" | grep -c . || true)
else
	matched=$(printf '%s\n' "$files" | grep -E "$pattern" | grep -c . || true)
fi
if [ "$matched" -gt 0 ]; then
	decide true "$matched of $count files"
fi
decide false "none of $count files"
