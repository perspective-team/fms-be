package i18n

// en holds the English texts that only fms-be has: zod's own English messages (the old zodMessage fell back to
// them when the Indonesian text had no en.ts entry) and the texts of the Go router. Everything the old
// dictionary (A:lib/i18n/en.ts) knows is in data/en.json, made by tools/i18n/sync.sh; do not copy it here
// (TestGoOnlyEntriesNotShadowed fails when a key is in both with another value). Tr looks here first.
var en = map[string]string{
	"Alamat tidak ditemukan. Periksa URL yang dipanggil.":              "Address not found. Check the URL you called.",
	"Metode permintaan tidak didukung untuk alamat ini. Gunakan: {0}.": "Request method not supported for this address. Use: {0}.",

	// zod's own English text for the issues Resolve reports (the old zodMessage fell back to it)
	"Terlalu besar: diharapkan string memiliki <=64 karakter":   "Too big: expected string to have <=64 characters",
	"Terlalu besar: diharapkan string memiliki <=128 karakter":  "Too big: expected string to have <=128 characters",
	"Terlalu besar: diharapkan string memiliki <=500 karakter":  "Too big: expected string to have <=500 characters",
	"Input tidak valid: diharapkan string, diterima undefined":  "Invalid input: expected string, received undefined",
	"Input tidak valid: diharapkan string, diterima null":       "Invalid input: expected string, received undefined", // re-rendered issue has no input
	"Input tidak valid: diharapkan record, diterima undefined":  "Invalid input: expected record, received undefined",
	"Input tidak valid: diharapkan object, diterima undefined":  "Invalid input: expected object, received undefined",
	"Input tidak valid: diharapkan boolean, diterima undefined": "Invalid input: expected boolean, received undefined",
	"Isi horse meter awal dulu":                                 "Invalid input: expected number, received undefined",
	"Isi horse meter akhir dulu":                                "Invalid input: expected number, received undefined",
	"Kunci tidak valid di record":                               "Invalid key in record",
}
