package accessadmin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/auth"
	"github.com/perspective-team/fms-be/internal/dbgen"
)

var accessActions = []string{actionAccess, actionRoleCreate, actionRoleUpdate, actionRoleDelete}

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
	r, err := dbgen.New(db).AccessAdminLastChange(ctx, accessActions)
	if errors.Is(err, pgx.ErrNoRows) {
		return lastChange{}, nil
	}
	if err != nil {
		return lastChange{}, fmt.Errorf("accessadmin: last change: %w", err)
	}
	return lastChange{Version: r.ID, At: &r.Ts, ByName: r.ByName}, nil
}

// userCounts is the number of active accounts per role on the site of db.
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
func writeRoleAccess(ctx context.Context, db dbgen.DBTX, r RoleInput, actor string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	q := dbgen.New(db)
	if err := q.AccessAdminDeleteRoleAccess(ctx, r.ID); err != nil {
		return fmt.Errorf("accessadmin: delete keys of %s: %w", r.ID, err)
	}
	if err := q.AccessAdminInsertRoleAccess(ctx, dbgen.AccessAdminInsertRoleAccessParams{RoleID: r.ID, Keys: r.Keys}); err != nil {
		return fmt.Errorf("accessadmin: insert keys of %s: %w", r.ID, err)
	}
	err := q.AccessAdminUpdateRole(ctx, dbgen.AccessAdminUpdateRoleParams{HomeKey: r.HomeKey, Actor: actor, RoleID: r.ID})
	if err != nil {
		return fmt.Errorf("accessadmin: update %s: %w", r.ID, err)
	}
	return nil
}

func insertRole(ctx context.Context, db dbgen.DBTX, id string, r RoleFields) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).AccessAdminInsertRole(ctx, dbgen.AccessAdminInsertRoleParams{ID: id, Name: r.Name, HomeKey: r.HomeKey, BaseRole: r.BaseRole})
	if err != nil {
		return fmt.Errorf("accessadmin: insert role: %w", err)
	}
	return nil
}

func renameRole(ctx context.Context, db dbgen.DBTX, id, name, baseRole, actor string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).AccessAdminRenameRole(ctx, dbgen.AccessAdminRenameRoleParams{ID: id, Name: name, BaseRole: baseRole, Actor: actor})
	if err != nil {
		return fmt.Errorf("accessadmin: rename %s: %w", id, err)
	}
	return nil
}

func deleteRole(ctx context.Context, db dbgen.DBTX, id string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).AccessAdminDeleteRole(ctx, id); err != nil {
		return fmt.Errorf("accessadmin: delete %s: %w", id, err)
	}
	return nil
}

func usedBy(ctx context.Context, db dbgen.DBTX, id string) (int32, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	n, err := dbgen.New(db).AccessAdminUsedBy(ctx, id)
	if err != nil {
		return 0, fmt.Errorf("accessadmin: accounts of %s: %w", id, err)
	}
	return n, nil
}

// auditChange is one change in the `data` of an access_update row, keys in the order of the old object literal.
type auditChange struct {
	RoleID   string   `json:"roleId"`
	Added    []string `json:"added"`
	Removed  []string `json:"removed"`
	HomeFrom string   `json:"homeFrom"`
	HomeTo   string   `json:"homeTo"`
	RoleName string   `json:"roleName,omitempty"`
}

func auditChanges(changes []Change) any {
	list := make([]auditChange, len(changes))
	for i, c := range changes {
		list[i] = auditChange(c)
	}
	return struct {
		Changes []auditChange `json:"changes"`
	}{list}
}

// insertAudit writes the row of a change; roles count for every site, so without a site.
func insertAudit(ctx context.Context, db dbgen.DBTX, actor, action, roleID string, data any) error {
	return auth.InsertCoreAudit(ctx, db, auth.CoreAudit{Actor: actor, Action: action, Entity: "role", EntityID: roleID, Data: data})
}

// HistoryItem is one audit row of ACCESS_ACTIONS: who, when and what, as Postgres stored it.
type HistoryItem struct {
	ID     int64
	At     time.Time
	ByName *string
	Action string
	HistoryData
}

// HistoryData is the `data` of the row: Changes for access_update, the rest for a role.
type HistoryData struct {
	Changes          []StoredChange `json:"changes"`
	Name             *string        `json:"name"`
	BaseRole         string         `json:"baseRole"`
	PreviousName     string         `json:"previousName"`
	PreviousBaseRole string         `json:"previousBaseRole"`
}

// StoredChange reads `data.changes` back. The fields are in the order jsonb gives them (shorter keys first, then by
// name), the order the old endpoint sent them in.
type StoredChange struct {
	Added    []string `json:"added"`
	HomeTo   string   `json:"homeTo"`
	RoleID   string   `json:"roleId"`
	Removed  []string `json:"removed"`
	HomeFrom string   `json:"homeFrom"`
	RoleName *string  `json:"roleName"`
}

func listHistory(ctx context.Context, db dbgen.DBTX, limit int32) ([]HistoryItem, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).AccessAdminHistory(ctx, dbgen.AccessAdminHistoryParams{Actions: accessActions, RowLimit: limit})
	if err != nil {
		return nil, fmt.Errorf("accessadmin: history: %w", err)
	}
	out := make([]HistoryItem, len(rows))
	for i, r := range rows {
		out[i] = HistoryItem{ID: r.ID, At: r.Ts, ByName: r.ByName, Action: r.Action}
		if err := json.Unmarshal(r.Data, &out[i].HistoryData); err != nil {
			return nil, fmt.Errorf("accessadmin: history row %d: %w", r.ID, err)
		}
		for j := range out[i].Changes {
			c := &out[i].Changes[j]
			if c.Added == nil {
				c.Added = []string{}
			}
			if c.Removed == nil {
				c.Removed = []string{}
			}
		}
	}
	return out, nil
}
