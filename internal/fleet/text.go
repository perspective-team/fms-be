package fleet

import (
	"context"
	"strings"

	"github.com/perspective-team/fms-be/internal/i18n"
	"github.com/perspective-team/fms-be/internal/mining"
)

// FleetIssueText is fleetIssueText of A:lib/fleet-setting.ts: the message of one issue of the editor, what is wrong and
// what to do. loader is the loader unit code of the draft (nil: the word "Alat muat"), which fills {0} of the loader texts.
func FleetIssueText(ctx context.Context, issue mining.FleetIssue, loader *string) string {
	tr := func(id string, args ...any) string { return i18n.Tr(ctx, id, args...) }
	name := tr("Alat muat")
	if loader != nil {
		name = *loader
	}
	switch issue.Field {
	case mining.FieldName:
		return nameText(tr, issue)
	case mining.FieldLoader:
		return loaderText(tr, issue, name)
	case mining.FieldMaterial:
		return materialText(tr, issue)
	case mining.FieldDump:
		return dumpText(tr, issue)
	}
	return trucksText(tr, issue, name)
}

type trFunc = func(id string, args ...any) string

func nameText(tr trFunc, issue mining.FleetIssue) string {
	if issue.Code == mining.IssueNameTaken {
		return tr("Nama {0} sudah dipakai fleet lain. Pakai nama lain.", issue.Ref)
	}
	return tr("Isi nama fleet minimal 3 huruf.")
}

func loaderText(tr trFunc, issue mining.FleetIssue, name string) string {
	switch issue.Code {
	case mining.IssueLoaderInUse:
		return tr("{0} sedang dipakai {1} yang aktif. Nonaktifkan {1} dulu atau pilih excavator lain.", name, issue.Ref)
	case mining.IssueLoaderNoLoadArea:
		return tr("{0} belum punya area front aktif. Buat area front untuk {0} di Site Editor dulu.", name)
	case mining.IssueLoadAreaNoNode:
		return tr("Area front {0} belum terhubung ke jalan. Perluas area front di Site Editor.", name)
	}
	return tr("Pilih alat muat.")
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
		return tr("Titik buang ini nonaktif. Pilih titik buang lain.")
	case mining.IssueDumpNoNode:
		return tr("Titik buang ini belum terhubung ke jalan. Perluas areanya di Site Editor atau pilih titik lain.")
	case mining.IssueDumpMaterialMismatch:
		return tr("Titik buang ini khusus material {0}. Pilih titik buang yang cocok.", issue.Ref)
	case mining.IssueDumpSameAsLoad:
		return tr("Titik buang sama dengan titik muat. Pilih titik buang lain.")
	}
	return tr("Pilih titik buang.")
}

func trucksText(tr trFunc, issue mining.FleetIssue, name string) string {
	units := strings.Join(issue.UnitIDs, ", ")
	switch issue.Code {
	case mining.IssueTruckModelIncompatible:
		return tr("{0} tidak bisa dimuat {1}. Pilih truk lain.", units, name)
	case mining.IssueTruckNoPayload:
		return tr("Payload {0} untuk material ini belum diisi. Isi di Master Data atau pilih truk lain.", units)
	case mining.IssueTruckUnavailable:
		return tr("{0} sedang breakdown, offline, atau maintenance. Pilih truk lain.", units)
	}
	return tr("Fleet nonaktif tidak boleh punya truk. Aktifkan fleet atau kosongkan pilihan truk.")
}
