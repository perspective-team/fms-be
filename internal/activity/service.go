// Package activity is the Log aktivitas screen (developer only): one timeline of logins, failed logins, data changes
// and the tablet logins of operators, with the filters of the screen and an Excel export. Port of M:activity/* of the
// old backend.
package activity

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/report"
	"github.com/perspective-team/fms-be/internal/shift"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
	"github.com/perspective-team/fms-be/internal/xlsx"
)

// Data is the old ActivityData.
type Data struct {
	PeriodLabel string
	Items       []Item
	Total       int32
	Summary     Summary
	Users       []User
}

// Service reads the timeline. Safe for concurrent use.
type Service struct {
	pool  *pgxpool.Pool
	store *auth.Store
	now   func() time.Time
}

// Option changes a Service.
type Option func(*Service)

// WithClock sets the clock of "now" (tests).
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// NewService returns a Service. The timeline uses the real clock, not the simulator clock: logins and data changes
// happen in the real world, and `audit_log.ts` is the database's now(). store names the site and reaches schema core.
func NewService(pool *pgxpool.Pool, store *auth.Store, opts ...Option) *Service {
	s := &Service{pool: pool, store: store, now: time.Now}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Activity is activity: the rows of the filter, the summary of the whole period and the user choices. now fixes the
// period like the old second parameter.
func (s *Service) Activity(ctx context.Context, f Filter, now time.Time) (Data, error) {
	p := report.ResolvePeriod(ctx, f.Period, now, sitestate.From(ctx).Calendar)
	r := Range{From: p.From, To: p.To}
	core, err := readCore(ctx, s.store.Core().Pool(), r, s.store.SiteID())
	if err != nil {
		return Data{}, err
	}
	items, total, err := list(ctx, s.pool, r, core, f, filterKinds[f.Kind])
	if err != nil {
		return Data{}, err
	}
	sum, err := summarize(ctx, s.pool, r, core)
	if err != nil {
		return Data{}, err
	}
	users, err := listUsers(ctx, s.pool, r, core)
	if err != nil {
		return Data{}, err
	}
	if err := s.nameRoles(ctx, items); err != nil {
		return Data{}, err
	}
	return Data{PeriodLabel: p.Label, Items: items, Total: total, Summary: sum, Users: users}, nil
}

// nameRoles shows a role made by an admin with its name, not its random id.
func (s *Service) nameRoles(ctx context.Context, items []Item) error {
	roles, err := s.store.Access().Roles(ctx)
	if err != nil {
		return fmt.Errorf("activity: roles: %w", err)
	}
	custom := map[string]string{}
	for _, r := range roles {
		if !r.IsBuiltin {
			custom[r.ID] = r.Name
		}
	}
	for _, it := range items {
		if it.Actor == nil || it.Actor.Role == nil {
			continue
		}
		if name, ok := custom[*it.Actor.Role]; ok {
			it.Actor.Role = &name
		}
	}
	return nil
}

// Column widths of the Excel (the old column list).
const (
	colAt, colKind, colName, colUsername, colRole, colAction, colDetail, colIP, colDevice = 18, 14, 22, 16, 14, 30, 36, 16, 20
)

// Export is the `format=xlsx` answer: the same rows as the screen in one sheet, and the file name with the site date.
func (s *Service) Export(ctx context.Context, f Filter, now time.Time) (file []byte, filename string, err error) {
	d, err := s.Activity(ctx, f, now)
	if err != nil {
		return nil, "", err
	}
	title := i18n.Tr(ctx, "Log aktivitas")
	var note string
	if int(d.Total) > len(d.Items) {
		note = i18n.Tr(ctx, "{0} dari {1} baris (batas export). Persempit periode atau filter.", len(d.Items), d.Total)
	}
	rows := make([]map[string]any, len(d.Items))
	for i, it := range d.Items {
		rows[i] = excelRow(ctx, it)
	}
	sheet := xlsx.Sheet{
		Name: title, Note: note, Rows: rows,
		Columns: []xlsx.Column{
			{Header: i18n.Tr(ctx, "Waktu"), Key: "at", NumFmt: xlsx.FmtDT, Width: colAt},
			{Header: i18n.Tr(ctx, "Jenis"), Key: "kind", Width: colKind},
			{Header: i18n.Tr(ctx, "Nama"), Key: "name", Width: colName},
			{Header: "Username", Key: "username", Width: colUsername},
			{Header: "Role", Key: "role", Width: colRole},
			{Header: i18n.Tr(ctx, "Aksi"), Key: "action", Width: colAction},
			{Header: i18n.Tr(ctx, "Detail"), Key: "detail", Width: colDetail},
			{Header: "IP", Key: "ip", Width: colIP},
			{Header: i18n.Tr(ctx, "Perangkat"), Key: "device", Width: colDevice},
		},
	}
	st := sitestate.From(ctx)
	profile := st.Profile
	if profile == "" {
		profile = sitestate.DefaultProfile
	}
	cfg, err := siteconfig.Load(profile)
	if err != nil {
		return nil, "", err
	}
	file, err = xlsx.Build(ctx, title, d.PeriodLabel, cfg.Site.Name, []xlsx.Sheet{sheet})
	if err != nil {
		return nil, "", err
	}
	return file, fmt.Sprintf("log-aktivitas-%s.xlsx", shift.SiteDate(now, st.Calendar.Loc)), nil
}

// excelRow is excelRow of activity.controller.ts.
func excelRow(ctx context.Context, it Item) map[string]any {
	name, username := "", ""
	var role *string
	if it.Actor != nil {
		username, role = it.Actor.ID, it.Actor.Role
		if it.Actor.Name != nil {
			name = *it.Actor.Name
		}
	} else if u, ok := it.Data.text("username"); ok {
		username = u
	}
	return map[string]any{
		"at": it.At, "kind": label(ctx, kindLabel, it.Kind), "name": name, "username": username,
		"role": roleLabel(ctx, role), "action": label(ctx, actionLabel, it.Action), "detail": detailOf(ctx, it),
		"ip": ipLabel(ctx, it.IP), "device": deviceLabel(ctx, it.UA),
	}
}
