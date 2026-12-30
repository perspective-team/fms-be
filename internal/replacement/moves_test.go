package replacement

import (
	"slices"
	"strings"
	"testing"
)

// The broken truck leaves its fleet, so its open fleet and dumping orders end: an accepted move is completed, one that
// still waits is cancelled and announced. Another kind of order and the orders of other trucks stay.
func TestReplaceClosesOpenMoves(t *testing.T) {
	e := newEnv(t, dt204)
	e.openBreakdown(t, "DT-204")
	e.exec(t, `UPDATE dispatch_order SET status = 'cancelled' WHERE status IN ('sent', 'acknowledged', 'in_progress')`)
	for _, o := range [][4]string{
		{"DT-204", "assign_fleet", "acknowledged", "completed"},
		{"DT-204", "load_now", "in_progress", "completed"},
		{"DT-204", "load_now", "sent", "cancelled"},
		{"DT-204", "next_load", "in_progress", "cancelled"},
		{"DT-204", "dump_now", "in_progress", "cancelled"},
		{"DT-204", "next_dump", "acknowledged", "cancelled"},
		{"DT-204", "go_to_workshop", "sent", "sent"},
		{"DT-205", "next_dump", "in_progress", "in_progress"},
	} {
		e.exec(t, `INSERT INTO dispatch_order (unit_id, kind, status, note) VALUES ($1, $2, $3, $4)`, o[0], o[1], o[2], "want "+o[3])
	}
	e.rec.Reset()
	_, err := e.svc.Replace(t.Context(), ReplaceInput{"DT-204", "DT-107"}, dispatcher)
	mustOK(t, err)
	if bad := e.text(t, `SELECT coalesce(string_agg(kind || ' ' || status || ', ' || note, '; '), '') FROM dispatch_order
		WHERE note LIKE 'want %' AND note <> 'want ' || status`); bad != "" {
		t.Errorf("wrong status: %s", bad)
	}
	ensure(t, e.count(t, `SELECT count(*)::int FROM dispatch_order WHERE status = 'completed' AND completed_at IS NOT NULL AND note LIKE 'want %'`) == 2, "completed_at")
	var kinds []string
	for _, l := range e.rec.Lines() {
		switch {
		case strings.Contains(l, `"type":"order_cancelled","unitId":"DT-204"`):
			kinds = append(kinds, "cancelled")
		case strings.Contains(l, `"type":"fleet_assigned"`):
			kinds = append(kinds, "fleet_assigned")
		}
	}
	ensure(t, slices.Equal(kinds, []string{"cancelled", "cancelled", "cancelled", "cancelled", "fleet_assigned"}), "announced %v", kinds)
}
