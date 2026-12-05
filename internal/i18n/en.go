package i18n

// en is the English dictionary, keyed by the Indonesian source text. Entries are copied from
// perspective-fms apps/web/src/lib/i18n/en.ts; add more as handlers are ported.
var en = map[string]string{
	"Sesi berakhir. Silakan masuk lagi.":                                        "Session ended. Please log in again.",
	"Akun ini tidak punya akses ke fitur tersebut. Minta admin menambah akses.": "This account has no access to that feature. Ask an admin to add access.",
	"{0} tidak ditemukan. Muat ulang halaman lalu coba lagi.":                   "{0} not found. Reload the page, then try again.",
	"cek isian":                                                        "check the input",
	"Body permintaan bukan JSON yang valid.":                           "The request body is not valid JSON.",
	"Data yang dikirim tidak valid{0}: {1}.":                           "The submitted data is not valid{0}: {1}.",
	"Alamat tidak ditemukan. Periksa URL yang dipanggil.":              "Address not found. Check the URL you called.",
	"Metode permintaan tidak didukung untuk alamat ini. Gunakan: {0}.": "Request method not supported for this address. Use: {0}.",

	// dispatch: accept an order on the tablet (A:lib/i18n/en.ts)
	"Perintah": "Order",
	"Perintah ini sudah diterima atau dibatalkan.": "This order was already accepted or cancelled.",
}
