// Command parity records answers of the old backend and compares old against new.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/perspective-team/fms-be/internal/parity"
)

const (
	exitFail  = 1
	exitUsage = 2
	minArgs   = 2
	dirPerm   = 0o750
	usage     = "usage:\n  parity record  --base <oldURL> [--out parity/out/old]\n  parity compare --old <oldURL> --new <newURL> [--report parity/out/report.md]\n"
)

type common struct {
	cases, allow, roles string
}

func (c *common) register(fs *flag.FlagSet) {
	fs.StringVar(&c.cases, "cases", "parity/cases", "folder with case files")
	fs.StringVar(&c.allow, "allow", "parity/allow.yaml", "allow list")
	fs.StringVar(&c.roles, "roles", "parity/roles.yaml", "login fixtures")
}

func main() {
	if len(os.Args) < minArgs {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(exitUsage)
	}
	var err error
	switch os.Args[1] {
	case "record":
		err = record(os.Args[2:])
	case "compare":
		err = compare(os.Args[2:])
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(exitUsage)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "parity:", err)
		os.Exit(exitFail)
	}
}

func load(c common) ([]parity.Case, parity.Roles, parity.AllowList, error) {
	roles, err := parity.LoadRoles(c.roles)
	if err != nil {
		return nil, nil, nil, err
	}
	cases, err := parity.LoadCases(c.cases, roles)
	if err != nil {
		return nil, nil, nil, err
	}
	b, err := os.ReadFile(c.allow) //nolint:gosec // flag given by the developer running the tool
	if err != nil {
		return nil, nil, nil, err
	}
	allow, err := parity.ParseAllow(b)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%s: %w", c.allow, err)
	}
	names := make([]string, 0, len(cases))
	for _, cs := range cases {
		names = append(names, cs.Name)
	}
	for _, e := range allow.Unmatched(names) {
		fmt.Fprintf(os.Stderr, "warning: allow entry %q (%s) matches no case in this run\n", e.CaseGlob, e.JSONPath)
	}
	return cases, roles, allow, nil
}

func record(args []string) error {
	fs := flag.NewFlagSet("record", flag.ExitOnError)
	var c common
	c.register(fs)
	base := fs.String("base", "", "base URL of the old backend, e.g. http://localhost:3200")
	out := fs.String("out", "parity/out/old", "folder for the recorded answers")
	_ = fs.Parse(args)
	if *base == "" {
		return errors.New("--base is required")
	}
	cases, roles, _, err := load(c)
	if err != nil {
		return err
	}
	t := parity.NewTarget(*base, roles)
	bad := 0
	for _, cs := range cases {
		rs, err := t.Do(context.Background(), cs)
		if err != nil {
			return fmt.Errorf("%s: %w", cs.Name, err)
		}
		if err := parity.SaveRecording(*out, cs, rs); err != nil {
			return err
		}
		mark := "ok"
		if unexpected := cs.Expectations("old", rs); len(unexpected) > 0 {
			mark = "UNEXPECTED: " + unexpected[0].Reason
			bad++
		}
		fmt.Printf("%-32s %d %s\n", cs.Name, parity.Last(rs).Status, mark)
	}
	fmt.Printf("%d recorded in %s\n", len(cases), *out)
	if bad > 0 {
		return fmt.Errorf("%d case(s) did not match expect_status, expect_before or expect_cookie", bad)
	}
	return nil
}

func compare(args []string) error {
	fs := flag.NewFlagSet("compare", flag.ExitOnError)
	var c common
	c.register(fs)
	oldURL := fs.String("old", "", "base URL of the old backend")
	newURL := fs.String("new", "", "base URL of the new backend")
	report := fs.String("report", "parity/out/report.md", "markdown report to write")
	_ = fs.Parse(args)
	if *oldURL == "" || *newURL == "" {
		return errors.New("--old and --new are required")
	}
	cases, roles, allow, err := load(c)
	if err != nil {
		return err
	}
	oldT, newT := parity.NewTarget(*oldURL, roles), parity.NewTarget(*newURL, roles)
	results := make([]parity.Result, 0, len(cases))
	for _, cs := range cases {
		r := parity.Check(context.Background(), cs, oldT, newT, allow)
		results = append(results, r)
		fmt.Printf("%-32s %s\n", cs.Name, outcome(r))
	}
	if err := os.MkdirAll(filepath.Dir(*report), dirPerm); err != nil {
		return err
	}
	f, err := os.Create(*report) //nolint:gosec // flag given by the developer running the tool
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	if err := parity.WriteReport(f, *oldURL, *newURL, results, time.Now()); err != nil {
		return err
	}
	failed := parity.FailedCases(results)
	fmt.Printf("%d case(s), %d with diffs, report: %s\n", len(results), failed, *report)
	if failed > 0 {
		return fmt.Errorf("%d case(s) differ", failed)
	}
	return nil
}

func outcome(r parity.Result) string {
	switch {
	case r.Err != nil:
		return "ERROR " + r.Err.Error()
	case len(r.Diffs) > 0:
		return fmt.Sprintf("%d diff(s)", len(r.Diffs))
	}
	return "same"
}
