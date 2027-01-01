// Package accessadmin is the Hak akses screen: the access of every role, saving it with a version check, and the
// history of changes. Port of M:access/* of the old backend. The catalog texts below are S:access.ts ACCESS_CATALOG
// (the key list and the locks are in internal/access).
package accessadmin

import "github.com/perspective-team/fms-be/internal/access"

// Groups of the menu rail (S:access.ts ACCESS_GROUPS).
const (
	groupMonitoring  = "monitoring"
	groupControlling = "controlling"
	groupReporting   = "reporting"
	groupSystem      = "system"
)

// CatalogItem is one menu key with its rail group and texts (old AccessCatalogItem). The texts are Indonesian: the
// browser translates them, the API never does.
type CatalogItem struct {
	Key, Group, Label, Description string
}

// catalog is ACCESS_CATALOG in catalog order, the same order as access.Catalog.
var catalog = []CatalogItem{
	{access.KeyLive, groupMonitoring, "Site Monitor", "Posisi dan status semua unit secara langsung"},
	{access.KeyUnits, groupMonitoring, "Unit", "Daftar semua unit, kondisi live, dan detail per unit"},
	{access.KeyOverview, groupMonitoring, "Ringkasan", "KPI shift berjalan: produksi, ketersediaan alat, dan fuel"},
	{access.KeyAlerts, groupMonitoring, "Fleet Update", "Daftar alert, terima, tugaskan, dan selesaikan"},
	{access.KeyAttendance, groupMonitoring, "Kehadiran", "Hadir, terlambat, dan belum hadir operator per shift"},
	{access.KeyOperators, groupMonitoring, "Operator", "Foto, nama, dan NIK setiap operator"},
	{access.KeyCameras, groupMonitoring, "Kamera", "CCTV tambang dan dashcam unit"},
	{access.KeyDispatch, groupControlling, "Dispatch", "Papan dispatch, perintah ke unit, dan saran dispatch"},
	{access.KeyChat, groupControlling, "Komunikasi", "Pesan ke operator dan broadcast"},
	{access.KeyGeofences, groupControlling, "Site Editor", "Lihat peta site, geofence, jalan, dan rambu"},
	{access.KeySiteEditor, groupControlling, "Site Editor (Editor view)", "Ubah geofence, jalan, STA, rambu, dan rute"},
	{access.KeyMaintenance, groupControlling, "Breakdown", "Papan breakdown dan perbaikan unit"},
	{access.KeyCutover, groupControlling, "Koreksi & tutup shift", "Betulkan data satu shift lalu tutup shift"},
	{access.KeyPerformance, groupReporting, "Performance", "Plan vs aktual, pencapaian per jam, dan pareto kendala"},
	{access.KeyProduction, groupReporting, "Produksi & Ritase", "Produksi, ritase, dan cycle time"},
	{access.KeyFuel, groupReporting, "Fuel", "Pemakaian fuel, isi fuel, dan anomali"},
	{access.KeySafety, groupReporting, "Safety", "Overspeed dan pembinaan operator"},
	{access.KeyPlayback, groupReporting, "Playback", "Putar ulang jejak unit"},
	{access.KeyReports, groupReporting, "Laporan", "Laporan harian dan export Excel"},
	{access.KeyMaster, groupSystem, "Master Data", "Unit, operator, geofence, dan kode delay"},
	{access.KeySettings, groupSystem, "Pengaturan", "Aturan site dan target produksi"},
	{access.KeyShifts, groupSystem, "Jam shift", "Jam mulai shift dan ISHOMA"},
	{access.KeyAccess, groupSystem, "Hak akses", "Menu yang boleh dibuka tiap role"},
	{access.KeyActivity, groupSystem, "Log aktivitas", "Siapa masuk, kapan, dari mana, dan perubahan data"},
}

// customBaseRoles is CUSTOM_BASE_ROLES: what a custom role may be based on.
var customBaseRoles = []string{"manager", "dispatcher", "safety", "maintenance"}

// roleNames is ROLE_NAMES (S:access.ts), the label of a built-in role in messages (translated at use).
var roleNames = map[string]string{
	"dispatcher": "Dispatcher", "safety": "Safety", "manager": "Manajemen", "maintenance": "Maintenance",
	access.RoleAdmin: "Admin", access.RoleCentralAdmin: "Admin pusat", access.RoleDeveloper: "Developer", access.RoleOwner: "Owner",
}

// keyLabels maps a key to the Indonesian label of the catalog.
var keyLabels = func() map[string]string {
	m := make(map[string]string, len(catalog))
	for _, c := range catalog {
		m[c.Key] = c.Label
	}
	return m
}()
