// Package siteprofile is the site profile of the control room: the profile list and the last switch job of Pengaturan
// (developer only) and the map files (GET /api/map/layout and /api/map/site/{file}). Port of M:site-profile. A switch
// from the web is locked: every site has its own database, so the server is started on another one instead.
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
	"github.com/perspective-team/fms-be/internal/realtime"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitectx"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// Profiles is SITE_PROFILES (S:site-profile.ts), in the order of the list.
var Profiles = []string{"bka", "wbn", "mbma"}

// redisTimeout bounds the Redis read of one request.
const redisTimeout = 5 * time.Second

// The states and steps of siteProfileJobSchema.
var (
	jobStates = []string{"queued", "running", "done", "error"}
	jobSteps  = []string{"queued", "stopping", "master", "history", "summary"}
)

// siteFiles is SITE_FILES: the map files GET /api/map/site/{file} serves, with their content type.
var siteFiles = map[string]string{
	"site-meta.json":        contentTypeJSON,
	"road-nodes.geojson":    contentTypeGeoJSON,
	"road-network.geojson":  contentTypeGeoJSON,
	"km-markers.geojson":    contentTypeGeoJSON,
	"cameras.geojson":       contentTypeGeoJSON,
	"contours.geojson":      contentTypeGeoJSON,
	"basemap-dark.webp":     contentTypeWebP,
	"basemap-dark@2x.webp":  contentTypeWebP,
	"basemap-light.webp":    contentTypeWebP,
	"basemap-light@2x.webp": contentTypeWebP,
}

// objectKeys are the names every JS object answers to. The old SITE_FILES was a plain object, so asking for one of them
// passed its check and failed on the missing file: 500 instead of 404 (old bug, copied).
var objectKeys = []string{
	"constructor", "toString", "toLocaleString", "valueOf", "hasOwnProperty", "isPrototypeOf", "propertyIsEnumerable",
	"__proto__", "__defineGetter__", "__defineSetter__", "__lookupGetter__", "__lookupSetter__",
}

// SiteProfileJob is the switch status in site_profile:job (SiteProfileJob), written by the worker. Fields in the order of the
// schema.
type SiteProfileJob struct {
	State       string  `json:"state" enum:"queued,running,done,error"`
	Profile     string  `json:"profile" enum:"bka,wbn,mbma"`
	From        string  `json:"from" enum:"bka,wbn,mbma" doc:"The profile before the switch."`
	Actor       string  `json:"actor"`
	Step        string  `json:"step" enum:"queued,stopping,master,history,summary"`
	Message     *string `json:"message" doc:"Raw error text of the seed."`
	RequestedAt string  `json:"requestedAt"`
	FinishedAt  *string `json:"finishedAt"`
}

// SiteProfileOption is one entry of the profile list (SiteProfileOption).
type SiteProfileOption struct {
	ID        string `json:"id" enum:"bka,wbn,mbma"`
	SiteName  string `json:"siteName"`
	Region    string `json:"region"`
	Timezone  string `json:"timezone"`
	TzLabel   string `json:"tzLabel"`
	Commodity string `json:"commodity"`
}

// SiteProfileStatus is what GET returns: the active profile, the choices and the last switch.
type SiteProfileStatus struct {
	Active   string              `json:"active" enum:"bka,wbn,mbma"`
	Profiles []SiteProfileOption `json:"profiles"`
	Job      *SiteProfileJob     `json:"job"`
}

// Service reads the profile state and the map files. Safe for concurrent use.
type Service struct {
	pool *pgxpool.Pool
	rdb  redis.Cmdable

	mu      sync.Mutex
	layouts map[string][]byte // by profile: the embedded files never change, so one conversion each
}

// NewService returns a Service on the api's pool and Redis client.
func NewService(pool *pgxpool.Pool, rdb redis.Cmdable) *Service {
	return &Service{pool: pool, rdb: rdb, layouts: map[string][]byte{}}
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

// RequestSwitch is requestSwitch, which always refuses: a switch here seeded the one database again, so the data of the
// current site was lost. Every site has its own database now and a server changes site by starting on another one.
func (s *Service) RequestSwitch(ctx context.Context, profile string) error {
	active, err := sitectx.ActiveProfile(ctx, s.pool, "")
	if err != nil {
		return err
	}
	if profile == active {
		return apperr.New(apperr.CodeSiteProfileActive, i18n.Tr(ctx, "Profil ini sudah aktif. Pilih profil lain."), nil)
	}
	return apperr.New(apperr.CodeSiteProfileLocked, i18n.Tr(ctx,
		"Ganti site sekarang lewat server supaya data site lain tidak hilang. Jalankan make site-prod SITE={0} di server.", profile), nil)
}

// profileOf is the profile of the request state, bka outside a request.
func profileOf(ctx context.Context) string {
	if p := sitestate.From(ctx).Profile; p != "" {
		return p
	}
	return sitestate.DefaultProfile
}

// SiteFile is siteFile(): a map file of the active profile as it is on disk (the bka one when the profile has none) and
// its content type; ok is false for a name outside the fixed list, so the name never becomes a path.
func (s *Service) SiteFile(ctx context.Context, name string) (body []byte, contentType string, ok bool, err error) {
	contentType, ok = siteFiles[name]
	if !ok {
		if slices.Contains(objectKeys, name) {
			err = fmt.Errorf("siteprofile: no map file %q", name)
		}
		return nil, "", false, err
	}
	body, err = siteconfig.SiteFile(profileOf(ctx), name)
	return body, contentType, err == nil, err
}

// Layout is layout(): the map layer file of the active profile (pit, disposal, label) as the JSON the old route sent.
func (s *Service) Layout(ctx context.Context) ([]byte, error) {
	profile := profileOf(ctx)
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
