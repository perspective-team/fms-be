// Command claudehook runs the Claude Code hooks of this repo (.claude/settings.json). It reads the hook
// JSON on stdin; the first argument names the hook: pre-bash, pre-edit, post-edit, session-start, stop.
// Messages are Indonesian because the team reads them.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// cmdTimeout bounds every git or gh call, so a slow network never holds a tool call.
const cmdTimeout = 8 * time.Second

// allowMainPushKey is a local git config key (never committed): true lets this clone push to main.
const allowMainPushKey = "fms.allowMainPush"

type hookInput struct {
	ToolInput struct {
		Command  string `json:"command"`
		FilePath string `json:"file_path"`
	} `json:"tool_input"`
	StopHookActive bool `json:"stop_hook_active"`
}

func main() {
	if len(os.Args) < 2 { //nolint:mnd // program name plus the hook name
		fmt.Fprintln(os.Stderr, "usage: claudehook pre-bash|pre-edit|post-edit|session-start|stop")
		os.Exit(1)
	}
	var in hookInput
	_ = json.NewDecoder(os.Stdin).Decode(&in) // session-start sends fields we do not need
	switch os.Args[1] {
	case "pre-bash":
		preBash(in.ToolInput.Command)
	case "pre-edit":
		preEdit(in.ToolInput.FilePath)
	case "post-edit":
		postEdit(in.ToolInput.FilePath)
	case "session-start":
		sessionStart()
	case "stop":
		stop(in.StopHookActive)
	}
}

// run executes a command in the repo and returns trimmed stdout; err is set on a non-zero exit.
func run(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), cmdTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output() //nolint:gosec // fixed tools (git, gh, gofmt) with hook arguments
	return strings.TrimSpace(string(out)), err
}

// decide writes a PreToolUse decision (deny or ask) with the reason shown to Claude and the user.
func decide(decision, reason string) {
	out := map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName":            "PreToolUse",
		"permissionDecision":       decision,
		"permissionDecisionReason": reason,
	}}
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(out)
	os.Exit(0)
}

func preBash(line string) {
	gits, ghs := parseCalls(line)
	for _, g := range gits {
		if hasFlag(g.args, "--no-verify") {
			decide("deny", "--no-verify dilarang: git hook repo (format, pesan commit) harus tetap jalan. Betulkan masalahnya.")
		}
		if g.sub != "push" {
			continue
		}
		if pushIsForce(g.args) {
			decide("deny", "Force push dilarang. Kalau riwayat perlu diubah, buat commit baru atau minta Abel.")
		}
		current, _ := run("git", "branch", "--show-current")
		if pushTargetsMain(g.args, current) && !allowMainPush() {
			decide("deny", "Push langsung ke main dilarang. Push ke branch sendiri lalu buka PR (skill selesai-task).")
		}
	}
	for _, g := range ghs {
		if target, ok := mergeTarget(g.args); ok {
			mergeDecision(target)
		}
	}
}

func allowMainPush() bool {
	v, _ := run("git", "config", "--get", allowMainPushKey)
	return v == "true"
}

// mergeDecision denies a merge while any PR check is failing, pending or missing, else asks the user.
func mergeDecision(target string) {
	args := []string{"pr", "checks"}
	if target != "" {
		args = append(args, target)
	}
	if out, err := run("gh", args...); err != nil {
		decide("deny", "Merge ditolak: belum semua cek PR hijau (gagal, masih jalan, atau belum ada).\n"+out)
	}
	decide("ask", "Semua cek PR hijau. Merge ke main butuh persetujuan manusia: setujui hanya kalau memang mau merge sekarang.")
}

func preEdit(path string) {
	root, err := run("git", "rev-parse", "--show-toplevel")
	if err != nil || path == "" {
		return
	}
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return
	}
	inMain := func(p string) bool {
		_, err := run("git", "cat-file", "-e", "origin/main:"+p)
		return err == nil
	}
	if reason := protectedPath(rel, inMain); reason != "" {
		decide("deny", reason)
	}
}

func postEdit(path string) {
	if strings.HasSuffix(path, ".go") {
		_, _ = run("gofmt", "-w", path) // a half-written file fails to parse; the next edit formats it
	}
}

// sessionStart prints a short status for Claude's context: branch, own issues, open PRs.
func sessionStart() {
	branch, _ := run("git", "branch", "--show-current")
	ahead, _ := run("git", "rev-list", "--count", "@{upstream}..HEAD")
	line := "Branch: " + branch
	if ahead != "" && ahead != "0" {
		line += " (" + ahead + " commit belum di-push)"
	}
	fmt.Println(line)
	issues, err := run("gh", "issue", "list", "--assignee", "@me", "--state", "open", "--limit", "5",
		"--json", "number,title", "--template", `{{range .}}#{{.number}} {{.title}}; {{end}}`)
	if err == nil {
		fmt.Println("Issue kamu: " + orNone(issues))
	}
	prs, err := run("gh", "pr", "list", "--state", "open", "--limit", "5",
		"--json", "number,title,isDraft", "--template", `{{range .}}#{{.number}} {{.title}}{{if .isDraft}} (draft){{end}}; {{end}}`)
	if err == nil {
		fmt.Println("PR terbuka: " + orNone(prs))
	}
	fmt.Println("Mulai kerja: skill mulai-task. Tutup kerja: /selesai-task.")
}

func orNone(s string) string {
	if s = strings.TrimSuffix(s, ";"); s == "" {
		return "tidak ada"
	}
	return s
}

// stop asks Claude once per new set of changed code files to check the docs, when no doc file changed.
func stop(active bool) {
	if active {
		return
	}
	files := changedFiles()
	var code []string
	for _, f := range files {
		if isDocPath(f) {
			return
		}
		if isCodePath(f) {
			code = append(code, f)
		}
	}
	if len(code) == 0 {
		return
	}
	gitDir, err := run("git", "rev-parse", "--git-dir")
	if err != nil {
		return
	}
	stamp := filepath.Join(gitDir, "claudehook-stop")
	key := strings.Join(code, "\n")
	if old, err := os.ReadFile(stamp); err == nil && string(old) == key { //nolint:gosec // path inside .git
		return
	}
	_ = os.WriteFile(stamp, []byte(key), 0o600) //nolint:mnd // owner-only file mode
	reason := "Kode berubah tapi belum ada docs yang ikut berubah (" + fmt.Sprint(len(code)) + " file). " +
		"Cek CLAUDE.md, .claude/rules, README dan docs/ yang menyebut nama yang berubah. " +
		"Kalau memang tidak perlu, sebut alasannya dalam satu kalimat."
	_ = json.NewEncoder(os.Stdout).Encode(map[string]string{"decision": "block", "reason": reason})
}

// changedFiles lists files changed on this branch against origin/main plus uncommitted ones.
func changedFiles() []string {
	var out []string
	if s, err := run("git", "diff", "--name-only", "origin/main...HEAD"); err == nil && s != "" {
		out = append(out, strings.Split(s, "\n")...)
	}
	if s, err := run("git", "status", "--porcelain"); err == nil && s != "" {
		for _, l := range strings.Split(s, "\n") {
			if len(l) > 3 { //nolint:mnd // "XY " status prefix
				out = append(out, l[3:])
			}
		}
	}
	return out
}
