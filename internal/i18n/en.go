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
	"Operator belum masuk di tablet ini. Pilih nama dan masukkan PIN.": "No operator is logged in on this tablet. Select a name and enter the PIN.",

	// breakdown, chat (Task 7b)
	"Kategori breakdown tidak dikenal.":                                        "Unknown breakdown category.",
	"{0} masih punya breakdown yang belum selesai. Perbarui laporan yang ada.": "{0} still has an unresolved breakdown. Update the existing report.",
	// zod's own English text for a note over 500 characters (the old zodMessage fell back to it)
	"Terlalu besar: diharapkan string memiliki <=500 karakter": "Too big: expected string to have <=500 characters",
	"Percakapan unit":                                              "Unit conversation",
	"Pesan masih kosong":                                           "The message is empty",
	"Pesan terlalu panjang, maksimal 500 karakter":                 "Message too long, maximum 500 characters",
	"Masih ada isian template yang belum diganti, contoh {loader}": "Some template fields are not filled in yet, for example {loader}",

	// dispatch: accept an order on the tablet (A:lib/i18n/en.ts)
	"Perintah": "Order",
	"Perintah ini sudah diterima atau dibatalkan.": "This order was already accepted or cancelled.",

	// operator photo (Task 7c)
	"Foto operator {0}": "Photo of operator {0}",

	// control room login (Task 6)
	"Username wajib diisi": "Username is required",
	"Password wajib diisi": "Password is required",
	"Terlalu banyak percobaan masuk. Tunggu 5 menit lalu coba lagi.": "Too many login attempts. Wait 5 minutes, then try again.",
	"Username atau password salah. Cek lagi lalu coba masuk.":        "Wrong username or password. Check them, then try again.",
	// zod's own English text for the loginSchema issues Resolve reports (the old zodMessage fell back to it)
	"Input tidak valid: diharapkan string, diterima undefined": "Invalid input: expected string, received undefined",
	"Input tidak valid: diharapkan string, diterima null":      "Invalid input: expected string, received null",
	"Terlalu besar: diharapkan string memiliki <=64 karakter":  "Too big: expected string to have <=64 characters",
	"Terlalu besar: diharapkan string memiliki <=128 karakter": "Too big: expected string to have <=128 characters",

	// tablet login (Task 8, A:lib/i18n/en.ts:1566, 1758-1768)
	"Kode unit tidak valid":       "Invalid unit code",
	"Operator tidak valid":        "Invalid operator",
	"PIN berupa 4 sampai 6 angka": "PIN must be 4 to 6 digits",
	"Tablet unit {0}":             "Tablet of unit {0}",
	"PIN salah. Coba lagi, atau hubungi pengawas kalau lupa PIN.":                 "Wrong PIN. Try again, or contact a supervisor if you forgot it.",
	"PIN salah, sisa {0} kali.":                                                   "Wrong PIN, {0} tries left.",
	"PIN salah {0} kali. Tunggu {1} detik lalu coba lagi, atau hubungi pengawas.": "Wrong PIN {0} times. Wait {1} seconds and try again, or contact a supervisor.",
}
