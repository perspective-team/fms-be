package main

import "testing"

func TestPushRules(t *testing.T) {
	cases := []struct {
		line    string
		current string
		force   bool
		main    bool
	}{
		{"git push origin feat/x", "feat/x", false, false},
		{"git push -u origin feat/x", "feat/x", false, false},
		{"git push", "feat/x", false, false},
		{"git push", "main", false, true},
		{"git push origin", "main", false, true},
		{"git push origin main", "feat/x", false, true},
		{"git push origin HEAD:main", "feat/x", false, true},
		{"git push origin HEAD:refs/heads/main", "feat/x", false, true},
		{"git push origin HEAD", "main", false, true},
		{"git push origin --delete main", "feat/x", false, true},
		{"git push --all", "feat/x", false, true},
		{"git push --force origin feat/x", "feat/x", true, false},
		{"git push --force-with-lease origin feat/x", "feat/x", true, false},
		{"git push origin +feat/x", "feat/x", true, false},
		{"git push -fu origin feat/x", "feat/x", true, false},
		{"cd /tmp && rtk git -C . push origin main", "feat/x", false, true},
		{"make check && git push origin main-docs", "feat/x", false, false},
	}
	for _, c := range cases {
		gits, _ := parseCalls(c.line)
		var force, main bool
		for _, g := range gits {
			if g.sub == "push" {
				force = force || pushIsForce(g.args)
				main = main || pushTargetsMain(g.args, c.current)
			}
		}
		if force != c.force || main != c.main {
			t.Errorf("%q on %s: force=%v main=%v, want force=%v main=%v", c.line, c.current, force, main, c.force, c.main)
		}
	}
}

func TestNoVerifyAndMerge(t *testing.T) {
	gits, ghs := parseCalls(`git commit --no-verify -m x; gh pr merge 12 --squash`)
	if len(gits) != 1 || !hasFlag(gits[0].args, "--no-verify") {
		t.Fatalf("no-verify not found: %+v", gits)
	}
	if target, ok := mergeTarget(ghs[0].args); !ok || target != "12" {
		t.Fatalf("merge target = %q %v, want 12 true", target, ok)
	}
	_, ghs = parseCalls("gh pr merge --auto")
	if target, ok := mergeTarget(ghs[0].args); !ok || target != "" {
		t.Fatalf("merge target = %q %v, want current branch", target, ok)
	}
	_, ghs = parseCalls("gh pr view 12")
	if _, ok := mergeTarget(ghs[0].args); ok {
		t.Fatal("gh pr view taken as merge")
	}
}

func TestProtectedPath(t *testing.T) {
	inMain := func(p string) bool { return p == "db/migrations/001_old.sql" }
	for path, blocked := range map[string]bool{
		"internal/dbgen/models.go":     true,
		"db/migrations/001_old.sql":    true,
		"db/migrations/999_new.sql":    false,
		"db/queries/alert.sql":         false,
		"internal/alert/repository.go": false,
	} {
		if got := protectedPath(path, inMain) != ""; got != blocked {
			t.Errorf("%s: blocked=%v, want %v", path, got, blocked)
		}
	}
}
