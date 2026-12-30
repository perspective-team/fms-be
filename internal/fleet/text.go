package fleet

import (
	"context"
	"strings"

	"github.com/perspective-team/fms-be/internal/dispatch"
	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/mining"
)

// FleetIssueText is fleetIssueText of A:lib/fleet-setting.ts: the message of one issue of the editor, what is wrong and
// what to do. front is the name of the draft's loading front (nil: the words "Front ini"), which fills {0} of the
// front texts.
func FleetIssueText(ctx context.Context, issue mining.FleetIssue, front *string) string {
	tr := func(id string, args ...any) string { return i18n.Tr(ctx, id, args...) }
	name := tr("Front ini")
	if front != nil {
		name = *front
	}
	switch issue.Field {
	case mining.FieldName:
		return nameText(tr, issue)
	case mining.FieldFront:
		return frontText(tr, issue, name)
	case mining.FieldMaterial:
		return materialText(tr, issue)
	case mining.FieldDump:
		return dumpText(tr, issue)
	}
	if issue.Code == mining.IssueTooManyTrucks {
		return dispatch.FleetLimitMessage(ctx, issue.Ref, len(issue.UnitIDs))
	}
	return trucksText(tr, issue)
}

type trFunc = func(id string, args ...any) string

func nameText(tr trFunc, issue mining.FleetIssue) string {
	if issue.Code == mining.IssueNameTaken {
		return tr("Nama {0} sudah dipakai fleet lain. Pakai nama lain.", issue.Ref)
	}
	return tr("Isi nama fleet minimal 3 huruf.")
}

func frontText(tr trFunc, issue mining.FleetIssue, name string) string {
	switch issue.Code {
	case mining.IssueFrontInUse:
		return tr("{0} sedang dipakai {1} yang aktif. Nonaktifkan {1} dulu atau pilih front lain.", name, issue.Ref)
	case mining.IssueFrontInactive:
		return tr("{0} nonaktif. Aktifkan di Site Editor atau pilih front lain.", name)
	case mining.IssueLoadAreaNoNode:
		return tr("{0} belum terhubung ke jalan. Perluas areanya di Site Editor.", name)
	}
	return tr("Pilih front loading.")
}

func materialText(tr trFunc, issue mining.FleetIssue) string {
	if issue.Code == mining.IssueMaterialInactive {
		return tr("Material {0} nonaktif. Pilih material yang aktif.", issue.Ref)
	}
	return tr("Pilih material.")
}

func dumpText(tr trFunc, issue mining.FleetIssue) string {
	switch issue.Code {
	case mining.IssueDumpInactive:
		return tr("Dumping point ini nonaktif. Pilih dumping point lain.")
	case mining.IssueDumpNoNode:
		return tr("Dumping point ini belum terhubung ke jalan. Perluas areanya di Site Editor atau pilih titik lain.")
	case mining.IssueDumpMaterialMismatch:
		return tr("Dumping point ini khusus material {0}. Pilih dumping point yang cocok.", issue.Ref)
	case mining.IssueDumpSameAsLoad:
		return tr("Dumping point sama dengan front loading. Pilih dumping point lain.")
	}
	return tr("Pilih dumping point.")
}

func trucksText(tr trFunc, issue mining.FleetIssue) string {
	units := strings.Join(issue.UnitIDs, ", ")
	switch issue.Code {
	case mining.IssueTruckModelIncompatible:
		return tr("{0} tidak dikenal atau bukan hauler. Pilih truk lain.", units)
	case mining.IssueTruckNoPayload:
		return tr("Payload {0} untuk material ini belum diisi. Isi di Master Data atau pilih truk lain.", units)
	case mining.IssueTruckUnavailable:
		return tr("{0} sedang breakdown, offline, atau maintenance. Pilih truk lain.", units)
	}
	return tr("Fleet nonaktif tidak boleh punya truk. Aktifkan fleet atau kosongkan pilihan truk.")
}
