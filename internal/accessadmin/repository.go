package accessadmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/jsjson"
)

// queryTimeout bounds one statement.
const queryTimeout = 10 * time.Second

// lastChange is the newest access change: its audit id is the version (0, no time and no name when there is none).
type lastChange struct {
	Version int64
	At      *time.Time
	ByName  *string
}

func readLastChange(ctx context.Context, db dbgen.DBTX) (lastChange, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).AccessAdminLastChange(ctx)
	if errors.Is(err, pgx.ErrNoRows) {
		return lastChange{}, nil
	}
	if err != nil {
		return lastChange{}, fmt.Errorf("accessadmin: last change: %w", err)
	}
	return lastChange{Version: r.ID, At: &r.Ts, ByName: r.ByName}, nil
}

// roleRow is a row of `role` as the screen lists it.
type roleRow struct {
	ID, Name string
}

func readRoles(ctx context.Context, db dbgen.DBTX) ([]roleRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).AccessAdminRoles(ctx)
	if err != nil {
		return nil, fmt.Errorf("accessadmin: roles: %w", err)
	}
	out := make([]roleRow, len(rows))
	for i, r := range rows {
		out[i] = roleRow{ID: r.ID, Name: r.Name}
	}
	return out, nil
}

// userCounts is the number of active accounts per role.
func userCounts(ctx context.Context, db dbgen.DBTX) (map[string]int32, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).AccessAdminUserCounts(ctx)
	if err != nil {
		return nil, fmt.Errorf("accessadmin: user counts: %w", err)
	}
	out := make(map[string]int32, len(rows))
	for _, r := range rows {
		out[r.Role] = r.N
	}
	return out, nil
}

// lockRoles makes two saves at the same time run one after the other until the transaction ends.
func lockRoles(ctx context.Context, db dbgen.DBTX) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).AccessAdminLockRoles(ctx); err != nil {
		return fmt.Errorf("accessadmin: lock roles: %w", err)
	}
	return nil
}

// writeRoleAccess replaces the keys of a role and sets its home page and who changed it.
func writeRoleAccess(ctx context.Context, db dbgen.DBTX, roleID string, keys []string, homeKey, actor string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	if err := q.AccessAdminDeleteRoleAccess(ctx, roleID); err != nil {
		return fmt.Errorf("accessadmin: delete keys of %s: %w", roleID, err)
	}
	if len(keys) > 0 {
		if err := q.AccessAdminInsertRoleAccess(ctx, dbgen.AccessAdminInsertRoleAccessParams{RoleID: roleID, Keys: keys}); err != nil {
			return fmt.Errorf("accessadmin: insert keys of %s: %w", roleID, err)
		}
	}
	err := q.AccessAdminUpdateRole(ctx, dbgen.AccessAdminUpdateRoleParams{HomeKey: homeKey, Actor: actor, RoleID: roleID})
	if err != nil {
		return fmt.Errorf("accessadmin: update %s: %w", roleID, err)
	}
	return nil
}

// auditChange is the `data` of the access_update audit row, keys in the order of the old object literal.
type auditChange struct {
	RoleID   string   `json:"roleId"`
	Added    []string `json:"added"`
	Removed  []string `json:"removed"`
	HomeFrom string   `json:"homeFrom"`
	HomeTo   string   `json:"homeTo"`
}

// insertAudit writes the `access_update` row; entity_id lists the changed roles.
func insertAudit(ctx context.Context, db dbgen.DBTX, actor string, changes []Change) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	list := make([]auditChange, len(changes))
	ids := make([]string, len(changes))
	for i, c := range changes {
		list[i] = auditChange(c)
		ids[i] = c.RoleID
	}
	data, err := jsjson.Marshal(struct {
		Changes []auditChange `json:"changes"`
	}{list})
	if err != nil {
		return fmt.Errorf("accessadmin: audit data: %w", err)
	}
	if _, err := dbgen.New(db).AccessAdminInsertAudit(ctx, dbgen.AccessAdminInsertAuditParams{
		Actor: actor, EntityID: strings.Join(ids, ","), Data: data,
	}); err != nil {
		return fmt.Errorf("accessadmin: audit: %w", err)
	}
	return nil
}

// HistoryItem is one access_update row: who, when and the changes as Postgres stored them.
type HistoryItem struct {
	ID      int64
	At      time.Time
	ByName  *string
	Changes []StoredChange
}

// StoredChange reads `data.changes` back. The fields are in the order jsonb gives them (shorter keys first, then by
// name), the order the old endpoint sent them in.
type StoredChange struct {
	Added    []string `json:"added"`
	HomeTo   string   `json:"homeTo"`
	RoleID   string   `json:"roleId"`
	Removed  []string `json:"removed"`
	HomeFrom string   `json:"homeFrom"`
}

func listHistory(ctx context.Context, db dbgen.DBTX, limit int32) ([]HistoryItem, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).AccessAdminHistory(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("accessadmin: history: %w", err)
	}
	out := make([]HistoryItem, len(rows))
	for i, r := range rows {
		var data struct {
			Changes []StoredChange `json:"changes"`
		}
		if err := json.Unmarshal(r.Data, &data); err != nil {
			return nil, fmt.Errorf("accessadmin: history row %d: %w", r.ID, err)
		}
		changes := data.Changes // absent or null is `r.data.changes ?? []`
		if changes == nil {
			changes = []StoredChange{}
		}
		for j := range changes {
			if changes[j].Added == nil {
				changes[j].Added = []string{}
			}
			if changes[j].Removed == nil {
				changes[j].Removed = []string{}
			}
		}
		out[i] = HistoryItem{ID: r.ID, At: r.Ts, ByName: r.ByName, Changes: changes}
	}
	return out, nil
}
