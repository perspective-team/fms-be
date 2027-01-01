package fleet

// What the Excel import of fleets (Task 24: import.go, fleet-import.ts) needs from Setting fleet: the lookups of the
// template and of the row parser, the check of every row with the editor's own rules, and the save of many fleets in one
// transaction (checkImport, importLookups and importFleets of M:fleets/fleets.service.ts).

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/apperr"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/mining"
	"github.com/perspective-team/fms-be/internal/siteclock"
)

// Status of a checked import row: new fleet, a name that exists (skipped, so a second import is safe) or an error.
const (
	ImportStatusNew   = "new"
	ImportStatusSkip  = "skip"
	ImportStatusError = "error"
)

// ImportMaterial is an active material of the import lookups.
type ImportMaterial struct{ Code, Name string }

// ImportDump is a dumping area of the import lookups.
type ImportDump struct {
	ID, Name     string
	MaterialCode *string
}

// ImportTruck is a truck of the import lookups.
type ImportTruck struct{ UnitID, ModelID string }

// ImportFront is a loading front of the import lookups.
type ImportFront struct{ ID, Name string }

// ImportLookups is ImportLookups of fleet-import.ts: the codes of this site the template lists and the row parser maps
// names to.
type ImportLookups struct {
	Fronts    []ImportFront
	Materials []ImportMaterial
	Dumps     []ImportDump
	Trucks    []ImportTruck
}

// ImportCtx is the editor data one import works on (read once).
type ImportCtx struct{ d *editorData }

// ImportContext reads the editor data for an import.
func (s *Service) ImportContext(ctx context.Context) (*ImportCtx, error) {
	d, err := s.loadEditorData(ctx, s.db)
	if err != nil {
		return nil, err
	}
	return &ImportCtx{d: d}, nil
}

// Lookups is importLookups(d).
func (c *ImportCtx) Lookups() ImportLookups {
	var l ImportLookups
	for _, x := range c.d.fronts {
		l.Fronts = append(l.Fronts, ImportFront{ID: x.ID, Name: x.Name})
	}
	for _, m := range c.d.materials {
		if m.IsActive {
			l.Materials = append(l.Materials, ImportMaterial{Code: m.Code, Name: m.Name})
		}
	}
	for _, x := range c.d.dumps {
		l.Dumps = append(l.Dumps, ImportDump{ID: x.ID, Name: x.Name, MaterialCode: x.MaterialCode})
	}
	for _, t := range c.d.trucks {
		l.Trucks = append(l.Trucks, ImportTruck{UnitID: t.UnitID, ModelID: t.ModelID})
	}
	return l
}

// ImportRowIn is one row of the sheet as the check takes it: N is the row number in Excel, Errors what the parser
// already found wrong in the cells.
type ImportRowIn struct {
	N        int
	Draft    mining.FleetDraft
	DumpName *string
	Errors   []string
}

// ImportRowOut is a checked row. Errors is never nil.
type ImportRowOut struct {
	N        int
	Draft    mining.FleetDraft
	DumpName *string
	Status   string
	Errors   []string
	create   *createPlan
}

func draftInputOf(d mining.FleetDraft) DraftInput {
	return DraftInput{
		Name: d.Name, LoadGeofenceID: deref(d.LoadGeofenceID), MaterialCode: deref(d.MaterialCode),
		DumpGeofenceID: deref(d.DumpGeofenceID), TruckIDs: d.TruckIDs, IsActive: d.IsActive,
	}
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// CheckImport is checkImport: the status of every row, in file order. A fleet name that exists is skipped (importing
// again is safe). The other rows go through the editor's own rules (every issue of ValidateFleetDraft) and the route
// plan; a row that passes also becomes context for the next rows (name, front and trucks cannot be used twice in one
// file).
func (s *Service) CheckImport(ctx context.Context, c *ImportCtx, rows []ImportRowIn) ([]ImportRowOut, error) {
	d := c.d
	dctx := d.draftContext(nil)
	existing := map[string]bool{}
	for _, f := range d.fleets {
		existing[mining.NormName(f.Name)] = true
	}
	truckRow := map[string]int{}
	out := make([]ImportRowOut, 0, len(rows))
	for _, r := range rows {
		row := ImportRowOut{N: r.N, Draft: r.Draft, DumpName: r.DumpName, Errors: []string{}}
		if r.Draft.Name != "" && existing[mining.NormName(r.Draft.Name)] {
			row.Status = ImportStatusSkip
			out = append(out, row)
			continue
		}
		row.Errors = append(row.Errors, r.Errors...)
		if len(row.Errors) == 0 {
			for _, i := range mining.ValidateFleetDraft(r.Draft, dctx) {
				row.Errors = append(row.Errors, FleetIssueText(ctx, i, d.frontName(r.Draft.LoadGeofenceID)))
			}
			for _, t := range r.Draft.TruckIDs {
				if at, used := truckRow[t]; used {
					row.Errors = append(row.Errors, i18n.Tr(ctx, "{0} sudah dipakai baris {1}. Satu truk hanya boleh di satu fleet.", t, at))
				}
			}
		}
		if len(row.Errors) == 0 {
			create, err := s.planCreate(ctx, d, draftInputOf(r.Draft))
			var ae *apperr.Error
			switch {
			case errors.As(err, &ae):
				row.Errors = append(row.Errors, ae.Message)
			case err != nil:
				return nil, err
			default:
				row.create = create
			}
		}
		if row.create != nil {
			dctx.Fleets = append(dctx.Fleets, mining.DraftFleet{
				ID: fmt.Sprintf("row-%d", r.N), Name: r.Draft.Name, IsActive: r.Draft.IsActive,
				LoadGeofenceID: row.create.areaID,
			})
			for _, t := range r.Draft.TruckIDs {
				truckRow[t] = r.N
			}
			row.Status = ImportStatusNew
		} else {
			row.Status = ImportStatusError
		}
		out = append(out, row)
	}
	return out, nil
}

// sortRows refuses the whole import for the first bad row, records the names that exist, and returns the fleets to make.
func sortRows(ctx context.Context, rows []ImportRowOut, res *ImportResult) ([]*createPlan, error) {
	var todo []*createPlan
	for _, r := range rows {
		switch {
		case r.Status == ImportStatusError:
			first := ""
			if len(r.Errors) > 0 {
				first = r.Errors[0]
			}
			return nil, apperr.New(apperr.CodeFleetImportInvalid,
				i18n.Tr(ctx, "Baris {0} tidak valid: {1} Pratinjau ulang lalu import.", r.N, first), nil)
		case r.Status == ImportStatusSkip:
			res.Existing = append(res.Existing, r.Draft.Name)
		case r.create != nil:
			todo = append(todo, r.create)
		}
	}
	return todo, nil
}

// insertAll saves the fleets in one transaction and returns their new codes in order.
func (s *Service) insertAll(ctx context.Context, d *editorData, todo []*createPlan, actor string, at time.Time) ([]string, error) {
	ids := make([]string, 0, len(todo))
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		ids = ids[:0]
		for _, c := range todo {
			id, err := insertCreate(ctx, tx, c, actor, at, sourceExcel)
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return nil
	})
	if err != nil {
		names, fronts := make([]string, len(todo)), make([]string, len(todo))
		for i, c := range todo {
			names[i], fronts[i] = c.input.Name, deref(d.frontName(&c.input.LoadGeofenceID))
		}
		return nil, mapUnique(ctx, err, joinNames(names), strings.Join(fronts, ", "))
	}
	return ids, nil
}

// ImportItem is one fleet of the import body: the draft and the row number in Excel (importFleetsSchema).
type ImportItem struct {
	DraftInput
	N int
}

// ImportCreated is a fleet an import made.
type ImportCreated struct{ ID, Name string }

// ImportResult is FleetImportResult. Existing are the names that were skipped.
type ImportResult struct {
	Created  []ImportCreated
	Existing []string
	Orders   []FleetOrderRefDTO
	Skipped  []FleetSkippedDTO
}

// CreateMany is importFleets: check the items again, then save the new fleets in one transaction (one bad row refuses
// all), announce and give the trucks their orders. A name that exists is skipped, so sending the same items twice does
// not make twin fleets.
func (s *Service) CreateMany(ctx context.Context, items []ImportItem, actor string) (ImportResult, error) {
	c, err := s.ImportContext(ctx)
	if err != nil {
		return ImportResult{}, err
	}
	in := make([]ImportRowIn, len(items))
	for i, it := range items {
		in[i] = ImportRowIn{N: it.N, Draft: it.asDraft()}
	}
	rows, err := s.CheckImport(ctx, c, in)
	if err != nil {
		return ImportResult{}, err
	}
	res := ImportResult{Created: []ImportCreated{}, Existing: []string{}, Orders: []FleetOrderRefDTO{}, Skipped: []FleetSkippedDTO{}}
	todo, err := sortRows(ctx, rows, &res)
	if err != nil {
		return ImportResult{}, err
	}
	if len(todo) == 0 {
		return res, nil
	}
	at := siteclock.Now(ctx, s.rdb)
	ids, err := s.insertAll(ctx, c.d, todo, actor, at)
	if err != nil {
		return ImportResult{}, err
	}
	// The fleets are committed: give every truck its order even past httpx.detachWrites' 30 s cap, a retry skips
	// existing names and would never move them.
	after := context.WithoutCancel(ctx)
	for i, c := range todo {
		moved, err := s.afterCreate(after, ids[i], c, actor, at)
		if err != nil {
			return ImportResult{}, err
		}
		res.Orders = append(res.Orders, moved.Orders...)
		res.Skipped = append(res.Skipped, moved.Skipped...)
		res.Created = append(res.Created, ImportCreated{ID: ids[i], Name: c.input.Name})
	}
	return res, nil
}
