# Pertanyaan untuk Abel

Sumber: `docs/DESIGN.md` bagian 12. Bug yang ketemu di backend lama juga dicatat di sini: disalin apa adanya, diperbaiki setelah parity, atas keputusan Abel.

## Terbuka

- Q-1: tanggal PoC yang pasti dan modul apa saja yang wajib ada.
- Q-2: merek dan protokol GPS. Dibutuhkan sekitar 15 Desember untuk `cmd/ingest`.
- Q-4: data peta site asli dari klien.
- Q-5: berapa lama data telemetri mentah disimpan. Bawaan: 12 bulan.

## Sudah dijawab

- Q-3 (diputuskan 2 Des): Android memakai `Authorization: Bearer`, web tetap pakai cookie, tabel sesi sama (aturan 14). Bang Kholil perlu diberi tahu.

## Keputusan yang gua ambil tanpa nanya (cek, koreksi kalau tidak setuju)

Tahap 0 dan 1 (3 Des):
- Library boleh ditambah kalau dirawat, lisensinya aman, lebih baik dari tulis sendiri, dan lulus tes (sesuai pesan lu 2 Des). Kalau salah: satu library dibuang.
- `SESSION_SECRET` dibuang: login nanti pakai token acak di database, jadi tidak perlu secret. Kalau salah: tambah satu setelan.
- Migrasi disalin dari branch `dev` perspective-fms (yang sudah di-commit), bukan dari branch yang sedang dikerjakan. Kalau ada migrasi baru di sana, tinggal salin lagi (`scripts/check-migrations.sh` memberi tahu).
- Tes "Docker mati" disimulasikan, Docker lu tidak pernah dimatikan.
- Belum ada yang di-push ke GitHub (lokal dulu, sesuai pesan lu). Akibatnya CI belum pernah jalan di GitHub; dicek saat push pertama.
- Alat pembanding merekam jawaban dari demo yang jalan di laptop lu (port 3200). Efek sampingnya: log aktivitas demo bertambah baris login. Mulai Tahap 2 pakai salinan terpisah.
- Pesan validasi diterjemahkan ke kata-kata yang sama dengan Zod lama (Indonesia dan Inggris), karena pengguna lama melihat bahasa Indonesia.
- Bahasa pesan error hanya ikut cookie `fms_lang`, sama dengan backend lama. Android menyusul di Tahap 4.
- Empat header keamanan backend lama ikut dikirim backend baru.

Tahap 2 (3 Des):
- Data GPS tetap dihapus setelah 3 hari seperti worker lama; pemadatan 7 hari baru terasa kalau masa simpan diubah (lihat Q-5).
- Data awal profil wbn: jadwal fleet dan target shift ikut digeser ke hari ini supaya tidak basi.
- Data awal diambil dari branch `dev`; diambil ulang setelah branch `feat/wbn-adt-exc-only` di-merge.
- Hasil trigonometri boleh beda di digit sangat kecil (relatif 1e-12); label, kode, dan angka yang tampil harus sama persis. Port fdlibm (bit-sama lewat `cos` dan `atan2`) tidak dikerjakan kecuali satu vector membalik keluaran diskret. Kalau salah: satu paket tambahan.
- Seed menggeser SEMUA tanggal dan timestamp di kedua profil (bka dan wbn) kelipatan hari penuh dari jangkar fixture ke hari ini, bukan hanya jadwal fleet dan target shift. Alasannya aktivitas wbn (pesan, dispatch, alert, `unit_state_daily`) juga relatif waktu seed, dan satu aturan menjaga data tetap konsisten. Akibatnya tanggal histori wbn tidak lagi sama dengan tanggal di Excel klien (jumlah baris sama), dan data terbaru bisa berumur sampai 24 jam. Kalau salah: wbn dikecualikan, hanya dua tabel yang digeser.
- Akun developer dibuat oleh `fmsctl seed` dari `DEVELOPER_PASSWORD` (minimal 12 karakter, maksimal 72 byte), persis seperti seed lama. Kalau kosong dilewati dengan pesan. Fixture hanya berisi 5 `app_user`, akun developer tidak ikut di dalamnya. Hash bcrypt memakai cost 10 seperti `bcryptjs` lama (rencana sempat menulis 12). Kalau salah: ganti cost satu angka di `internal/seed`.
- `make setup` mengisi data hanya kalau database masih kosong (`fmsctl seed --if-empty`), jadi aman diulang. `make seed` dan `make reset` mengisi ulang dan menghapus data lama. Kalau salah: setup tidak mengisi data sama sekali.
- Di kasus yang kode lama melempar error atau berputar selamanya (misal titik NaN, langkah negatif, geometri kosong), kode Go mengembalikan nilai aman supaya worker tidak mati. Daftarnya ada di `docs/TODO.md` (allowlist parity Fase 3). Kalau salah: ganti jadi error, tapi worker bisa berhenti karena satu data buruk.
- Pembulatan yang melewati `jsmath` diberi penghalang `float64(x)` di pintu masuk, supaya kompiler arm64 tidak menggabungkan perkalian dan pengurangan jadi satu instruksi FMA (yang membuat `Round(5.05*10)` dapat 50, bukan 51 seperti JS). Perkalian yang dijumlahkan di luar `jsmath` dibungkus `float64(...)` satu per satu. Kalau salah: hasil beda satu di angka yang tepat di batas pembulatan, hanya di mesin arm64.
- Migrasi TimescaleDB memakai kebijakan columnstore 7 hari walau retensi telemetri 3 hari (Q-5): kebijakan tidak berbuat apa-apa sampai retensi diubah. Kalau salah: satu migrasi baru untuk menghapusnya.
- River (v0.51.2) berlisensi MPL-2.0, bukan MIT seperti tertulis di rencana. Dipakai tanpa diubah, jadi tidak ada kewajiban membuka kode kita. Kalau tidak setuju dengan lisensi itu: ganti antrean job (cari alternatif sebelum Fase 3).

Tahap 3 (3 Des, rencana):
- Perekam shift dan worker lama untuk pembanding dijalankan dari salinan `git archive dev` (seperti seeddump), bukan dari checkout repo lama, jadi lu tidak perlu pindah branch di perspective-fms. Kalau salah: perekam menolak jalan dan lu perlu checkout `dev`.
- Rekaman shift 5 Nov digeser hari penuh ke depan menyesuaikan jangkar data awal. Kalau salah: rekam ulang di tanggal lain.
- Ganti profil site di BE Go memuat fixture, bukan generator histori TS. Jumlah data sama; tanggal mengikuti aturan geser hari.
- Alert tanpa kunci dedupe bisa dobel kalau batch diulang sesudah crash: perilaku lama, disalin apa adanya, diperbaiki setelah parity.
- wbn direkam 2 jam dulu; rekaman satu shift penuh masuk TODO sebelum PoC.
- River tidak dipakai di Tahap 3: timer lama membaca state di memori, jadi tetap timer biasa supaya perilaku sama.
- Penulis database menganggap error 25006 (database read-only saat failover) dan 57014 (query dibatalkan batas waktu kita sendiri) sementara: dicoba ulang, antrean tetap. Kode lama tidak. Tanpa ini job itu dibuang diam-diam. Kalau salah: hapus dua kode itu dari `internal/dbwriter/writer.go`.
- Ganti status unit memakai SQL lama apa adanya. Kalau waktu ganti lebih tua dari interval yang masih terbuka, database menolak (23505), transaksi dibatalkan, lalu dicatat dan dilewati seperti kode lama (tidak dicoba ulang). Diperbaiki setelah parity atas keputusan lu.
- Retensi telemetri memakai jam simulasi, retensi log login (90 hari) memakai jam dinding, sama seperti timer lama.

## Beda yang disengaja dengan backend lama

- B-1 (3 Des, Task 7): path `/api/...` yang tidak ada dan metode yang salah. Backend lama: path yang butuh login dijawab 401 JSON `UNAUTHORIZED` kalau belum login (middleware jalan sebelum routing), 404 halaman HTML Next.js kalau sudah login atau path publik; metode salah dijawab 405 tanpa body. fms-be: 404 JSON `NOT_FOUND` (pesan "Alamat tidak ditemukan. Periksa URL yang dipanggil.") dan 405 JSON dengan header `Allow` (kode `BAD_REQUEST`, karena tujuh kode error tetap). Status sama, body JSON karena Android butuh JSON. Setelah auth dibuat (Tahap 2), path yang tidak ada di luar prefix publik harus dijawab 401 dulu bagi yang belum login, supaya sama dengan lama. Perlu dicatat di harness parity sebagai beda yang diizinkan (hanya body).
- B-2 (3 Des, Tahap 3): penulis database worker mencoba ulang error 25006 dan 57014 (lihat keputusan Tahap 3). Hanya terlihat saat database bermasalah; tidak masuk body API.
