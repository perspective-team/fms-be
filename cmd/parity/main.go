// Command parity records answers of the old backend and compares old against new.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/perspective-team/fms-be/internal/parity"
)

const (
	exitFail  = 1
	exitUsage = 2
	minArgs   = 2
	dirPerm   = 0o750
	usage     = "usage:\n  parity record  --base <oldURL> [--site <id>] [--out parity/out/old]\n" +
		"  parity compare --old <oldURL> --new <newURL> [--site <id>] [--old-db <url> --new-db <url>] [--old-redis <url> --new-redis <url>]\n" +
		"                 [--gate '<glob>[,<glob>]'] [--report parity/out/report.md]\n" +
		"  parity check   [--cases parity/cases]   (offline: cases, roles, handlers, tables and data files; no network)\n"
)

type common struct {
	cases, allow, roles, handlers, tables, site string
}

func (c *common) register(fs *flag.FlagSet) {
	fs.StringVar(&c.cases, "cases", "parity/cases", "folder with case files")
	fs.StringVar(&c.allow, "allow", "parity/allow.yaml", "allow list")
	fs.StringVar(&c.roles, "roles", "parity/roles.yaml", "login fixtures")
	fs.StringVar(&c.handlers, "handlers", "parity/handlers.yaml", "handlers of the old backend (tools/parity/handlers.sh)")
	fs.StringVar(&c.tables, "tables", "parity/tables.yaml", "columns left out of table compares")
	fs.StringVar(&c.site, "site", "", "site the cases run on: its id goes before every path that belongs to a site")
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
	case "check":
		err = check(os.Args[2:], os.Stdout)
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(exitUsage)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "parity:", err)
		os.Exit(exitFail)
	}
}

type loaded struct {
	cases    []parity.Case
	roles    parity.Roles
	allow    parity.AllowList
	handlers parity.Handlers
	tables   parity.Tables
}

func load(c common) (loaded, error) {
	var l loaded
	var err error
	if l.roles, err = parity.LoadRoles(c.roles); err != nil {
		return l, err
	}
	if l.handlers, err = parity.LoadHandlers(c.handlers); err != nil {
		return l, err
	}
	if l.cases, err = parity.LoadCases(c.cases, l.roles, l.handlers); err != nil {
		return l, err
	}
	if l.tables, err = parity.LoadTables(c.tables); err != nil {
		return l, err
	}
	b, err := os.ReadFile(c.allow) //nolint:gosec // flag given by the developer running the tool
	if err != nil {
		return l, err
	}
	if l.allow, err = parity.ParseAllow(b); err != nil {
		return l, fmt.Errorf("%s: %w", c.allow, err)
	}
	names := make([]string, 0, len(l.cases))
	for _, cs := range l.cases {
		names = append(names, cs.Name)
	}
	for _, e := range l.allow.Unmatched(names) {
		fmt.Fprintf(os.Stderr, "warning: allow entry %q (%s) matches no case in this run\n", e.CaseGlob, e.JSONPath)
	}
	return l, nil
}

// check loads everything a compare run loads (roles, handlers, cases with their data files, tables, allow list)
// without touching the network, so a domain task can prove its cases are well formed before the controller runs
// the parity stack. It prints, per handler that has a case, which of 2xx, 401, 403 and 400 the cases expect.
func check(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	var c common
	c.register(fs)
	_ = fs.Parse(args)
	l, err := load(c)
	if err != nil {
		return err
	}
	// An empty list would let every case through the "matches a handler" check.
	if len(l.handlers) == 0 {
		return fmt.Errorf("%s lists no handler: no case can be checked against it", c.handlers)
	}
	// Every case counts as passing here: the statuses are the ones the cases expect, nothing was sent.
	rows := parity.HandlerReport(l.handlers, l.cases, make([]parity.Result, len(l.cases)))
	covered := 0
	for _, r := range rows {
		if r.Cases == 0 {
			continue
		}
		covered++
		has2xx := slices.ContainsFunc(r.Statuses, func(s int) bool { return s >= http.StatusOK && s < http.StatusMultipleChoices })
		if _, err := fmt.Fprintf(out, "%-52s cases=%d 2xx=%s 401=%s 403=%s 400=%s\n", r.Handler, r.Cases, mark(has2xx),
			mark(slices.Contains(r.Statuses, http.StatusUnauthorized)), mark(slices.Contains(r.Statuses, http.StatusForbidden)),
			mark(slices.Contains(r.Statuses, http.StatusBadRequest))); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(out, "%d case(s) ok, %d of %d handler(s) have a case\n", len(l.cases), covered, len(rows))
	return err
}

func mark(present bool) string {
	if present {
		return "y"
	}
	return "-"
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
	l, err := load(c)
	if err != nil {
		return err
	}
	for _, cs := range l.cases {
		if db, rdb := cs.Needs(); db || rdb {
			return fmt.Errorf("%s: record sends requests only; cases with setup_sql, tables, redis_setup, redis_keys or sse.publish run in compare", cs.Name)
		}
	}
	t := parity.NewTarget(*base, l.roles).ForSite(c.site)
	bad := 0
	for _, cs := range l.cases {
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
	fmt.Printf("%d recorded in %s\n", len(l.cases), *out)
	if bad > 0 {
		return fmt.Errorf("%d case(s) did not match expect_status, expect_before or expect_cookie", bad)
	}
	return nil
}

// openSide connects the database and Redis of one side when their URLs are given. With neither it returns nil:
// the side has no side effects to capture.
func openSide(ctx context.Context, pg, rd string, tables parity.Tables) (*parity.Effects, error) {
	if pg == "" && rd == "" {
		return nil, nil //nolint:nilnil // nil means "no side effects on this side"
	}
	return parity.OpenEffects(ctx, pg, rd, tables)
}

func pairCheck(a, b, an, bn string) error {
	if (a == "") != (b == "") {
		return fmt.Errorf("%s and %s go together: give both or neither", an, bn)
	}
	return nil
}

func compare(args []string) error {
	fs := flag.NewFlagSet("compare", flag.ExitOnError)
	var c common
	c.register(fs)
	oldURL := fs.String("old", "", "base URL of the old backend")
	newURL := fs.String("new", "", "base URL of the new backend")
	oldDB := fs.String("old-db", "", "Postgres URL of the old backend (setup_sql, tables)")
	newDB := fs.String("new-db", "", "Postgres URL of the new backend")
	oldRedis := fs.String("old-redis", "", "Redis URL of the old backend (side effects, redis_setup, redis_keys, sse.publish)")
	newRedis := fs.String("new-redis", "", "Redis URL of the new backend")
	gate := fs.String("gate", "", "handler globs that must be fully proven, e.g. '* /api/tablet/*,POST /api/auth/*'; exit 1 if not")
	report := fs.String("report", "parity/out/report.md", "markdown report to write")
	_ = fs.Parse(args)
	if *oldURL == "" || *newURL == "" {
		return errors.New("--old and --new are required")
	}
	if err := errors.Join(pairCheck(*oldDB, *newDB, "--old-db", "--new-db"), pairCheck(*oldRedis, *newRedis, "--old-redis", "--new-redis"), gateCheck(*gate, *oldDB, *oldRedis)); err != nil {
		return err
	}
	l, err := load(c)
	if err != nil {
		return err
	}
	if err := checkNeeds(l.cases, *oldDB != "", *oldRedis != ""); err != nil {
		return err
	}
	ctx := context.Background()
	oldFx, err := openSide(ctx, *oldDB, *oldRedis, l.tables)
	if err != nil {
		return fmt.Errorf("old side: %w", err)
	}
	newFx, err := openSide(ctx, *newDB, *newRedis, l.tables)
	if err != nil {
		return fmt.Errorf("new side: %w", err)
	}
	oldT, newT := parity.NewTarget(*oldURL, l.roles).WithEffects(oldFx).ForSite(c.site), parity.NewTarget(*newURL, l.roles).WithEffects(newFx).ForSite(c.site)
	results := make([]parity.Result, 0, len(l.cases))
	for _, cs := range l.cases {
		r := parity.Check(ctx, cs, oldT, newT, l.allow)
		results = append(results, r)
		fmt.Printf("%-32s %s\n", cs.Name, outcome(r))
	}
	final, err := parity.FinalCheck(ctx, oldT, newT)
	if err != nil {
		return fmt.Errorf("after the last case: %w", err)
	}
	if final != nil {
		fmt.Printf("%-32s %s\n", final.Case, outcome(*final))
	}
	for _, fx := range []*parity.Effects{oldFx, newFx} {
		if fx != nil {
			_ = fx.Close(ctx)
		}
	}
	return finish(l, results, final, *oldURL, *newURL, *report, *gate, sideEffectsNote(*oldDB != "", *oldRedis != ""))
}

// sideEffectsNote is the line of the report that says what was compared besides the responses.
func sideEffectsNote(haveDB, haveRedis bool) string {
	switch {
	case haveDB && haveRedis:
		return "Efek samping: dibandingkan (evt:ops, mapconv:jobs, pub/sub, key Redis, tabel)"
	case haveRedis:
		return "Efek samping: hanya Redis dibandingkan, tabel tidak dibandingkan"
	case haveDB:
		return "Efek samping: hanya tabel yang ada di case dibandingkan, Redis tidak dibandingkan"
	}
	return "Efek samping: tidak dibandingkan (tanpa --old-db/--new-db dan --old-redis/--new-redis)"
}

// checkNeeds fails before any request when a case needs a database or Redis that no flag provides.
func checkNeeds(cases []parity.Case, haveDB, haveRedis bool) error {
	for _, cs := range cases {
		db, rdb := cs.Needs()
		switch {
		case db && !haveDB:
			return fmt.Errorf("%s uses setup_sql or tables: give --old-db and --new-db", cs.Name)
		case rdb && !haveRedis:
			return fmt.Errorf("%s uses redis_setup, redis_keys or sse.publish: give --old-redis and --new-redis", cs.Name)
		}
	}
	return nil
}

func finish(l loaded, results []parity.Result, final *parity.Result, oldURL, newURL, report, gate, sideNote string) error {
	if err := os.MkdirAll(filepath.Dir(report), dirPerm); err != nil {
		return err
	}
	f, err := os.Create(report) //nolint:gosec // flag given by the developer running the tool
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	reported := results // the table and the failure count also hold the after-last-case result
	if final != nil {
		reported = append(slices.Clone(results), *final)
	}
	if err := parity.WriteReport(f, oldURL, newURL, reported, time.Now()); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(f, "\n%s\n", sideNote); err != nil {
		return err
	}
	var gateFails []string
	if gate != "" {
		gateFails = parity.Gate(l.handlers, l.cases, results, strings.Split(gate, ","))
	}
	if err := parity.WriteHandlerReport(f, parity.HandlerReport(l.handlers, l.cases, results), gateFails, gate != ""); err != nil {
		return err
	}
	failed := parity.FailedCases(reported)
	fmt.Printf("%d case(s), %d with diffs, report: %s\n", len(reported), failed, report)
	for _, g := range gateFails {
		fmt.Println("gate:", g)
	}
	switch {
	case failed > 0:
		return fmt.Errorf("%d case(s) differ", failed)
	case len(gateFails) > 0:
		return fmt.Errorf("gate failed: %d handler(s) not proven", len(gateFails))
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

// gateCheck refuses a gate without the side effects compared: it would pass without looking at tables, evt:ops
// or pub/sub. (pairCheck already makes each pair complete, so one URL per pair is enough here.)
func gateCheck(gate, db, rd string) error {
	if gate != "" && (db == "" || rd == "") {
		return errors.New("--gate needs the side effects compared: give --old-db/--new-db and --old-redis/--new-redis (a gate over responses only would pass without checking tables, evt:ops or pub/sub)")
	}
	return nil
}
