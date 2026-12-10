package road

// SQL of the road points (manual STA) of the Site Editor (A:modules/roads/roads.repository.ts, "titik di jalan").

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/perspective-team/fms-be/internal/dbgen"
	"github.com/perspective-team/fms-be/internal/geo"
)

// nearest is the result of nearestSegment: where a point sticks on the closest active segment, and how far it was (m).
type nearest struct {
	SegmentID, RoadCode string
	OffsetM, Lon, Lat   float64
	DistM               float64
}

// nearestSegment is the active segment closest to the point within maxM metres; nil when there is none.
func nearestSegment(ctx context.Context, db dbgen.DBTX, lon, lat, maxM float64) (*nearest, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).RoadEditorNearestSegment(ctx, dbgen.RoadEditorNearestSegmentParams{Lon: lon, Lat: lat, MaxM: maxM})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // nil is the old `null`: no road within reach
	}
	if err != nil {
		return nil, fmt.Errorf("road: nearest segment: %w", err)
	}
	return &nearest{SegmentID: r.SegmentID, RoadCode: r.RoadCode, OffsetM: r.OffsetM, Lon: r.Lon, Lat: r.Lat, DistM: r.DistM}, nil
}

// roadChainSegments are the segments of one road code in the shape the domain chains.
func roadChainSegments(ctx context.Context, db dbgen.DBTX, roadCode string) ([]geo.StaSegment, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).RoadEditorChainSegments(ctx, roadCode)
	if err != nil {
		return nil, fmt.Errorf("road: chain segments of %s: %w", roadCode, err)
	}
	out := make([]geo.StaSegment, len(rows))
	for i, r := range rows {
		active := r.Active
		out[i] = geo.StaSegment{ID: r.ID, Road: r.Road, FromNode: r.FromNode, ToNode: r.ToNode, Active: &active}
		if err := json.Unmarshal(r.Coordinates, &out[i].Coordinates); err != nil {
			return nil, fmt.Errorf("road: coordinates of segment %s: %w", r.ID, err)
		}
	}
	return out, nil
}

// staWrite is the argument of insertSta. Props nil is `{}`.
type staWrite struct {
	ID, SegmentID, Label, Source, Actor string
	OffsetM                             float64
	Props                               json.RawMessage
	Lon, Lat                            float64
}

func insertSta(ctx context.Context, db dbgen.DBTX, p staWrite) error {
	if p.Props == nil {
		p.Props = json.RawMessage(`{}`)
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := dbgen.New(db).RoadEditorInsertSta(ctx, dbgen.RoadEditorInsertStaParams{
		ID: p.ID, SegmentID: p.SegmentID, OffsetM: p.OffsetM, Label: p.Label, Source: p.Source, Props: p.Props, Actor: &p.Actor,
		Lon: p.Lon, Lat: p.Lat,
	})
	if err != nil {
		return fmt.Errorf("road: insert sta %s: %w", p.ID, err)
	}
	return nil
}

// samePointKey is the natural key of a point on the road: kind and sign type (nil for STA) on a segment within 1 m.
type samePointKey struct {
	SegmentID, Kind string
	SignType        *string
	OffsetM         float64
}

// samePoint is an active point with the same key; nil when there is none. Called under lockIDs, so without a race.
func samePointAt(ctx context.Context, db dbgen.DBTX, k samePointKey) (*dbgen.RoadEditorSamePointAtRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	r, err := dbgen.New(db).RoadEditorSamePointAt(ctx, dbgen.RoadEditorSamePointAtParams{
		SegmentID: k.SegmentID, Kind: k.Kind, SignType: k.SignType, OffsetM: k.OffsetM,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil //nolint:nilnil // nil is the old `null`: no such point
	}
	if err != nil {
		return nil, fmt.Errorf("road: same point at %s: %w", k.SegmentID, err)
	}
	return &r, nil
}

// StaRow is a manual STA as GET /api/site/road-points lists it (StaRow of the old repository), for every road, active or not.
type StaRow struct {
	ID        string
	Label     *string
	SegmentID string
	Road      string
	OffsetM   float64
	IsActive  bool
	Lon, Lat  float64
}

func listSta(ctx context.Context, db dbgen.DBTX) ([]StaRow, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := dbgen.New(db).RoadEditorStaList(ctx)
	if err != nil {
		return nil, fmt.Errorf("road: list sta: %w", err)
	}
	out := make([]StaRow, len(rows))
	for i, r := range rows {
		out[i] = StaRow(r)
	}
	return out, nil
}

// staSegment locks a manual STA and returns its segment; "" when there is no such STA.
func staSegment(ctx context.Context, db dbgen.DBTX, id string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	seg, err := dbgen.New(db).RoadEditorStaSegment(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("road: sta %s: %w", id, err)
	}
	return seg, nil
}

func updateSta(ctx context.Context, db dbgen.DBTX, id string, label *string, isActive *bool) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).RoadEditorUpdateSta(ctx, dbgen.RoadEditorUpdateStaParams{ID: id, Label: label, IsActive: isActive}); err != nil {
		return fmt.Errorf("road: update sta %s: %w", id, err)
	}
	return nil
}

func deleteSta(ctx context.Context, db dbgen.DBTX, id string) error {
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	if err := dbgen.New(db).RoadEditorDeleteSta(ctx, id); err != nil {
		return fmt.Errorf("road: delete sta %s: %w", id, err)
	}
	return nil
}
