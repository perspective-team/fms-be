// Package siteprofile is the site profile of the control room: the profile list and the switch job of Pengaturan
// (developer only) and the map layer file (GET /api/map/layout). Port of M:site-profile. The api never runs the
// seed: a switch only queues a job in Redis and tells the worker (cmd:worker), which seeds again.
package siteprofile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/format"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/jsjson"
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitectx"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// Profiles is SITE_PROFILES (S:site-profile.ts), in the order of the list.
var Profiles = []string{"bka", "wbn"}

// The job states and steps of siteProfileJobSchema, and the command of workerCommandSchema.
const (
	stateQueued  = "queued"
	stateRunning = "running"
	stepQueued   = "queued"
	cmdSwitch    = "site_profile_switch"
	// jobStale is SITE_PROFILE_JOB_STALE_MS: a queue or run older than this is stuck (the worker died midway).
	jobStale = 30 * time.Minute
	// redisTimeout bounds the Redis calls of one request.
	redisTimeout = 5 * time.Second
)

var (
	jobStates = []string{stateQueued, stateRunning, "done", "error"}
	jobSteps  = []string{stepQueued, "stopping", "master", "history", "summary"}
)

// SiteProfileJob is the switch status in site_profile:job (SiteProfileJob): written here (queued) and by the worker (running,
// result). Fields in the order of the schema.
type SiteProfileJob struct {
	State       string  `json:"state" enum:"queued,running,done,error"`
	Profile     string  `json:"profile" enum:"bka,wbn"`
	From        string  `json:"from" enum:"bka,wbn" doc:"The profile before the switch."`
	Actor       string  `json:"actor"`
	Step        string  `json:"step" enum:"queued,stopping,master,history,summary"`
	Message     *string `json:"message" doc:"Raw error text of the seed."`
	RequestedAt string  `json:"requestedAt"`
	FinishedAt  *string `json:"finishedAt"`
}

// SiteProfileOption is one entry of the profile list (SiteProfileOption).
type SiteProfileOption struct {
	ID        string `json:"id" enum:"bka,wbn"`
	SiteName  string `json:"siteName"`
	Region    string `json:"region"`
	Timezone  string `json:"timezone"`
	TzLabel   string `json:"tzLabel"`
	Commodity string `json:"commodity"`
}

// SiteProfileStatus is what GET and a successful POST return: the active profile, the choices and the last switch.
type SiteProfileStatus struct {
	Active   string              `json:"active" enum:"bka,wbn"`
	Profiles []SiteProfileOption `json:"profiles"`
	Job      *SiteProfileJob     `json:"job"`
}

// Service reads the profile state and queues switches. Safe for concurrent use.
type Service struct {
	pool *pgxpool.Pool
	rdb  redis.Cmdable
	now  func() time.Time

	mu      sync.Mutex
	layouts map[string][]byte // by profile: the embedded files never change, so one conversion each
}

// NewService returns a Service on the api's pool and Redis client.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable) *Service {
	return &Service{pool: pool, rdb: rdb, now: time.Now, layouts: map[string][]byte{}}
}

func describe(id string) (SiteProfileOption, error) {
	cfg, err := siteconfig.Load(id)
	if err != nil {
		return SiteProfileOption{}, err
	}
	commodity, err := siteconfig.CommodityLabel(id)
	if err != nil {
		return SiteProfileOption{}, err
	}
	return SiteProfileOption{
		ID: id, SiteName: cfg.Site.Name, Region: cfg.Region, Timezone: cfg.Site.Timezone,
		TzLabel: format.TZLabel(cfg.Site.Timezone), Commodity: commodity,
	}, nil
}

// nullableString is z.string().nullable() on a present key: raw nil (key missing) is refused.
func nullableString(raw json.RawMessage) (*string, bool) {
	if raw == nil {
		return nil, false
	}
	var s *string
	if json.Unmarshal(raw, &s) != nil {
		return nil, false
	}
	return s, true
}

func oneOf(v *string, values []string) bool { return v != nil && slices.Contains(values, *v) }

// parseJob is siteProfileJobSchema.safeParse(JSON.parse(raw)): nil for anything the schema refuses (also text that is
// not JSON). Unknown keys are dropped.
func parseJob(raw string) *SiteProfileJob {
	var j struct {
		State, Profile, From, Actor, Step, RequestedAt *string
		Message, FinishedAt                            json.RawMessage
	}
	if json.Unmarshal([]byte(raw), &j) != nil || j.Actor == nil || j.RequestedAt == nil ||
		!oneOf(j.State, jobStates) || !oneOf(j.Profile, Profiles) || !oneOf(j.From, Profiles) || !oneOf(j.Step, jobSteps) {
		return nil
	}
	msg, okMsg := nullableString(j.Message)
	fin, okFin := nullableString(j.FinishedAt)
	if !okMsg || !okFin {
		return nil
	}
	return &SiteProfileJob{
		State: *j.State, Profile: *j.Profile, From: *j.From, Actor: *j.Actor, Step: *j.Step, Message: msg,
		RequestedAt: *j.RequestedAt, FinishedAt: fin,
	}
}

// readJob is the job in Redis, nil when there is none or it does not pass the schema.
func (s *Service) readJob(ctx context.Context) (*SiteProfileJob, error) {
	ctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	raw, err := s.rdb.Get(ctx, realtime.KeySiteProfileJob).Result()
	if errors.Is(err, redis.Nil) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("siteprofile: baca job: %w", err)
	}
	if raw == "" {
		return nil, nil
	}
	return parseJob(raw), nil
}

// busy is siteProfileJobBusy: queued or running, and requested less than 30 minutes ago. A requestedAt that does not
// parse is NaN in the old code, so the job is not busy.
func busy(j *SiteProfileJob, now time.Time) bool {
	if j == nil || (j.State != stateQueued && j.State != stateRunning) {
		return false
	}
	// shortcut: RFC 3339 only, JS Date.parse takes more forms; the web and the worker always write toISOString().
	t, err := time.Parse(time.RFC3339Nano, j.RequestedAt)
	return err == nil && now.UnixMilli()-t.UnixMilli() < jobStale.Milliseconds()
}

// Status is status(): the active profile, the profile list and the last switch job.
func (s *Service) Status(ctx context.Context) (SiteProfileStatus, error) {
	active, err := sitectx.ActiveProfile(ctx, s.pool, "")
	if err != nil {
		return SiteProfileStatus{}, err
	}
	job, err := s.readJob(ctx)
	if err != nil {
		return SiteProfileStatus{}, err
	}
	out := SiteProfileStatus{Active: active, Profiles: make([]SiteProfileOption, len(Profiles)), Job: job}
	for i, id := range Profiles {
		if out.Profiles[i], err = describe(id); err != nil {
			return SiteProfileStatus{}, err
		}
	}
	// shortcut: the old status() also dropped the shift schedule cache when the stored profile differed from the one of
	// this process. Here a seed bumps shift:schedule:version, which sitestate reads on every request.
	return out, nil
}

func (s *Service) saveJob(ctx context.Context, j *SiteProfileJob) error {
	b, err := jsjson.Marshal(j)
	if err != nil {
		return err
	}
	return s.rdb.Set(ctx, realtime.KeySiteProfileJob, b, 0).Err()
}

// RequestSwitch is requestSwitch: queue the job, tell the worker, and give the new status. Without a worker listening
// the job is put back as it was (or removed) and the data does not change.
func (s *Service) RequestSwitch(ctx context.Context, profile, actor string) (SiteProfileStatus, error) {
	active, err := sitectx.ActiveProfile(ctx, s.pool, "")
	if err != nil {
		return SiteProfileStatus{}, err
	}
	if profile == active {
		return SiteProfileStatus{}, apperr.New(apperr.CodeSiteProfileActive, i18n.Tr(ctx, "Profil ini sudah aktif. Pilih profil lain."), nil)
	}
	prev, err := s.readJob(ctx)
	if err != nil {
		return SiteProfileStatus{}, err
	}
	now := s.now()
	if busy(prev, now) {
		return SiteProfileStatus{}, apperr.New(apperr.CodeSiteProfileBusy,
			i18n.Tr(ctx, "Ganti profil site masih berjalan. Tunggu sampai selesai, lalu coba lagi."), nil)
	}
	rctx, cancel := context.WithTimeout(ctx, redisTimeout)
	defer cancel()
	job := &SiteProfileJob{
		State: stateQueued, Profile: profile, From: active, Actor: actor, Step: stepQueued, RequestedAt: jsjson.ISO(now),
	}
	if err := s.saveJob(rctx, job); err != nil {
		return SiteProfileStatus{}, fmt.Errorf("siteprofile: simpan job: %w", err)
	}
	cmd, err := jsjson.Marshal(realtime.WorkerCommand{Cmd: cmdSwitch, Profile: profile, Actor: actor})
	if err != nil {
		return SiteProfileStatus{}, err
	}
	receivers, err := s.rdb.Publish(rctx, realtime.ChannelWorkerCommand, cmd).Result()
	if err != nil {
		return SiteProfileStatus{}, fmt.Errorf("siteprofile: kirim perintah: %w", err)
	}
	if receivers == 0 {
		if prev != nil {
			err = s.saveJob(rctx, prev)
		} else {
			err = s.rdb.Del(rctx, realtime.KeySiteProfileJob).Err()
		}
		if err != nil {
			return SiteProfileStatus{}, fmt.Errorf("siteprofile: kembalikan job: %w", err)
		}
		return SiteProfileStatus{}, apperr.New(apperr.CodeWorkerOffline,
			i18n.Tr(ctx, "Worker tidak jalan, profil tidak diganti. Nyalakan worker (make up atau make dev) lalu coba lagi."), nil)
	}
	return s.Status(ctx)
}

// Layout is layout(): the map layer file of the active profile (pit, disposal, label) as the JSON the old route sent.
// The profile is the one of the request state, bka outside a request.
func (s *Service) Layout(ctx context.Context) ([]byte, error) {
	profile := sitestate.From(ctx).Profile
	if profile == "" {
		profile = sitestate.DefaultProfile
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if b, ok := s.layouts[profile]; ok {
		return b, nil
	}
	raw, err := siteconfig.Layout(profile)
	if err != nil {
		return nil, err
	}
	b, err := convertLayout(raw)
	if err != nil {
		return nil, fmt.Errorf("siteprofile: layout %s: %w", profile, err)
	}
	s.layouts[profile] = b
	return b, nil
}
