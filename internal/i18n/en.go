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
	"Input tidak valid: diharapkan string, diterima null":      "Invalid input: expected string, received undefined", // re-rendered issue has no input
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

	// tablet work flow (Task 9, A:lib/i18n/en.ts:346-348, 1341-1371, 1457, 1467, 1760-1773, 1907-1911, 2882)
	"{0} poin ditandai X tanpa alasan. Tulis alasan tiap poin X dulu.":                     "{0} items marked X without a reason. Write a reason for every X item first.",
	"Isian P2H tidak cocok dengan formulir unit ini. Muat ulang tablet lalu isi lagi.":     "The P2H answers do not match this unit's form. Reload the tablet and fill it in again.",
	"HM awal {0} lebih kecil dari HM terakhir unit ini ({1}). Cek lagi angka di HM meter.": "Start HM {0} is lower than the last HM of this unit ({1}). Check the HM gauge again.",
	"HM akhir {0} lebih kecil dari HM awal ({1}). Cek lagi angka di HM meter.":             "End HM {0} is lower than the start HM ({1}). Check the HM gauge again.",
	"HM akhir {0} lebih kecil dari HM terakhir unit ({1}). Cek lagi angka di HM meter.":    "End HM {0} is lower than the last HM of this unit ({1}). Check the HM gauge again.",
	"Selisih HM {0} jam, padahal kerja {1} jam. Cek lagi HM meter, lalu konfirmasi.":       "HM difference is {0} h, but the shift ran {1} h. Check the HM gauge again, then confirm.",
	"Kirim P2H dulu sebelum form bugar selamat.":                                           "Send the P2H before the fit to work form.",
	"Form bugar selamat sesi ini sudah dikirim.":                                           "The fit to work form for this session was already sent.",
	`Centang "Saya menjawab dengan jujur" dulu`:                                            `Tick "I answered honestly" first`,
	"Status ini tidak bisa dipilih dari tablet":                                            "This status cannot be selected from the tablet",
	"Alasan tidak dikenal.":                          "Unknown reason.",
	"Alasan tidak cocok dengan status yang dipilih.": "The reason does not match the selected status.",
	"Pilih alasan standby atau delay dulu.":          "Select a standby or delay reason first.",
	"Unit masih breakdown. Status kembali ke Operasi setelah control room menyelesaikan perbaikan.": "The unit is still in breakdown. Status returns to Operating after the control room completes the repair.",
	"Kirim P2H dulu sebelum mulai kerja.":                                             "Send the P2H before starting work.",
	"Unit masih breakdown. Mulai kerja setelah control room menyelesaikan perbaikan.": "The unit is still broken down. Start work after the control room completes the repair.",
	"Unit sudah Operasi.":                                                  "The unit is already operating.",
	"Belum ada penugasan. Tunggu arahan dispatcher.":                       "No assignment yet. Wait for dispatcher instructions.",
	"Tulis kerusakannya dulu untuk breakdown Lainnya, minimal 3 huruf.":    "Describe the damage first for an Other breakdown, at least 3 characters.",
	"Ketik pesan saat unit berhenti. Saat jalan pakai tombol pesan cepat.": "Type messages when the unit is stopped. While moving, use the quick message buttons.",
	// zod's own English text where the old zodMessage fell back to it (custom texts with no en.ts entry, zod defaults)
	"Isi horse meter awal dulu":                                 "Invalid input: expected number, received undefined",
	"Isi horse meter akhir dulu":                                "Invalid input: expected number, received undefined",
	"Kunci tidak valid di record":                               "Invalid key in record",
	"Input tidak valid: diharapkan record, diterima undefined":  "Invalid input: expected record, received undefined",
	"Input tidak valid: diharapkan object, diterima undefined":  "Invalid input: expected object, received undefined",
	"Input tidak valid: diharapkan boolean, diterima undefined": "Invalid input: expected boolean, received undefined",
}
