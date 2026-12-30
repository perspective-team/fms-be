package activity

import (
	"context"
	"regexp"
	"strconv"
	"strings"

	"github.com/perspective-team/fms-be/internal/i18n"
)

// The texts of the Excel export: port of A:lib/activity.ts. Each label is translated when it is used (the old
// `localized` tables did the same on every read); a value without a label is shown as it is.

// Kinds of a row (ACTIVITY_KINDS) and of the filter on the screen (ACTIVITY_FILTERS).
const (
	kindLogin       = "login"
	kindLogout      = "logout"
	kindLoginFailed = "login_failed"
	kindChange      = "change"
	kindTabletIn    = "tablet_in"
	kindTabletOut   = "tablet_out"

	filterAll    = "all"
	filterAuth   = "auth"
	filterFailed = "failed"
	filterChange = "change"
	filterTablet = "tablet"
)

// allKinds is ACTIVITY_KINDS; filterKinds is FILTER_KINDS.
var (
	allKinds    = []string{kindLogin, kindLogout, kindLoginFailed, kindChange, kindTabletIn, kindTabletOut}
	filterKinds = map[string][]string{
		filterAll:    allKinds,
		filterAuth:   {kindLogin, kindLogout},
		filterFailed: {kindLoginFailed},
		filterChange: {kindChange},
		filterTablet: {kindTabletIn, kindTabletOut},
	}
	// filters is ACTIVITY_FILTERS in order.
	filters = []string{filterAll, filterAuth, filterFailed, filterChange, filterTablet}
)

// kindLabel is KIND_LABEL.
var kindLabel = map[string]string{
	kindLogin: "Masuk", kindLogout: "Keluar", kindLoginFailed: "Login gagal", kindChange: "Ubah data",
	kindTabletIn: "Masuk tablet", kindTabletOut: "Keluar tablet",
}

// actionLabel is ACTION_LABEL: the actions the server modules write to audit_log.
var actionLabel = map[string]string{
	"login": "Masuk ke control room", "logout": "Keluar dari control room", "login_failed": "Percobaan masuk gagal",
	"tablet_login": "Operator masuk unit", "tablet_logout": "Operator keluar unit",
	"access_update": "Ubah hak akses", "breakdown_replace": "Ganti unit breakdown",
	"basemap.upload": "Upload peta dasar", "basemap.activate": "Pakai peta dasar",
	"basemap.deactivate": "Kembali ke peta bawaan", "basemap.delete": "Hapus peta dasar",
	"breakdown.eta": "Ubah perkiraan selesai breakdown", "breakdown.hm": "Ubah HM breakdown",
	"cutover_cycle_add": "Tambah ritase", "cutover_cycle_edit": "Ubah ritase", "cutover_cycle_void": "Jangan hitung",
	"cutover_cycle_accept": "Hitung ritase", "cutover_fuel": "Ubah fuel shift", "cutover_session_hm": "Ubah HM sesi operator",
	"cutover_status": "Ubah riwayat status unit", "cutover_close": "Tutup shift", "cutover_reopen": "Buka lagi shift",
	"delay_code_create": "Tambah kode delay", "delay_code_update": "Ubah kode delay", "delay_code_delete": "Hapus kode delay",
	"demo_reset": "Reset demo", "fleet_create": "Tambah fleet", "fleet_update": "Ubah fleet", "fleet_delete": "Hapus fleet",
	"fleet_loader_replace": "Ganti excavator fleet", "fleet_loader_return": "Kembalikan excavator fleet",
	"geofence_create": "Tambah geofence", "geofence_update": "Ubah geofence", "geofence_delete": "Hapus geofence",
	"geofence_destination_rebuild": "Hitung ulang tujuan geofence",
	"material_create":              "Tambah material", "material_update": "Ubah material", "material_delete": "Hapus material",
	"overlay.create": "Tambah desain pit", "overlay.show": "Tampilkan desain pit",
	"overlay.hide": "Sembunyikan desain pit", "overlay.delete": "Hapus desain pit",
	"operator_create": "Tambah operator", "operator_update": "Ubah operator", "operator_delete": "Hapus operator",
	"operator_photo_update": "Ganti foto operator", "operator_photo_delete": "Hapus foto operator",
	"operator_profile_update": "Ubah profil operator",
	"quick_message_create":    "Tambah pesan cepat", "quick_message_update": "Ubah pesan cepat", "quick_message_delete": "Hapus pesan cepat",
	"quick_login_update": "Ubah saklar Masuk cepat", "fleet_limit_update": "Ubah batas hauler per fleet",
	"role_create": "Tambah role", "role_update": "Ubah role", "role_delete": "Hapus role",
	"road_create": "Tambah jalan", "road_update": "Ubah jalan", "road_delete": "Hapus jalan", "road_dxf_import": "Import jalan dari DXF",
	"road_sign_create": "Tambah rambu", "road_sign_update": "Ubah rambu", "road_sign_delete": "Hapus rambu",
	"road_sta_create": "Tambah STA", "road_sta_update": "Ubah STA", "road_sta_delete": "Hapus STA",
	"route_create": "Tambah rute", "route_delete": "Hapus rute", "settings_update": "Ubah pengaturan",
	"shift_schedule_update": "Ubah jam shift", "shift_schedule_cancel": "Batalkan perubahan jam shift",
	"site_profile_switch": "Ganti profil site",
	"unit_assign":         "Kirim penugasan unit", "unit_assign_cancel": "Batalkan penugasan unit", "unit_create": "Tambah unit", "unit_update": "Ubah unit",
	"unit_delete": "Hapus unit", "unit_status_set": "Ubah status unit dari control room",
	"unit_operator_set": "Pilih operator unit dari control room", "unit_hm_set": "Ubah HM unit",
	"user_access": "Ubah akses site pengguna", "user_add": "Tambah pengguna", "user_create": "Tambah pengguna",
	"user_global_role": "Ubah role semua site", "user_password_change": "Ganti password",
	"user_password_reset": "Reset password pengguna", "user_status": "Ubah status akun", "user_update": "Ubah pengguna",
}

// failReason is FAIL_REASON: why a login failed.
var failReason = map[string]string{
	"unknown_user": "Username tidak terdaftar", "wrong_password": "Password salah", "inactive": "Akun nonaktif",
	"quick_login_off": "Masuk cepat dimatikan",
	"rate_limited":    "Diblokir sementara (terlalu banyak percobaan)",
}

// roleNames is ROLE_NAMES plus the operator role of the tablet rows.
var roleNames = map[string]string{
	"dispatcher": "Dispatcher", "safety": "Safety", "manager": "Manajemen", "maintenance": "Maintenance",
	"admin": "Admin", "developer": "Developer", "operator": "Operator",
}

// label is a table lookup that translates a hit and returns the key itself for a miss (`TABLE[key] ?? key`).
func label(ctx context.Context, table map[string]string, key string) string {
	if v, ok := table[key]; ok {
		return i18n.Tr(ctx, v)
	}
	return key
}

// roleLabel is roleLabel of activity.ts: no role is an empty text.
func roleLabel(ctx context.Context, role *string) string {
	if role == nil || *role == "" {
		return ""
	}
	return label(ctx, roleNames, *role)
}

// ipLabel is ipLabel: `direct` means the server did not read the real IP (TRUST_PROXY=false).
func ipLabel(ctx context.Context, ip *string) string {
	switch {
	case ip == nil || *ip == "":
		return ""
	case *ip == "direct":
		return i18n.Tr(ctx, "Tidak diketahui")
	}
	return *ip
}

var (
	reCurlLike = regexp.MustCompile(`(?i)curl|node|undici|playwright`)
	reIOS      = regexp.MustCompile(`iPhone|iPad|iPod`)
	reMac      = regexp.MustCompile(`Mac OS X|Macintosh`)
)

// browserOf is the browser part of deviceLabel, tested in the same order as the old chain.
func browserOf(ctx context.Context, ua string) string {
	switch {
	case strings.Contains(ua, "Edg/"):
		return "Edge"
	case strings.Contains(ua, "OPR/"):
		return "Opera"
	case strings.Contains(ua, "Firefox/"):
		return "Firefox"
	case strings.Contains(ua, "Chrome/"):
		return "Chrome"
	case strings.Contains(ua, "Safari/"):
		return "Safari"
	case reCurlLike.MatchString(ua):
		return i18n.Tr(ctx, "Skrip")
	}
	return i18n.Tr(ctx, "Browser lain")
}

// osOf is the system part of deviceLabel; empty when unknown.
func osOf(ua string) string {
	switch {
	case reIOS.MatchString(ua):
		return "iOS"
	case strings.Contains(ua, "Android"):
		return "Android"
	case strings.Contains(ua, "Windows"):
		return "Windows"
	case reMac.MatchString(ua):
		return "macOS"
	case strings.Contains(ua, "Linux"):
		return "Linux"
	}
	return ""
}

// deviceLabel is deviceLabel: "Chrome di Windows" from a user agent; empty when none was recorded.
func deviceLabel(ctx context.Context, ua *string) string {
	if ua == nil || *ua == "" {
		return ""
	}
	browser := browserOf(ctx, *ua)
	if os := osOf(*ua); os != "" {
		return i18n.Tr(ctx, "{0} di {1}", browser, os)
	}
	return browser
}

// detailOf is activityDetail: the short text of the Detail column.
func detailOf(ctx context.Context, it Item) string {
	d := it.Data
	switch it.Kind {
	case kindLoginFailed:
		var parts []string
		if r, ok := d.text("reason"); ok {
			if _, known := failReason[r]; known {
				r = label(ctx, failReason, r)
			}
			if r != "" {
				parts = append(parts, r)
			}
		}
		if u, ok := d.text("username"); ok {
			parts = append(parts, i18n.Tr(ctx, `username "{0}"`, u))
		}
		return strings.Join(parts, ", ")
	case kindTabletIn, kindTabletOut:
		out := "-"
		if it.EntityID != nil {
			out = *it.EntityID
		}
		if s, ok := d.text("shift"); ok {
			out += ", " + i18n.Tr(ctx, "shift {0}", s)
		}
		if hm, ok := d.number("hm"); ok {
			// shortcut: shortest decimal text; JS switches to an exponent from 1e21, an HM never gets there
			out += ", HM " + strconv.FormatFloat(hm, 'f', -1, 64)
		}
		return out
	case kindChange:
		return changeDetail(ctx, it)
	}
	return ""
}

// changeDetail is the kind `change` of activityDetail.
func changeDetail(ctx context.Context, it Item) string {
	is := func(p *string, want string) bool { return p != nil && *p == want }
	if is(it.Entity, "role") { // the id of a role made by an admin is random, its name is in the data
		if name := roleDetail(it.Data); name != "" {
			return name
		}
	}
	switch {
	case is(it.EntityID, "fleet_limit"):
		return i18n.Tr(ctx, "{0} jadi {1}", it.Data.str("from"), it.Data.str("to"))
	case is(it.Entity, "app_setting"):
		if to, _ := it.Data.field("to"); to.v == true {
			return i18n.Tr(ctx, "Dinyalakan")
		}
		return i18n.Tr(ctx, "Dimatikan")
	case it.EntityID != nil:
		return *it.EntityID
	case it.Entity != nil:
		return *it.Entity
	}
	return ""
}

// roleDetail is the name of the role of a role row, or the names of the roles whose access changed.
func roleDetail(d jsValue) string {
	if name, ok := d.text("name"); ok {
		return name
	}
	changes, _ := d.field("changes")
	list, _ := changes.v.([]jsValue)
	names := make([]string, len(list))
	for i, c := range list {
		var ok bool
		if names[i], ok = c.text("roleName"); !ok {
			names[i], _ = c.text("roleId")
		}
	}
	return strings.Join(names, ", ")
}
