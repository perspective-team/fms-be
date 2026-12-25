package worker

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/seed"
)

const (
	seedMessageMax = 600
	seedTimeout    = 10 * time.Minute
)

// Site profile job steps and states (S:site-profile.ts).
const (
	jobRunning  = "running"
	jobDone     = "done"
	jobError    = "error"
	stepStop    = "stopping"
	stepMaster  = "master"
	stepHistory = "history"
	stepSummary = "summary"
)

var (
	jobStates    = []string{"queued", jobRunning, jobDone, jobError}
	jobSteps     = []string{"queued", stepStop, stepMaster, stepHistory, stepSummary}
	jobProfiles  = []string{"bka", "wbn", "mbma"}
	whitespaceRe = regexp.MustCompile(`\s+`)
)

// siteProfileJob is SiteProfileJob in the literal order of W:site-profile.ts:118.
type siteProfileJob struct {
	State       string  `json:"state"`
	Profile     string  `json:"profile"`
	From        string  `json:"from"`
	Actor       string  `json:"actor"`
	Step        string  `json:"step"`
	Message     *string `json:"message"`
	RequestedAt string  `json:"requestedAt"`
	FinishedAt  *string `json:"finishedAt"`
}

type siteChanged struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type simCommandReload struct {
	Cmd string `json:"cmd"`
}

// auditData is the audit_log data of a switch (`{from, to}` plus `error` on failure).
type auditData struct {
	From  string  `json:"from"`
	To    string  `json:"to"`
	Error *string `json:"error,omitempty"`
}

// subscribe listens on cmd:worker (the developer's site profile switch) and waits for the confirmation, so the
// harness's readiness check (PUBSUB NUMSUB) sees it.
func (r *runtime) subscribe(ctx context.Context) error {
	sub := r.rdb.Subscribe(ctx, realtime.ChannelWorkerCommand)
	if _, err := sub.Receive(ctx); err != nil {
		_ = sub.Close()
		return fmt.Errorf("worker: subscribe %s: %w", realtime.ChannelWorkerCommand, err)
	}
	r.cmds = sub.Channel()
	go func() {
		<-ctx.Done()
		_ = sub.Close()
	}()
	return nil
}

// parseCommand is the old cmd:worker handler's validation: not JSON and invalid are only logged.
func (r *runtime) parseCommand(m *redis.Message) (realtime.WorkerCommand, bool) {
	if !json.Valid([]byte(m.Payload)) {
		r.log.Warn("perintah worker bukan JSON", "raw", m.Payload)
		return realtime.WorkerCommand{}, false
	}
	c, err := realtime.ParseWorkerCommand([]byte(m.Payload))
	if err != nil {
		r.log.Warn("perintah worker tidak valid", "issues", err.Error())
		return realtime.WorkerCommand{}, false
	}
	return c, true
}

func (r *runtime) iso(ms int64) string { return jsjson.ISO(time.UnixMilli(ms)) }

// readJob is the job in site_profile:job when it passes the schema, else nil.
func (r *runtime) readJob(ctx context.Context) *siteProfileJob {
	raw, err := r.rdb.Get(ctx, realtime.KeySiteProfileJob).Result()
	if err != nil || raw == "" {
		return nil
	}
	var j struct {
		State, Profile, From, Actor, Step, RequestedAt *string
		Message, FinishedAt                            json.RawMessage
	}
	if json.Unmarshal([]byte(raw), &j) != nil || j.Actor == nil || j.RequestedAt == nil ||
		!oneOf(j.State, jobStates) || !oneOf(j.Profile, jobProfiles) || !oneOf(j.From, jobProfiles) ||
		!oneOf(j.Step, jobSteps) || !nullableString(j.Message) || !nullableString(j.FinishedAt) {
		return nil
	}
	return &siteProfileJob{From: *j.From, RequestedAt: *j.RequestedAt}
}

// oneOf is z.enum(values) on a present key.
func oneOf(v *string, values []string) bool { return v != nil && slices.Contains(values, *v) }

// nullableString is z.string().nullable() on a present key.
func nullableString(raw json.RawMessage) bool {
	if raw == nil {
		return false
	}
	if string(raw) == jsNull {
		return true
	}
	var s string
	return json.Unmarshal(raw, &s) == nil
}

// switchSiteProfile is W:site-profile.ts switchSiteProfile with the seed child replaced by seed.Load in this process.
// The loop already stopped (this runs on the worker goroutine); Run returns afterwards and Docker starts the worker
// again with the new profile. Errors are logged like the old `.catch`.
func (r *runtime) switchSiteProfile(ctx context.Context, c realtime.WorkerCommand) {
	if err := r.doSwitch(ctx, c); err != nil {
		r.log.Error("ganti profil site gagal", "err", err)
	}
}

func (r *runtime) doSwitch(ctx context.Context, c realtime.WorkerCommand) error {
	now := r.iso(r.clk.NowMs())
	job := siteProfileJob{
		State: jobRunning, Profile: c.Profile, From: r.profile, Actor: c.Actor, Step: stepStop, RequestedAt: now,
	}
	if prev := r.readJob(ctx); prev != nil {
		job.From, job.RequestedAt = prev.From, prev.RequestedAt
	}
	save := func() error {
		b, err := jsjson.Marshal(job)
		if err != nil {
			return err
		}
		// not cancelled by SIGTERM: a seed stopped midway still ends as `error`, not `running` forever
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), redisTimeout)
		defer cancel()
		return r.rdb.Set(sctx, realtime.KeySiteProfileJob, b, 0).Err()
	}
	if err := save(); err != nil {
		return err
	}
	if err := realtime.PublishSim(ctx, r.rdb, simCommandReload{Cmd: "site_profile_reload"}); err != nil {
		return err
	}
	if err := r.w.Flush(ctx, true); err != nil {
		r.log.Error("flush sebelum seed gagal", "err", err)
	}
	job.Step = stepMaster
	if err := save(); err != nil {
		return err
	}
	r.log.Info("ganti profil site: seed ulang dimulai", "profile", c.Profile)
	seedErr := r.runSeed(ctx, c.Profile, func(step string) {
		job.Step = step
		_ = save()
	})
	// audit after the seed (the seed empties audit_log); a failure is recorded too
	data := auditData{From: job.From, To: c.Profile}
	var msg string
	if seedErr != nil {
		msg = seedMessage(seedErr)
		data.Error = &msg
	}
	if err := r.audit(ctx, c, data); err != nil {
		r.log.Error("audit ganti profil site gagal ditulis", "err", err)
	}
	finished := r.iso(r.clk.NowMs())
	if seedErr != nil {
		r.log.Error("ganti profil site gagal", "profile", c.Profile, "message", msg)
		job.State, job.Message, job.FinishedAt = jobError, &msg, &finished
		return save()
	}
	job.State, job.FinishedAt = jobDone, &finished
	if err := save(); err != nil {
		return err
	}
	ev, err := jsjson.Marshal(realtime.Event{Type: "site_changed", Data: siteChanged{Kind: "profile", ID: c.Profile}})
	if err != nil {
		return err
	}
	if err := r.rdb.Publish(ctx, realtime.ChannelUIEvents, ev).Err(); err != nil {
		return err
	}
	r.log.Info("ganti profil site selesai", "profile", c.Profile)
	return nil
}

func (r *runtime) audit(ctx context.Context, c realtime.WorkerCommand, d auditData) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return auditSiteProfile(ctx, r.pool, c.Actor, c.Profile, b)
}

// runSeed replaces the old seed child process: the fixture of the profile loads in one transaction (dates moved to
// simNow), the live state in Redis is cleared and the developer account is added like the old seed. The steps the
// old worker read from the seed's stdout follow the load.
func (r *runtime) runSeed(ctx context.Context, profile string, onStep func(string)) error {
	ctx, cancel := context.WithTimeout(ctx, seedTimeout)
	defer cancel()
	if err := seed.CheckSite(profile, r.cfg.Site); err != nil {
		return err
	}
	path := filepath.Join(r.cfg.FixturesDir, profile+".sql.gz")
	if err := checkFixtureProfile(path, profile); err != nil {
		return err
	}
	n, err := r.simNow(ctx)
	if err != nil {
		return err
	}
	f, err := os.Open(path) //nolint:gosec // profile is one of SITE_PROFILES (ParseWorkerCommand)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("buka %s: %w", path, err)
	}
	if r.isLost() { // a standby owns the DB now: no seed over it
		return ErrLockLost
	}
	if _, err := seed.Load(ctx, r.pool, gz, time.UnixMilli(n)); err != nil && !errors.Is(err, seed.ErrAnalyze) {
		return err
	}
	if err := seed.ClearRedis(ctx, r.rdb); err != nil {
		r.log.Warn("Redis tidak bisa dibersihkan (lewati)", "err", err)
	}
	if seed.DeveloperPasswordProblem(r.cfg.DeveloperPassword) == "" {
		if err := seed.UpsertDeveloper(ctx, r.pool, r.cfg.DeveloperPassword); err != nil {
			return err
		}
	}
	onStep(stepHistory)
	onStep(stepSummary)
	return nil
}

// checkFixtureProfile refuses a fixture whose header names another profile, before anything is deleted.
func checkFixtureProfile(path, profile string) error {
	f, err := os.Open(path) //nolint:gosec // see runSeed
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("buka %s: %w", path, err)
	}
	h, err := seed.ReadHeader(gz)
	if err != nil {
		return err
	}
	if h.Profile != profile {
		return fmt.Errorf("fixture %s berisi profil %q, padahal diminta %q", path, h.Profile, profile)
	}
	return nil
}

// seedMessage is the old seedError: `Seed gagal: <cause>`, whitespace collapsed, at most 600 characters.
func seedMessage(err error) string {
	msg := strings.TrimSpace(whitespaceRe.ReplaceAllString("Seed gagal: "+err.Error(), " "))
	if r := []rune(msg); len(r) > seedMessageMax {
		msg = string(r[:seedMessageMax])
	}
	return msg
}
