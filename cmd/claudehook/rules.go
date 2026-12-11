package main

import (
	"path/filepath"
	"regexp"
	"strings"
)

const mainBranch = "main"

// segmentSplit cuts a shell line into the commands joined by &&, ||, ;, | or newlines.
var segmentSplit = regexp.MustCompile(`&&|\|\||[;|\n]`)

// wrappers are words that may stand before the real command (the RTK proxy, env, sudo).
var wrappers = map[string]bool{"rtk": true, "env": true, "sudo": true, "command": true, "proxy": true}

// gitCall is one git invocation: its subcommand and the words after it.
type gitCall struct {
	sub  string
	args []string
}

// ghCall is one gh invocation: the words after "gh".
type ghCall struct {
	args []string
}

// parseCalls finds every git and gh invocation in a shell line. Quotes are not parsed: a flag inside a
// quoted commit message can give a false block, which is the safe side.
func parseCalls(line string) (gits []gitCall, ghs []ghCall) {
	for _, seg := range segmentSplit.Split(line, -1) {
		words := strings.Fields(seg)
		i := 0
		for i < len(words) && (wrappers[words[i]] || strings.Contains(words[i], "=")) {
			i++
		}
		if i >= len(words) {
			continue
		}
		switch words[i] {
		case "git":
			if c, ok := parseGit(words[i+1:]); ok {
				gits = append(gits, c)
			}
		case "gh":
			ghs = append(ghs, ghCall{args: words[i+1:]})
		}
	}
	return gits, ghs
}

// parseGit skips git's global options (-C dir, -c key=value, --no-pager ...) and returns the subcommand.
func parseGit(words []string) (gitCall, bool) {
	for i := 0; i < len(words); i++ {
		w := words[i]
		switch {
		case w == "-C" || w == "-c":
			i++
		case strings.HasPrefix(w, "-"):
		default:
			return gitCall{sub: w, args: words[i+1:]}, true
		}
	}
	return gitCall{}, false
}

// hasFlag reports whether args hold one of the flags (also in the --flag=value form).
func hasFlag(args []string, flags ...string) bool {
	for _, a := range args {
		for _, f := range flags {
			if a == f || strings.HasPrefix(a, f+"=") {
				return true
			}
		}
	}
	return false
}

// positional returns the words that are not flags.
func positional(args []string) []string {
	var out []string
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			out = append(out, a)
		}
	}
	return out
}

// pushIsForce reports a forced push: a flag or a refspec starting with "+".
func pushIsForce(args []string) bool {
	if hasFlag(args, "--force", "-f", "--force-with-lease", "--force-if-includes", "--mirror") {
		return true
	}
	for _, a := range args {
		// combined short flags such as -fu
		if len(a) > 1 && a[0] == '-' && a[1] != '-' && strings.ContainsRune(a, 'f') {
			return true
		}
		if strings.HasPrefix(a, "+") {
			return true
		}
	}
	return false
}

// pushTargetsMain reports whether a push writes the main branch. current is the checked-out branch,
// used when no refspec is given (plain "git push" or "git push origin").
func pushTargetsMain(args []string, current string) bool {
	if hasFlag(args, "--all", "--mirror") {
		return true
	}
	pos := positional(args)
	if len(pos) <= 1 {
		return current == mainBranch
	}
	for _, ref := range pos[1:] {
		ref = strings.TrimPrefix(ref, "+")
		if _, dst, ok := strings.Cut(ref, ":"); ok {
			ref = dst
		}
		ref = strings.TrimPrefix(ref, "refs/heads/")
		if ref == mainBranch || (ref == "HEAD" && current == mainBranch) {
			return true
		}
	}
	return false
}

// mergeTarget returns the PR argument of "gh pr merge" (number, URL or branch), or "" for the current branch.
// ok is false when the call is not a merge.
func mergeTarget(args []string) (target string, ok bool) {
	if len(args) < 2 || args[0] != "pr" || args[1] != "merge" {
		return "", false
	}
	if pos := positional(args[2:]); len(pos) > 0 {
		return pos[0], true
	}
	return "", true
}

// protectedPath returns why an edit of rel (slash path relative to the repo root) is refused, or "".
// inMain reports whether the file already exists on origin/main.
func protectedPath(rel string, inMain func(string) bool) string {
	rel = filepath.ToSlash(rel)
	switch {
	case strings.HasPrefix(rel, "internal/dbgen/"):
		return "internal/dbgen dibuat otomatis oleh sqlc. Ubah db/queries atau db/migrations, lalu jalankan make gen."
	case strings.HasPrefix(rel, "db/migrations/") && inMain(rel):
		return "Migration yang sudah ada di main tidak boleh diubah. Buat file baru: make migrate-new name=fmsbe_<nama>."
	}
	return ""
}

// isCodePath reports whether a changed file needs a docs check (code, SQL, build and CI files).
func isCodePath(rel string) bool {
	switch {
	case strings.HasSuffix(rel, ".go"), strings.HasSuffix(rel, ".sql"):
		return true
	case rel == "Makefile", strings.HasPrefix(rel, "compose"), strings.HasPrefix(rel, ".github/workflows/"):
		return true
	}
	return false
}

// isDocPath reports whether a changed file is documentation (any Markdown, Claude rules and skills).
func isDocPath(rel string) bool {
	return strings.HasSuffix(rel, ".md") || strings.HasPrefix(rel, ".claude/")
}
