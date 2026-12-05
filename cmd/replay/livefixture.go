package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/perspective-team/fms-be/internal/replay"
)

const fixturePerm = 0o644 // the fixture is committed to git, so it is readable like any other file

// liveFixture writes the live:* keys of a golden folder, moved onto the shift of --now, as {key: value} JSON.
func liveFixture(args []string) error {
	fs := flag.NewFlagSet("live-fixture", flag.ContinueOnError)
	golden := fs.String("golden", "", "golden folder with redis.ndjson(.gz)")
	nowArg := fs.String("now", "", "parity clock, RFC 3339")
	out := fs.String("out", "", "JSON file to write")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *golden == "" || *nowArg == "" || *out == "" || fs.NArg() > 0 {
		return errUsage
	}
	now, err := time.Parse(time.RFC3339, *nowArg)
	if err != nil {
		return fmt.Errorf("--now %q tidak valid, pakai RFC 3339 seperti 2026-12-03T02:00:00Z", *nowArg)
	}
	live, err := replay.LiveFixture(*golden, now)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(live); err != nil {
		return err
	}
	if err := os.WriteFile(*out, buf.Bytes(), fixturePerm); err != nil { //nolint:gosec // flag given by the developer running the tool
		return err
	}
	fmt.Printf("%d key live:* ke %s\n", len(live), *out)
	return nil
}
