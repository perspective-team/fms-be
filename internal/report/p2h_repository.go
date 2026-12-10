package report

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Hand-written pgx (unnest of three arrays, and a jsonb aggregate sqlc cannot type), text from the old
// M:attendance/attendance.repository.ts p2hByShifts (with its activeRoster fragment inlined) and
// M:reports/reports.repository.ts p2hSession. Only the placeholders changed.

// P2HShiftRow is RawP2hShift as read: one operator in one shift, the P2H and fit form of its last session there.
type P2HShiftRow struct {
	ShiftDate  string
	ShiftCode  string
	OperatorID string
	Name       string
	EmployeeNo *string
	Crew       string
	UnitID     *string
	LoginAt    *time.Time
	P2H        []byte    // jsonb, nil without a session or a P2H
	FitRisks   *[]string // nil: the fit form was not filled
	FitAt      *time.Time
	SessionID  *int64
}

// P2HShift is one shift of the P2H report with the crew scheduled on it.
type P2HShift struct {
	ShiftDate, ShiftCode, Crew string
}

const p2hByShiftsSQL = `
WITH sh AS (
  SELECT * FROM unnest($1::text[]::date[], $2::text[], $3::text[]) AS x(shift_date, shift_code, crew)
),
sched AS (
  SELECT sh.shift_date, sh.shift_code, ar.operator_id, ar.unit_id
  FROM sh JOIN (
  SELECT r.operator_id, r.unit_id, r.crew
  FROM unit_roster r
  JOIN unit u ON u.id = r.unit_id
  JOIN operator o ON o.id = r.operator_id
  WHERE u.is_active AND u.devices->>'tablet' IS NOT NULL AND o.is_active) ar ON ar.crew = sh.crew
),
last AS (
  SELECT DISTINCT ON (s.shift_date, s.shift_code, s.operator_id)
         s.id AS session_id, s.shift_date, s.shift_code, s.operator_id, s.unit_id, s.login_at, s.p2h,
         fc.risks AS fit_risks, fc.submitted_at AS fit_at
  FROM operator_session s
  JOIN sh ON sh.shift_date = s.shift_date AND sh.shift_code = s.shift_code
  LEFT JOIN fit_check fc ON fc.session_id = s.id
  ORDER BY s.shift_date, s.shift_code, s.operator_id, s.login_at DESC, s.id DESC
)
SELECT coalesce(l.shift_date, sc.shift_date)::text AS shift_date,
       coalesce(l.shift_code, sc.shift_code) AS shift_code,
       o.id AS operator_id, o.full_name AS name, o.employee_no, o.crew,
       coalesce(l.unit_id, sc.unit_id) AS unit_id, l.login_at, l.p2h, l.fit_risks, l.fit_at, l.session_id
FROM sched sc
FULL JOIN last l
  ON l.shift_date = sc.shift_date AND l.shift_code = sc.shift_code AND l.operator_id = sc.operator_id
JOIN operator o ON o.id = coalesce(l.operator_id, sc.operator_id)
ORDER BY 1, 2, 7, 4`

// P2HByShifts is p2hByShifts: one row per operator per shift, scheduled (roster of the shift's crew) or with a session.
func (r *Repository) P2HByShifts(ctx context.Context, shifts []P2HShift) ([]P2HShiftRow, error) {
	if len(shifts) == 0 {
		return []P2HShiftRow{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	dates, codes, crews := make([]string, len(shifts)), make([]string, len(shifts)), make([]string, len(shifts))
	for i, s := range shifts {
		dates[i], codes[i], crews[i] = s.ShiftDate, s.ShiftCode, s.Crew
	}
	return collect[P2HShiftRow](ctx, r.pool, "p2h by shifts", p2hByShiftsSQL, &args{v: []any{dates, codes, crews}})
}

// P2HSessionRow is RawP2hSession as read: one session with its operator (never sim_profile), template and fit form.
type P2HSessionRow struct {
	ID            int64
	ShiftDate     string
	ShiftCode     string
	UnitID        string
	Source        string
	LoginAt       time.Time
	P2H           []byte
	OperatorName  string
	EmployeeNo    *string
	Crew          string
	TemplateTitle *string
	DocNo         *string
	Revision      *string
	DangerCodes   []byte // jsonb, nil without a template
	Items         []byte // jsonb array
	Slept6h       *bool
	OnMedication  *bool
	HasProblem    *bool
	Ready         *bool
	FitAt         *time.Time
}

const p2hSessionSQL = `
SELECT s.id, s.shift_date::text AS shift_date, s.shift_code, s.unit_id, s.source, s.login_at, s.p2h,
       o.full_name AS operator_name, o.employee_no, o.crew,
       t.title AS template_title, t.doc_no, t.revision, t.danger_codes,
       coalesce((
         SELECT jsonb_agg(jsonb_build_object(
           'key', i.item_key, 'sectionCode', i.section_code, 'sectionTitle', i.section_title,
           'label', i.label, 'dangerCode', i.danger_code) ORDER BY i.sort, i.item_key)
         FROM p2h_item i WHERE i.template_id = t.id
       ), '[]') AS items,
       fc.slept_6h, fc.on_medication, fc.has_problem, fc.ready, fc.submitted_at AS fit_at
FROM operator_session s
JOIN operator o ON o.id = s.operator_id
LEFT JOIN p2h_template t ON t.id = s.p2h->>'templateId'
LEFT JOIN fit_check fc ON fc.session_id = s.id
WHERE s.id = $1`

// P2HSession is p2hSession: nil when the session does not exist.
func (r *Repository) P2HSession(ctx context.Context, id int64) (*P2HSessionRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := r.pool.Query(ctx, p2hSessionSQL, id)
	if err != nil {
		return nil, fmt.Errorf("report: p2h session: %w", err)
	}
	row, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[P2HSessionRow])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // no session is not an error: the service answers 404
	}
	if err != nil {
		return nil, fmt.Errorf("report: p2h session: %w", err)
	}
	return &row, nil
}
