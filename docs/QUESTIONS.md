# Pertanyaan untuk Abel

Sumber: `docs/DESIGN.md` bagian 12. Bug yang ketemu di backend lama juga dicatat di sini: disalin apa adanya, diperbaiki setelah parity, atas keputusan Abel.

## Terbuka

Pertanyaan terbuka sekarang ada di GitHub issues, label `question`: https://github.com/perspective-team/fms-be/issues?q=label%3Aquestion. Pertanyaan baru langsung dibuat sebagai issue, tidak ditulis di sini.

- Q-1 -> #5 (tanggal PoC dan modul wajib)
- Q-2 -> #6 (merek dan protokol GPS)
- Q-4 -> #7 (peta site asli)
- Q-5 -> #8 (lama simpan telemetri)

## Sudah dijawab

Jawaban Abel 11 Des 2026:

- Q-1, Q-2, Q-4, Q-5: masih terbuka (belum diketahui, peta menyusul). Dipindah ke issue #5 sampai #8.
- Q-P3-1: setuju saran. Rekaman 5 Nov tetap digeser kelipatan hari penuh ke sesudah jangkar fixture.
- Q-P3-2: setuju saran. Perekam dan runner worker lama jalan dari salinan `git archive dev`.
- Q-P3-3: oke apa adanya. Ganti profil site di worker Go memuat fixture, generator histori TS tidak diport.
- Q-P3-4: perbaikan disetujui. Diperbaiki di PR #31 (`fix/alert-dedupe`): alert worker idle, BBM tamper, geofence, offline dan hm_missing ditulis sekali per jenis + unit + waktu kejadian (indeks unik `alert_worker_once_key`, migrasi `20261211083907_fmsbe_alert_dedupe`), ulangan batch tidak menulis dan tidak publish.
- Q-P3-5: setuju saran. wbn 2 jam dulu, satu shift penuh sebelum PoC: issue #13.
- Q-P4-1: setuju saran. Android pakai header `X-FMS-Client: android` (D-P4-3). Kirim panduan ke Bang Kholil: issue #26.
- Q-P4-2: setuju saran. Request Bearer memilih bahasa lewat `Accept-Language` (D-P4-5).
- Q-P5-2: setuju saran. `DEMO_PANEL_ENABLED` bawaan `true` untuk demo, isi `false` di server klien sungguhan: issue #27.
- Q-P5-3: setuju saran. Parity Excel membandingkan nilai sel saja (D-P5-3).
- Q-P5-4: setuju saran. Backend lama beku lunak sampai gerbang Task 29 (route API, `server/modules`, worker, `packages/{shared,domain,db}`, migrasi, seed); kerja UI bebas. Gerbang itu sudah lulus 10 Des.
- Q-P5-5: setuju. Entri baru `parity/allow.yaml` dari T25 (`updatedAt` geofence), C4b (2 `createdAt` overlay), T27 (`ui:events` `$[*].data.ts` di `demo-j-run-blast`).
- Q-P5-6: setuju. Pengecualian `parity/tables.yaml`: `geofence.created_at`, `geofence.updated_at`, `site_overlay.created_at`, `site_basemap.created_at`, `site_basemap.updated_at`.
- Q-P5-7: setuju saran. `PARITY_NOW` dibiarkan sampai gerbang Task 29; gerbang sudah lulus, jadi pindah jam parity sekarang issue #25.
- Q-P5-8: setuju saran. Release `replay-2026-12-03` belum ada, jadi dibuat 11 Des (prerelease, bukan latest, target `main`) dengan aset `bka-2026-11-05-DS.interp.ndjson.gz` (SHA-256 cocok dengan `.sha256`). `make replay-data` lulus.

Sebelumnya:

- Q-P4-3 (6 Des): target 14 Des hanya untuk Fase 4. Untuk Fase 5 sampai 7 Abel: kerjakan sebanyak mungkin, tanpa tanggal (Q-P5-1).
- Q-P4-4 (6 Des): Abel pilih cara yang proper. `httpx.Locale` membaca `Accept-Language` juga kalau ada `X-FMS-Client: android` (tanpa cookie `fms_lang`; cookie tetap menang), jadi layar login Android bisa Inggris. `docs/api/tablet-android.md` dan `openapi.json` sudah disesuaikan (Task 2 Fase 5).
- Q-P4-5 (6 Des): Abel oke, kode keluar `make parity` dibiarkan. Hilang sendiri di gelombang 3 Fase 5: handler units, alerts dan access sudah diport dan case contohnya diganti. Gerbang akhir (10 Des) 0 beda.
- Q-P5-1 (6 Des): tanggal Fase 5: tidak ada tanggal, kerjakan sebanyak mungkin (sama dengan Q-P4-3).

- Q-3 (diputuskan 2 Des): Android memakai `Authorization: Bearer`, web tetap pakai cookie, tabel sesi sama (aturan 14). Bang Kholil perlu diberi tahu. Panduannya sudah ada: `docs/api/tablet-android.md`; daftar endpoint: `docs/api/openapi.json` (belum dikirim ke Kholil).

## Keputusan yang gua ambil tanpa nanya (cek, koreksi kalau tidak setuju)

Tahap 0 dan 1 (3 Des):
- Library boleh ditambah kalau dirawat, lisensinya aman, lebih baik dari tulis sendiri, dan lulus tes (sesuai pesan lu 2 Des). Kalau salah: satu library dibuang.
- `SESSION_SECRET` dibuang: login nanti pakai token acak di database, jadi tidak perlu secret. Kalau salah: tambah satu setelan.
- Migrasi disalin dari branch `dev` perspective-fms (yang sudah di-commit), bukan dari branch yang sedang dikerjakan. Kalau ada migrasi baru di sana, tinggal salin lagi (`scripts/check-migrations.sh` memberi tahu).
- Tes "Docker mati" disimulasikan, Docker lu tidak pernah dimatikan.
- Belum ada yang di-push ke GitHub (lokal dulu, sesuai pesan lu). Akibatnya CI belum pernah jalan di GitHub; dicek saat push pertama.
- Alat pembanding merekam jawaban dari demo yang jalan di laptop lu (port 3200). Efek sampingnya: log aktivitas demo bertambah baris login. Mulai Tahap 2 pakai salinan terpisah.
- Pesan validasi diterjemahkan ke kata-kata yang sama dengan Zod lama (Indonesia dan Inggris), karena pengguna lama melihat bahasa Indonesia.
- Bahasa pesan error hanya ikut cookie `fms_lang`, sama dengan backend lama. Android menyusul di Tahap 4 (diganti D-P4-5, 5 Des: untuk request Bearer tanpa cookie `fms_lang` dipakai `Accept-Language`).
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

Tahap 3 (3 Des, saat pengerjaan, keputusan pengendali):
- Jam replay melangkah ke tiap waktu jatuh tempo satu per satu (urutan daftar kalau sama), callback dijalankan berurutan, dan `Date.now()` di dalam callback sama dengan waktu jatuh temponya. Worker Go meniru ini dan mengosongkan antrean writer sebelum membalas `ok`. Ini paling dekat dengan waktu produksi dan bisa diulang di dua sisi, tapi replay jadi lambat (satu shift sekitar 2 jam per sisi). Kalau salah: langkah jam dibuat lebih kasar, lebih cepat tapi beda dari produksi.
- Perintah compose replay selalu menyebut nama dua layanan (`make replay-up`). `docker compose --profile replay up` polos dari folder lain membuat ulang Postgres bersama.
- Event yang di worker lama terbit di dalam job writer di worker Go terbit lewat `dbwriter.Defer`: sesudah commit, dibuang kalau rollback, satu kali walau job diulang. Worker lama tidak memakai transaksi, jadi event selalu menyusul data yang sudah tersimpan. Akibatnya publish ganda saat commit diulang hilang; di kasus commit sebagian lalu gagal, event tidak terbit padahal di lama terbit (tidak muncul di replay, kegagalan tidak disuntikkan). Kalau salah: terbitkan langsung di dalam job (balik ke perilaku lama, risiko event untuk data yang batal).
- `alert.ResolveByRef` dan `alert.ResolveOpen` mengembalikan baris diurut `id`; SQL lama tanpa `ORDER BY` (urutan fisik tabel). Hanya terlihat kalau satu referensi punya beberapa alert terbuka sekaligus. Kalau salah: hapus `ORDER BY`, urutan jadi bergantung rencana query.
- `alert.ResolveOpen` dengan actor kosong ditulis `system`; TS menyimpan kosong, tidak terjangkau (actor event ops wajib berisi).
- `jsjson.Object` membaca JSON dengan menjaga urutan key, supaya `worker:state` yang dibaca ulang tidak berubah urutannya. Kalau salah: urutan key mengikuti `map` Go, byte `worker:state` beda dari lama.
- `parity/worker-allow.yaml` mulai dengan dua baris: `audit_log.ts` dan `dispatch_order.created_at` (kolom yang diisi `now()` oleh database, tidak diisi worker). Yang lain wajib alasan dan persetujuan lu.
- Saat worker pindah ke mode live, rollup jalan sebelum batch pertama dan KPI sesudahnya, karena di TS `kpiTick` menunggu `simNow` dulu sehingga batch itu sudah terproses. Kalau salah: KPI pertama dihitung tanpa batch live dan replay menunjukkan beda.
- Worker Go memegang kunci advisory Postgres supaya hanya satu yang aktif (worker TS tidak punya). Kunci hilang: tidak ada tulis dan tidak ada ACK lagi, worker berhenti. Worker kedua menunggu dan mencoba tiap `WORKER_LOCK_RETRY`. Kalau salah: hapus `internal/worker/lock.go`, tapi dua worker bisa memproses stream yang sama.
- Ganti profil site dikerjakan di dalam proses worker (satu transaksi `seed.Load`, lalu `ClearRedis`), bukan proses anak seperti TS. Terkait Q-P3-3.
- `worker:state` byte sama dengan lama sampai ke `suspect_if` di aturan ritase dan `loaderUnitId` yang tiga keadaan (tidak ada, `null`, id); itu ketemu di replay 1 jam dan diperbaiki. Enam key opsional di `LiveUnit` (`simOperatorId`, `sessionOperatorId`, `noOperator`, `leftLoadedAlertAt`, `fatigueAlertAt`, `bdEngineS`) tetap berurutan tetap, sedangkan TS memakai urutan pertama diisi; `worker:state` hanya dibaca worker sendiri dan dibandingkan sebagai JSON terurai, jadi tidak terlihat. Kalau salah: simpan urutan pengisian per unit.
- Di bawah `-race` (yang dipakai `make check`) tes replay interpreter hanya membandingkan 150.000 sampel pertama bka dan melewati wbn dan sim-check, karena replay penuh lewat batas waktu 10 menit. Replay penuh jalan di `go test ./internal/interp/` polos. Kalau salah: naikkan `-timeout` di Makefile, `make check` jadi lebih lama.
- Beda kecil worker Go dari TS yang dicatat saat review: waktu simulasi dibaca hanya sebagai RFC3339 (simulator hanya menulis itu); entri stream tanpa field `d` dianggap rusak (TS memakai field pertama); error di kelanjutan timer offline dan dispatch dicatat di log (TS jadi unhandled rejection); `cmd:worker` baru dilayani sesudah retry flush selesai; `PUBLISH` menunggu balasan maksimal 5 detik (TS tidak menunggu) dan hanya mencatat gagal. Kalau salah: ubah satu per satu, tidak ada yang mengubah angka.
- Rollup (ringkasan status harian dan jejak per jam) dan retensi (hapus telemetri lama lalu `ANALYZE`) di jam dinding (produksi) jalan di goroutine sendiri, seperti `void` di TS, supaya loop konsumsi tidak berhenti. Diukur 4 Des di database dev (fixture bka 30 hari plus 2.764.800 baris telemetri sintetis, 40 unit tiap 5 detik selama 4 hari): rollup pertama 19,2 detik (`RefreshStateDaily` 0,56 detik, `RefreshTrailHourly` 26 jam 18,6 detik), rollup berikutnya 0,11 detik; retensi pertama 14,6 detik (hapus 691.160 baris), retensi per jam 10,3 detik (hapus 28.800 baris); KPI 0,18 sampai 0,46 detik, jadi KPI tetap di loop. Penjaga `rolling` tetap dipasang dan dilepas di goroutine worker. Jam manual (replay) tidak berubah, semua tetap berurutan. Kalau salah: kembalikan ke loop, worker berhenti memproses telemetri belasan detik tiap jam.
- Beda kecil tambahan dari review akhir: id yang memuat surrogate UTF-16 tunggal (misal `\ud800` di JSON) dibaca jadi U+FFFD, sama seperti UTF-8 rusak; JS menyimpan surrogate itu apa adanya. Tidak ada id seperti itu di data asli.
- Untuk daftar sisa kecil per paket lihat issue #16 dan #17.

Tahap 4 (5 Des):
- D-P4-1 Sesi: satu tabel baru `auth_session`. Token = 32 byte acak, base64url, disimpan sebagai SHA-256. Berlaku 13 jam. Sesi tablet juga butuh `operator_session` yang masih terbuka; sesi control membaca role dan `is_active` dari `app_user` di tiap request, seperti lama. Kalau salah: ganti ke cookie tersegel seperti iron-session (butuh `SESSION_SECRET` lagi).
- D-P4-2 Cookie: nama `fms_session` dan `fms_tablet`, atribut seperti iron-session (HttpOnly, SameSite=Lax, Path=/, Secure dari `COOKIE_SECURE`, Max-Age = TTL dikurangi 60 detik). Isi cookie beda dari lama; parity hanya membandingkan nama dan atribut.
- D-P4-3 Token Android: `POST /api/tablet/login` menambah `token` di data hanya kalau ada header `X-FMS-Client: android` (huruf besar kecil tidak dibedakan, lihat B-6). Tanpa header, body sama persis dengan lama. Alasan: token di body bisa dibaca JS browser dan itu membatalkan HttpOnly di web. Kalau salah: jalur terpisah `POST /api/tablet/token` (Q-P4-1).
- D-P4-4 Bearer: `Authorization: Bearer` diterima di semua endpoint yang menerima cookie sejenis; kalau dua-duanya ada, Bearer menang. Logout dan akhir shift mencabut token yang dipakai request. Kalau salah: hanya cookie yang dibaca.
- D-P4-5 Bahasa: cookie `fms_lang` dulu; kalau tidak ada dan request membawa Bearer, tag utama `Accept-Language` (`en` = Inggris, selain itu Indonesia). Request web tidak berubah. Kalau salah: setelan bahasa per operator (Q-P4-2).
Tahap 5 (8 Des):
- D-P5-1 Migrasi `20261203000000_fmsbe_timescaledb.sql` diganti nama jadi `20261203000001_fmsbe_timescaledb.sql`. Alasannya: repo lama menambah `20261203000000_waste_ton_unit.sql` dengan angka sama, dan dbmate hanya memakai angka depan sebagai versi. Dengan nama lama, database lama saat cutover sudah punya versi `20261203000000` (dari waste), jadi migrasi TimescaleDB dilewati diam-diam. Akibatnya: database lokal fms-be yang sudah pernah migrate perlu `make reset` (versi 20261203000000 tercatat sebagai timescale, waste tidak jalan). Belum ada fms-be yang dideploy, jadi tidak ada server yang kena. Kalau salah: kembalikan nama dan salin migrasi waste dengan nama `_fmsbe_` (tapi cutover tetap kena).
- D-P5-2 Aturan material ikut dev lama 549a1e8: waste boleh BCM atau TON, WMT tetap khusus product. Data site WBN disinkron ulang dari dev lama (`tools/sitedata/sync.sh`).
- D-P5-10 Catch-up dev lama (rencana: `.superpowers/sdd/2026-12-06-phase-5-domains/catchup-plan.md` di worktree fms-be-p5). Image parity lama ternyata dibangun dari `f185bc0` (2 Des), jadi semua perubahan sampai `09a6923` (7 Des) belum terbukti parity. Ada 18 handler baru (168 dikurangi 150) yang belum ada di Go (basemap, overlay, tile peta, peta site/tablet, assign unit dan batal order), jadi target gerbang akhir jadi 168 handler, bukan 150. Keputusan sementara:
  - Dua migrasi lama (`20261204000000_site_map_import`, `20261206000000_unit_assign`) disalin apa adanya. Itu skema lama, bukan skema baru.
  - mapconv tidak diport ke Go: pakai image mapconv lama (dikunci digest), seperti simulator. Port ke Go setelah gerbang Fase 5 kalau repo lama dipensiunkan.
  - File tile (MBTiles, SQLite) dibaca pakai `modernc.org/sqlite` (Go murni, tanpa cgo, cocok image statis).
  - Tile peta: cek sesi ke database plus cache 30 detik. Lama cuma membuka segel cookie, jadi sesi yang sudah logout masih bisa ambil tile sampai 13 jam; di Go dapat 401 sesudah jendela cache. Beda yang disengaja ini ditulis sebagai komentar di akhir `parity/allow.yaml`, bukan entri: allow list tidak bisa menyatakan beda status, dan tidak ada case yang memicunya. Hanya cookie seperti lama, Bearer menyusul.
  - Keanehan lama disalin apa adanya: `GET /api/site/basemaps` menulis status `MISSING_FILE` dan publish saat dibaca, order baru diam-diam membatalkan `next_dump` yang sedang menunggu.
  - Image simulator dan mapconv dibangun ulang dari `09a6923`.
  - Deploy mapconv (C7, 10 Des): compose memakai `pull_policy: never` supaya image lokal tidak diam-diam ditimpa; di server isi `MAPCONV_PULL_POLICY=missing` supaya image ditarik kalau belum ada. Image lokal dibangun dengan `make mapconv-build`.
- D-P5-15 Catch-up ke lama `1b7ae31` (merge `dev` lama `cb54d43`, 12 Des; cabang `feat/catchup-1b7ae31`, gabungan `feat/catchup-site-editor` dan `feat/catchup-trail`). Image parity lama `fms-parity-old-web:cb54d43` (sama dengan `:current`). Handler jadi 170 (plus `POST /api/site/road-nodes` dan `PATCH /api/site/road-nodes/{id}`). Keputusan dan keanehan lama yang disalin:
  - Laporan produksi, per fleet dan ritase ikut lama `9834d03`: kunci loading front (`load_geofence_id`), bukan excavator. `loaderUnitId`/`excavators` di JSON diganti `fleetName`, `frontName` dan `fronts`; kolom Excel `Front loading`.
  - Seed lama tidak punya excavator lagi. Case parity yang memakai `EX-*` dipindah ke unit yang masih ada (`DZ-01`, `DZ-02`, `WT-01`, `FT-01`), login tablet loader jadi `DZ-01`, foto operator jadi `OPR-1035`. Guard `UNIT_LOADER_ACTIVE` hanya dites di Go (`internal/master/admin_test.go`), di parity unit itu sudah 404.
  - Jalur ganti loader (`ReplaceFleetLoader`) tidak bisa dicapai lagi dari seed lama, jadi tidak dites parity. Jalur kembali (`POST /api/dispatch/replace/return`) dites lewat riwayat buatan tangan (`replacements-21`, dibersihkan `replacements-22`).
  - Disalin apa adanya: `chat_control.sql` broadcast ke `ui:unit:null`; editor geofence `patch.materialCode ?? cur` (null tidak menghapus material); "ID simpul tidak valid" tetap Indonesia di EN (regex, kamus zod lama); jendela trail yang salah dijawab `Invalid input` di EN (refine tanpa terjemahan, pola `refineIssue`).
  - Tes `kpi_test`: asersi lama "loader rusak" tidak berlaku di seed tanpa excavator; tes Go bercabang kalau fleet tidak punya loader (`LoaderID` nil).
  - Commit lama sesudah `cb54d43` (dev lama sampai `2258cc9e`) tidak diport di sini; itu kerja cabang `fms-be-c2-*`.

Tahap 5 (rencana 6 Des, keputusan di `docs/superpowers/plans/2026-12-06-phase-5-domains.md`). Nomor D-P5-1 dan D-P5-2 di rencana sudah terpakai di atas, jadi di sini jadi D-P5-13 dan D-P5-14; D-P5-3 sampai 9 sama dengan rencana (dirujuk di kode):
- D-P5-13 (rencana D-P5-1) Kamus pesan: seluruh kamus lama (`EN`, `EN_DATA`, `EN_PATTERNS`) dibuang ke `internal/i18n/data/en.json` oleh script (`tools/i18n/sync.sh`), bukan disalin tangan per handler. `internal/i18n/en.go` hanya teks khusus fms-be. Alasan: 21 task domain akan mengedit satu map dan ada teks yang terlewat.
- D-P5-14 (rencana D-P5-2) Semua kode error Fase 5 (72) ditambah sekaligus di Task 2, dengan status sesuai panggilan `AppError` lama.
- D-P5-3 Parity Excel membandingkan nama dan urutan sheet, nilai mentah dan tipe tiap sel, `Content-Type` dan `Content-Disposition`. Gaya, lebar, font, merge, freeze pane dan metadata tidak dibandingkan; dikunci tes unit `internal/xlsx`.
- D-P5-4 DXF: lama pakai npm `dxf-parser`; Go menulis pembaca sendiri untuk bagian yang dibaca (`INSERT`, `POINT`, `TEXT`, `MTEXT`), dibuktikan vector `dxf` dari `parseDxf` lama.
- D-P5-5 Upload dibaca sebagai `RawBody` plus `mime/multipart` stdlib, supaya semua kode dan teks error ukuran dan file lama tetap sama.
- D-P5-6 Ganti profil site di parity: harness juga subscribe `cmd:worker`. Sejak repo lama `e8817d3e` ganti site dari web dikunci (satu database per site): `POST /api/settings/site-profile` selalu 409 (`SITE_PROFILE_LOCKED`, atau `SITE_PROFILE_ACTIVE`), jadi handler ini tidak punya jawaban 2xx lagi dan gate `* /api/*` harus mengecualikannya. Kode `SITE_PROFILE_BUSY` dan `WORKER_OFFLINE` dihapus.
- Satu database per site (kejar-ketinggalan ke `2258cc9e`): api cuma mengambil yang perlu untuk menjalankan site yang sudah dipilih, yaitu `FMS_SITE` (subfolder peta dan penjaga seed) dan `FMS_BRAND`. Perintah pindah site (`make site`, `APP_DB`) tidak diport, menunggu desain multi-site.
- D-P5-7 Case demo di `parity/cases/zz-demo/`, jalan paling akhir, karena reset demo menulis ulang baris yang dibaca case lain.
- D-P5-8 Gerbang per gelombang: implementer tidak menjalankan stack parity (satu stack, port tetap). Controller menggabung, menjalankan gerbang, dan mengembalikan beda ke task pemilik handler.
- D-P5-9 `GET /api/units` dan `/api/units/{id}` membaca key `live:*` yang sama dengan lama; stack parity mendapatnya dari `parity/live-fixture.json`, jadi nilai live sama dengan sendirinya.

Tahap 4 (stack parity):
- D-P4-6 Stack parity: dua backend di database yang di-seed dari fixture sama dengan `--now` sama, `sim:clock` dikunci (`paused=1`), key `live:*` sama dari fixture, tanpa worker dan simulator. Event tablet ke `evt:ops` tidak diproses di kedua sisi, jadi sama dengan sendirinya; sisi worker sudah dijaga replay gate Fase 3. Kalau salah: jalankan worker di kedua sisi (jauh lebih berat dan sulit dibuat sama).

## Bug backend lama yang disalin di Tahap 3

Disalin apa adanya (parity dulu), tidak diperbaiki sebelum lu putuskan. "Kalau salah" berarti: kalau lu mau diperbaiki, ini langkahnya.

- Alert tanpa kunci dedupe dobel kalau batch diulang sesudah crash (Q-P3-4). Sudah diperbaiki 11 Des (lihat Q-P3-4 di Sudah dijawab).
- Siklus yang diulang sesudah crash: baris sudah ada (`ON CONFLICT DO NOTHING`), tapi `rit` di memori naik lagi dan `dispatch.onCycle` dipanggil lagi, sedangkan event dan `lastCycleId` dilewati. `rit` dan state dispatch menghitung siklus itu dua kali. Kalau salah: naikkan `rit` hanya kalau baris benar-benar baru.
- Entri tetap pending dan dibaca ulang saat worker dimulai ulang, sama seperti `main.ts` lama, kalau: konfirmasi (XACK dan `worker:state` dalam satu MULTI) gagal sesudah flush berhasil, membaca jam simulasi (`siteClock`) gagal, atau `HandleOps` gagal di tengah batch (sebagian batch sudah diproses di memori). Kalau salah: coba ulang MULTI sebelum membaca batch berikutnya dan proses ulang batch yang gagal di tempat.
- Pindah kunci worker: worker yang kehilangan kunci baru tahu di ping berikutnya (tiap 1 detik, sampai sekitar 6 detik kalau ping menggantung). Di jendela itu worker cadangan sudah bisa membaca ulang entri pending, jadi satu batch bisa diproses dua kali. Akibatnya sama dengan kelas duplikat crash replay di atas (alert tanpa kunci dedupe, `fuel_hourly`, `rit`). Kalau salah: cek kunci sebelum tiap tulis (lebih lambat) atau perbaiki kelas duplikat itu.
- Sesi tablet yang kedaluwarsa: kalau `cmd:sim` gagal terbit, alert `hm_missing` untuk sesi itu tidak pernah dibuat (sesi sudah tertutup, tidak ada coba ulang). Kalau salah: buat alert sebelum publish.
- BBM `fuel_hourly` dijumlah dua kali untuk batch yang diulang sesudah crash (upsert tambah): terlihat di crash replay, 40 baris dan `fuelUsedL` serta `fuelRatio` di event `kpi`. Kalau salah: simpan penanda batch yang sudah dihitung.
- `weather_changed` tidak punya kunci unik: diulang sesudah crash, menutup interval lalu membuka interval nol detik yang dobel. Kalau salah: tambah kunci unik supaya ulangan tidak membuka interval baru.
- `breakdown_updated` (tahap) terbit walau UPDATE tidak mengenai baris apa pun (breakdown sudah selesai), jadi UI bisa menerima tahap basi. Kalau salah: terbitkan hanya kalau ada baris yang berubah.
- `breakdown_reported` dengan `breakdownId` dari web: tidak ada insert, tapi alert breakdown baru dibuat tiap diulang saat `seenOps` hilang (alert tanpa kunci dedupe). Dengan id kosong, ulangan kena `ON CONFLICT` dan tidak membuat alert.
- `breakdown_reported` mencatat status `breakdown` lewat `transition`, bukan `effective`, jadi unit yang sedang offline mendapat interval breakdown selagi offline. Kalau salah: lewat `effective`.
- `breakdown_updated` selesai: perubahan status di memori (S06, S14, Operasi) dan pembersihan `bdEngineS` terjadi saat antre, walau job lalu tidak menemukan breakdown terbuka.
- Job login dan logout sesi simulasi mengubah `u.simOperatorId` di dalam job writer; kalau transaksi di-rollback, perubahan itu tidak dibatalkan.
- Pesan isi BBM memakai `Math.round(consumed ?? 0)`: `?? 0` tidak pernah terpakai. Kategori breakdown yang tidak dikenal membuat INSERT gagal di foreign key dan job error (gagal satu batch).
- Cabang mati saat memilih payload siklus (`status === 'valid' ? (measured ?? nominal) : (measured ?? nominal)`); `payload_source ?? 'nominal'` menyimpan string kosong di TS, Go menganggap kosong sebagai tidak ada (tidak terjangkau).
- Perbandingan daftar unit saran dispatch memakai `.join()` dengan koma, jadi id unit yang memuat koma bisa dianggap sama. Aman dengan id asli. Go meniru; `passModels` menganggap `specs.passes` yang bukan objek sebagai kosong (JS `Object.keys` mendaftar indeksnya), aman karena data seed selalu objek.
- `restore()` interpreter menyimpan referensi ke objek zona milik snapshot, yang lalu diubah. Tidak ada efek fungsional (snapshot dibuang). Entri stream tanpa field `d` dibaca dari `fields[0]` di TS.
- SQL KPI lama tanpa `ORDER BY` di beberapa tempat (baris standby hujan, `sum(s.seconds)`, rentang cuaca dengan `started_at` sama): jumlah float bergantung rencana query, jadi dua sisi bisa beda di digit terakhir. Belum terlihat di replay bka.
- `context.ts` lama memilih material bawaan dengan `localeCompare`, bukan urutan kode. Go meniru dengan perbandingan ICU untuk ASCII.
- `/api/stream`: tanpa sesi login dijawab 401 dalam bahasa request (proxy lama menjawab lebih dulu). Pesan 401 selalu Bahasa Indonesia hanya untuk user nonaktif yang masih punya sesi (controller lama, `toErrorResponse` jalan di luar `handle()` dan `runWithLocale`) dan untuk `/api/tablet/stream`. Go meniru keduanya (`internal/live/stream.go`).

## Bug backend lama yang disalin di Tahap 4

- Login tablet dengan operator yang tidak ada: tidak ada bcrypt palsu, jadi jawabannya lebih cepat daripada operator yang ada dengan PIN salah (lama sama, bisa dipakai menebak id operator lewat waktu jawab). Go meniru. Kalau salah: bandingkan dengan hash palsu seperti login control room.
- Jalan peta tablet: graf jalan untuk langkah belok (`/api/tablet/state`, `haulSteps` dan `retSteps`) selalu memakai proyeksi `SITE_ORIGIN` bka, juga untuk profil wbn. Go meniru (`geo.SiteOrigin`). Kalau salah: ikut origin profil site.
- `GET /api/tablet/stream`: 401 selalu Bahasa Indonesia walau `fms_lang=en` (sama seperti `/api/stream` untuk user nonaktif). Go meniru.
- P2H: hitungan X tanpa alasan dicek sebelum cek kirim ulang, jadi kirim ulang dengan alasan kurang tetap 400. Status `operating` saat unit sudah operating tidak melakukan apa-apa dan menjawab `{status, reasonCode: null}` tanpa `acknowledgedAt`. Disalin apa adanya.
- Catatan breakdown lebih dari 500 karakter: baris breakdown disimpan dulu, baru dijawab 400 (event `breakdown_reported` ditolak skema zod sesudahnya). Go meniru (Task 7b).
- Batas login: login yang kena batas (429) menulis baris audit dengan pelaku kosong, dan baris audit login yang berhasil tidak lewat `auditSafe` (gagal tulis audit membuat login gagal). Go meniru (Task 6).
- Logout menjawab 500 kalau database atau pencabutan sesi gagal. Go meniru.
- `touchTablet` dengan Redis mati: `requireTablet` lama menunggu `touchTablet` tanpa `catch`, jadi error Redis menjadi 500 (dicek di `tablet.service.ts` lama, branch `dev`). Go sama (`auth.Store.TouchTablet` mengembalikan error). Hanya timer 60 detik di stream tablet lama yang menelan errornya (`.catch(() => {})`).
- Teks validasi Inggris dari zod selalu berakhir "received undefined": `zodMessage` lama menyusun ulang teks dari isu yang sudah jadi, yang tidak punya `input`. Go meniru lewat `httpx.invalidType`.
- HM tablet (lama `2258cc9e`): angka yang diketik sama dengan HM sistem dicatat sebagai `system`, bukan `operator`. HM akhir yang kosong diisi dari HM awal operator berikutnya, tapi tidak untuk sesi yang ditutup karena `logout` atau `repaired`, padahal komentar lama bilang diisi. Go meniru.
- `GET /api/alerts` dengan filter status yang belum selesai saja (`open`, `acknowledged`, `in_progress`) mengabaikan periode seluruhnya, juga batas "sampai sekarang". Go meniru.
- `POST /api/auth/logout` tanpa sesi control yang hidup menjawab 401 UNAUTHORIZED tanpa cookie (proxy lama). Bearer tablet yang dikirim ke sini dibiarkan dan juga dapat 401.

## Bug backend lama yang disalin di Tahap 5

Dari laporan task T1 sampai T27 dan catch-up C0 sampai C7 (6 sampai 10 Des). Disalin apa adanya sampai lu putuskan. T1, T2, T4, C5, C6 dan C7 tidak mencatat bug lama.

T3 (periode laporan):
- Query dibaca seperti `Object.fromEntries(searchParams)`: key dobel, yang terakhir menang; nilai kosong tetap dihitung nilai (`?period=` dan `?from=` jadi error validasi).
- Teks refine bilang "92 hari", padahal aturannya `0 <= days < 92`, jadi jarak from ke to paling jauh 91 hari.

T5 (dispatch board dan order):
- `GET /api/dispatch/orders` mengembalikan board, bukan daftar order.
- Tolak saran jalan sebagai dua statement tanpa transaksi (putuskan dulu, baru alert-nya di-resolve).
- `fleetId: null` pada `assign_fleet` untuk truk yang tidak punya fleet dijawab 409 "sudah di fleet itu".
- `nodeId: ""` tidak disimpan di `target`, tapi tetap dikirim ke simulator sebagai `""`.
- Di set fleet, truk yang ditolak zod dilewati dengan teks generik.
- Id order dibaca dengan aturan JS `Number`, jadi `1e3` dan ` 42 ` diterima.

T6 (laporan produksi, BBM, safety, statistik breakdown):
- `productionHourly` dan `ritaseHourlyByFleet` cuma `ORDER BY 1`, jadi urutan baris di jam yang sama ikut rencana query.
- Urutan key objek status dan `seconds` ikut urutan baris dari database (hash aggregate).
- `GET /api/production/cycles` tanpa `unit` berkata "received null" (Inggris selalu "received undefined"); `unit` dicek sebelum periode.
- `stripRatio` dan `fuelRatio` menghitung semua material non-waste sebagai produk.
- Patch overspeed: catatan yang kosong sesudah di-trim disimpan `''` (bukan null), dan `''` juga jadi catatan alert-nya.
- Publish yang gagal sesudah commit tetap dijawab 500, padahal data sudah tersimpan.

T7 (operator, foto, absensi):
- Tipe foto dibandingkan peka huruf besar kecil, dipotong di `;`, lalu di-trim; panjang yang dideklarasikan dicek sebelum ukuran asli.
- `NIK_TAKEN` hanya dari error saat tulis, jadi 404 operator yang tidak ada menang duluan.
- `attendanceRaw` tanpa `ORDER BY`, jadi baris dengan unit dan nama sama ikut urutan database.
- `shiftByDate` untuk tanggal yang shift-nya tidak ada di jadwal jadi 500.

T8 (breakdown control room):
- `resolve` tidak menyentuh barisnya (yang menutup worker), dan `note` saat resolve divalidasi lalu diabaikan.
- `start_repair` juga menulis aktivitas alert `assigned` (tanpa catatan).
- Resolve breakdown yang sudah resolved dijawab 409, tapi resolve kedua untuk baris `in_repair` publish lagi.
- Catatan kosong atau cuma spasi disimpan `''`, bukan null.
- Id gaya `Number("0x10")` diterima (`z.coerce.number()`).

T9 (chat control room dan broadcast):
- `POST /api/conversations/{id}/read` tidak cek percakapan ada, jadi id yang tidak ada dijawab `{read: 0}`.
- Broadcast membaca penerima sebelum insert, di luar transaksi.
- Kirim ulang broadcast dengan `clientId` sama mengembalikan pesan lama plus jumlah penerima sekarang, tanpa publish.
- Query target broadcast tanpa `ORDER BY`, jadi urutan publish ke unit ikut database.

T10 (settings, site profile, layout, cuaca):
- `GET /api/map/layout` terbuka tanpa login (daftar publik `proxy.ts`).
- Jendela sibuk 30 menit ganti profil pakai jam dinding (`Date.now()`), bukan jam simulasi.
- `RequestSwitch` tidak atomik (GET job, cek sibuk, SET job, PUBLISH terpisah), jadi dua developer yang klik bersamaan bisa sama-sama lolos.

T11 (jadwal shift):
- Teks "Format jam HH:MM, contoh 06:00." dapat titik tambahan dari template, jadi berakhir `..` (ID dan EN).
- Kalau `afterChange` gagal membaca jadwal, jawabannya 500 padahal sudah commit.

T12 (material):
- Pesan zod yang sudah berakhir titik dapat titik kedua dari template ("diawali huruf..").
- Katalog Inggris menulis jamak yang salah ("1 fleets", "2 loads").
- Create dengan kode yang dibuat request lain di antara cek `exists` dan INSERT kena PK (500); payload yang dibulatkan jadi 0.00 kena CHECK (500).
- Densitas lebih dari 3 desimal dibulatkan diam-diam.
- `usageOf` menjalankan query pemakaian semua material hanya untuk membaca satu.
- `modelsWithPayload` sebelum dan sesudah tidak dikunci, jadi dua edit bersamaan bisa sama-sama lolos cek payload terakhir.
- Daftar mengurutkan payload pakai `localeCompare`, tapi `nominalPayload` pakai urutan SQL (model, sort, code).

T13 (master data):
- Pesan kustom yang berakhir titik dapat titik kedua ("Pilih kategori..").
- Create key yang dibuat request lain di antara cek `exists` dan INSERT jadi 500; `hm_start` dibulatkan diam-diam oleh `numeric(10,1)`.
- `expectUpdatedAt` yang lolos regex ISO tapi tidak bisa dibaca JS jadi 409 `MASTER_STALE`.
- `overview` dan semua daftar tanpa pagination; `devices` tetap membawa key lama yang tidak dikenal.
- Unit dengan beberapa `fleet_assignment` terbuka muncul berkali-kali di `unitsDetail`.
- Hapus id bawaan dijawab 409 sebelum cek ada, jadi id bawaan yang tidak ada tetap 409, bukan 404.
- `quick_message` tanpa foreign key, jadi selalu bisa dihapus walau kodenya masih dipakai di chat lama.

T14 (gerbang gelombang 2):
- Id rute seed yang pakai `_` (`R-DP_B1-FS`, semua `R-DP_*`) tidak bisa di-order karena regex `routeId` `/^R-[A-Z0-9-]+$/` menolaknya (400).
- `GET /api/production/cycles?unit=<salah>` dalam bahasa Inggris menjawab teks pola mentah zod, bukan "Invalid unit code" (`tr()` dipanggil saat skema dibangun).

T15 (setting fleet):
- `updateFleetSchema` adalah `.partial()` yang tetap memakai default, jadi PATCH tanpa `truckIds` mengeluarkan semua truk dan menyalakan fleet; `{}` juga diterima, jadi refine "Tidak ada yang diubah." tidak pernah jalan.
- "Nama fleet maksimal 60 huruf." dan "Material tidak valid" tidak ada di kamus, jadi Inggris memakai teks zod.
- `edges` rute tersimpan dikirim urut key jsonb (`dir` dulu), rute baru `edge` dulu.
- Announce yang gagal sesudah commit (Redis mati) dijawab 500 padahal fleet sudah tersimpan.
- Cek nama di domain pakai panjang UTF-16 (`<3`), zod pakai code point.

T16 (rute custom):
- `nextId` meng-cast angka ke int, jadi id `R-C-<lebih dari 2^31>` membuat semua create gagal (500).
- Hapus yang keduluan fleet atau order yang menunjuk rute itu kena foreign key (500).
- Send berhenti di tengah kalau ada error, dan order yang sudah terkirim tetap ada (tanpa transaksi).
- Teks 404 Inggris "Routes not found. Reload the page, then try again." ("Rute" diterjemahkan jadi "Routes").
- `note` kosong atau cuma spasi disimpan string kosong dan diteruskan jadi catatan order.
- Rute dengan awal dan akhir sama tapi punya waypoint boleh (loop); jumlah waypoint dicek sebelum formatnya.
- Angka jsonb di daftar (`geometry`, `waypoints`) dikirim persis seperti yang disimpan Postgres.

T17 (unit dan trail):
- `GET /api/units/{id}/track` tidak cek unit ada, jadi unit tidak dikenal dijawab 200 dengan list kosong.
- `GET /api/units/{id}` untuk unit nonaktif dijawab 200 dengan `hmLast: null`.
- `days=''` jadi 0 dan kena "Terlalu kecil >=1", sedangkan `offset=''` jadi 0 dan valid.
- `reliability.count` di tab maintenance hanya menghitung breakdown yang dilaporkan di periode itu, padahal `breakdowns` juga menampilkan yang terbuka dari sebelumnya.
- Unit dengan beberapa `fleet_assignment` terbuka, atau sesi dengan beberapa fit check, bisa muncul dua kali.
- `GET /api/units` dan `/api/units/{id}` cukup sesi, jadi role tanpa key apa pun bisa membaca seluruh armada.

T18 (alert dan tindakan korektif):
- `dismiss` alert yang sudah resolved (dan sebaliknya) jadi 409 "Alert ini sudah selesai", sedangkan aksi final yang sama diulang dijawab dengan detail sebelumnya.
- `resolve` lewat alur breakdown tidak menyentuh breakdown maupun alert (worker yang menutup); resolve kedua publish `evt:ops` dan `cmd:sim` lagi dan menutup sesi lagi.
- `ack` alert breakdown yang breakdown-nya sudah di-acknowledge menulis aktivitas `acknowledged` lagi.
- `assign` alert breakdown memakai catatan alur breakdown ("Mekanik LV-02 ditugaskan"), catatan yang diketik dibuang, dan "Ditugaskan ke ..." tidak diterjemahkan.
- Catatan kosong saat `ack`/`resolve` disimpan `''`; body yang ditolak zod (atau kosong) dianggap `{}`, jadi bagian yang valid ikut hilang.
- `act` membaca lalu menulis alert tanpa lock, jadi bisa balapan.
- `GET /api/alerts` hanya diurut `created_at DESC`, dan `open` menghitung semua alert terbuka milik role tanpa peduli window dan filter.
- Daftar korektif memanggil report repository sekali per tindakan (sampai 100 query); `description: ""` jadi NULL.

T19 (overview dan Excel laporan):
- Preview JSON `{type}` mengembalikan objek utuh per baris (`actual`, `planPerHour` tetap ada); nama sheet ditulis penuh (baru dipotong 31 karakter di workbook).
- Teks Inggris di sel diterjemahkan dua kali (di builder dan di `xlsx.Build`).
- Dua sheet dengan nama sama (misal dua material bernama sama) membuat `xlsx.Build` gagal (500).
- Nama file dari judul yang sudah diterjemahkan, jadi berubah ikut bahasa.
- `overview` bisa dibuka dengan `overview` atau `reports`, tapi `{type}` hanya `reports` (role yang cuma punya `production` tidak bisa unduh Excel produksi).
- `format=` hanya dibaca nilai pertamanya, dan `format=XLSX` dianggap preview JSON.

T20 (hak akses dan log aktivitas):
- Key yang ditulis dua kali dalam satu role di `PUT /api/access` jadi 500 (primary key `role_access`).
- `role.updated_by` foreign key ke `app_user`, jadi simpan oleh aktor yang sudah tidak ada jadi 500.
- Baris aktivitas tablet ditulis dengan jam simulator, layar aktivitas pakai jam asli (`new Date()`).
- `ROLE_LABEL` dibungkus `localized` tiga kali.

T21 (editor jalan dan titik jalan):
- Klik kedua di titik STA yang sama dijawab 201 dengan STA lama walau tidak ada yang dibuat.
- `rebuildRouteGeom` menaruh `ST_LineMerge(...)` ke kolom `geometry(LineString)`, jadi rute yang potongannya tidak menyambung gagal UPDATE (500), bukan dihitung rusak.
- Sesudah split, rambu speed yang disalin dapat `carried_from` dari rambu sumber, jadi split berikutnya menyalin salinan (berantai).
- `ROAD_CODE_EXISTS` membandingkan kode yang sudah di-upper-case; `ROAD_USED` hanya melihat `route.edges` (order dan fleet yang memegang id rute tidak dicek).
- Menutup jalan hanya dicek terhadap node kunci; membuka jalan dan field lain tidak dicek.
- `roadsGeo` membaca empat list terpisah, jadi jawaban bisa campuran dua kondisi jalan.
- `fields` audit patch ikut urutan skema, bukan urutan body.

T22 (rambu jalan dan impor DXF):
- `DXF_ROW_INVALID` untuk error aturan berakhir dua titik ("... (5 sampai 80 km/jam).. Pratinjau ulang lalu simpan.").
- File DXF kosong atau cuma spasi jadi `DXF_INVALID`, bukan `DXF_EMPTY`; file tanpa grup penutup `0 / EOF` juga `DXF_INVALID`.
- Cek radius site dan chainage STA selalu pakai `SITE_ORIGIN` bka, juga untuk wbn.
- Impor kedua dengan baris sama tidak menyimpan apa-apa, tapi tetap menulis audit dengan `entity_id` `''` dan publish `road_changed` dengan `segmentIds: []`.
- Nama batch `DXF-yyyyMMddHHmmss` pakai jam dinding, bukan jam simulasi (3 entri allow, disetujui 7 Des).
- Tipe rambu tanpa batas membuang batas yang dikirim tanpa pemberitahuan; patch jadi `text` dengan label lama yang cuma spasi ditolak `SIGN_TEXT_REQUIRED`.
- Perilaku `dxf-parser` ditiru: TEXT kosong dihitung dilewati, label kosong terdekat menutupi label asli yang lebih jauh, dari dua teks yang sama dekat yang pertama menang.

T26 (pengganti loader dan truk):
- `InsertOrder` membatalkan order `next_dump`/`next_load` tertunda milik unit pengganti.
- Tampilan loader mengambil model truk dari baris truk yang tidak memuat truk dengan order pindah tertunda, jadi model itu bisa hilang dari `passes`.
- Unit tidak dikenal dijawab `notFound(tr('Unit {0}'))` dengan teks lama.

C2 (tablet):
- Override dump hanya berlaku kalau fleet punya rute haul dengan node awal; fleet tanpa rute haul tetap memakai `dumpName`-nya sendiri walau override diset.
- Kalau tidak ada jalur di salah satu arah (atau graf gagal dimuat), `dumpName` tetap dump fleet padahal `assignment.dumpOverridden` true.
- `retSteps` dari override mulai di node dump, bukan di awal rute pulang fleet.

C3 (worker assign unit):
- `OnDumped` juga jalan untuk ritase `suspect` (selain `load_without_dump`): override dihapus walau ritase tidak valid.
- `next_load` berlaku di ritase valid apa pun sesudah diterima, tanpa cek fleet atau excavator.
- Muatan pertama sesudah restart worker cuma dicatat, jadi `next_dump` yang diterima saat truk kosong lalu worker restart menunggu satu siklus muat tambahan.
- Memori (`ctx.units`) diubah di dalam job writer sebelum commit.
- `order_created` membuang pantauan `next_dump`/`next_load` untuk perintah baru apa pun.
- `DispatchWaitingOrders` mengambil yang paling baru dari tiga jenis Assign per unit, jadi `next_dump` lama tetap dipantau walau sesudahnya ada `go_to` yang diterima.

Catatan untuk T6, T11, T12, T13, T17, T21 dan C4b: teks Inggris `invalid_type` zod selalu "received undefined" (sudah dicatat di Tahap 4).

C0 (kontrak):
- `fuelLevelL: -1` (atau null, atau bukan angka) membuang seluruh sampel telemetri, bukan cuma field itu (zod lama).
- Perintah `cmd:sim` order selalu menulis `fleetId` dan `reasonCode` (null kalau kosong).
- Error dengan data tambahan: key bernama `code` atau `message` di data tambahan akan dobel di Go (JS menimpanya). Tidak ada pemanggil lama yang begitu.

C1 (assign unit):
- Order apa pun yang dikirim ke unit (standby, setujui saran, pengganti loader, demo) diam-diam membatalkan `next_dump`/`next_load` yang sudah diterima tapi belum berlaku.
- Teks "Pilih front loading tujuan" dan "Pilih area dumping tujuan" tidak ada di kamus lama, jadi bahasa Inggris menampilkan "Invalid input" (teks bawaan zod), bukan teks yang jelas (Go `refineIssue` menyalin ini sejak `ba89b7b`: pesan refine dispatch yang tidak ada di kamus menjadi "Invalid input").
- "Fleet tidak ditemukan" tidak diterjemahkan, "Area dumping" diterjemahkan.
- `next_dump` ke area dump fleet sendiri yang tidak punya node jalan dijawab "tidak aktif atau belum tersambung jalan", sebelum cek "sudah dumping ke".
- `GET /api/dispatch/assign/{unitId}` cukup login (role apa pun); unit yang tidak ada dijawab kartu kosong 200.
- Batal order menerbitkan event dengan jam site yang dibaca sesudah commit.

C4a (basemap dan tile):
- `GET /api/site/basemaps` menulis data saat dibaca (status `failed` plus `MISSING_FILE`, `is_active=false`) dan publish `site_changed basemap` tanpa id.
- `SIZE_MISMATCH` membatalkan baris, tapi file gabungan tetap tertinggal di disk.
- `deactivate` tidak cek status; cek "di luar site" memakai batas peta profil aktif (sejak `e8817d3e`; sebelumnya kotak tetap).
- Route tile hanya membaca file, tidak pernah `site_basemap`: baris yang sudah dihapus tapi filenya tertinggal tetap melayani tile.

C4b (overlay desain):
- `OUT_OF_REGION` membawa `suggestedEpsg` di body error (`{suggestedEpsg, code, message}`), null kalau tidak ada zona yang cocok.
- `PATCH` memeriksa body dulu baru id; `DELETE` hanya id.
- Teks Inggris zod `invalid_type` selalu "received undefined".
- Nama preview: nama file tanpa `.dxf` di akhir, di-trim, dipotong 80 unit UTF-16, "Desain" kalau kosong. Layer diurut per unit UTF-16.
- Cincin LWPOLYLINE/POLYLINE tertutup mengulang titik pertama.

T24 (impor fleet Excel):
- "Tidak ada fleet untuk diimport." dan "Maksimal 50 fleet sekali import." tidak punya terjemahan, jadi Inggris memakai teks bawaan zod.
- Teks VALIDATION dapat titik dobel ("...diimport..") seperti pesan skema lain yang diakhiri titik.
- `n` di atas 2^53-1 dapat teks safeint zod sebelum teks maksimal 10000.
- Tidak diport (komentar `shortcut:`): sel angka berformat tanggal (ExcelJS jadi teks Date) dan rumus bernilai 0/false (lama kosong); Go memakai nilai mentah.
- Huruf khusus `toUpperCase`/`toLowerCase` (ß, İ) tidak diport.
- Angka JSON seperti `1e400` di body impor dijawab "Body permintaan bukan JSON yang valid." (JS: Infinity lalu isu angka zod).

T25 (editor geofence):
- Pesan `GEOFENCE_INVALID` (poligon memotong diri) tetap Indonesia di bahasa Inggris (`localized(string)` lama tidak menerjemahkan).
- Tiap simpan area yang bukan front loading mengosongkan `loader_unit_id`, dan `loaderUnitId` masuk `fields` audit walau tidak dikirim.
- `materialCode: ""` melewati cek material, lalu foreign key gagal (500).
- `PATCH` tanpa geometri mengirim teks `'null'` sebagai geometri ke SQL (Go: flag `keep_geom`, hasil sama).
- `props.shape` dibaca balik dari jsonb dalam bentuk padat dengan format angka jsonb (`30.0` jadi `30`).
- `fields` audit patch urut skema, bukan urut body.

T27 (Demo Panel):
- Event UI `zone` dari `setGeofence` membawa jam dinding, bukan jam site.
- Reset mengumumkan `breakdown_updated` untuk breakdown terbuka tanpa mengubah barisnya.
- Query unit SCN-09 (UNION) tanpa `ORDER BY`, jadi urutan unit standby ikut database.
- `length_m` rute seed ditulis apa adanya, tidak dihitung ulang sesudah perbaikan edge.
- `restoreSeedFleets` menjalankan satu query per rute, fleet, area dan percakapan di dalam loop.
- Bahasa `fmtTime` di teks broadcast SCN-09 ikut bahasa request.

Kejar-ketinggalan ke `2258cc9e` (profil site, merek, batas site):
- `GET /api/map/site/constructor` (dan nama bawaan objek JS lain) dijawab 500, bukan 404.
- "Titik di luar area site" dan "Satu fleet maksimal 60 hauler." tidak ada di kamus lama, jadi bahasa Inggris menampilkan teks bawaan zod. Teks hauler juga berakhir dua titik.
- Pesan `SITE_PROFILE_LOCKED` menyuruh menjalankan `make site-prod`, padahal perintah itu cuma ada di repo lama.
- `GET /api/map/site/*` bisa dibaca tanpa login, sama seperti `proxy.ts` lama yang membiarkan `/map/*` terbuka.
- `POST /api/dispatch/orders` dengan beberapa isian salah: Go menyebut `label` lebih dulu daripada `lon`, urutan issue lama belum dipastikan sama untuk semua kombinasi (hanya kombinasi di case parity yang terbukti).
- `POST /api/settings/site-profile` selalu 409 sejak lama `e8817d3e` (site dikunci), jadi handler ini tidak punya case 2xx. Sesuai `parity/README.md` (bagian gate) handler itu tidak bisa lulus gate: dengan glob `* /api/*` baris "no 2xx case" untuknya adalah satu-satunya alasan gagal yang diterima, case 409-nya tetap harus sama.
- Proyeksi peta (`SITE_ORIGIN` bka) tetap dipakai worker, graf jalan, editor dan tablet untuk semua profil. Site mbma sekitar 5 derajat dari situ. Efek yang diukur sekitar 0,12% di arah timur-barat (paling banyak sekitar 46 m di jarak 37 km); utara-selatan tidak terpengaruh. Hanya pratinjau DXF rambu yang sudah memakai titik tengah peta profil aktif.
- `siteclock.Now` memakai jam dinding kalau `HGET sim:clock` tidak menjawab dalam 300 ms; `siteNow` lama menunggu tanpa batas. Saat laptop sangat berat, satu run `TestStateShapeAndOrder` (26 Des) dapat `loginAt` jam dinding, diulang 8 kali lulus. Kalau beda ini tidak diinginkan: naikkan batasnya atau tunggu seperti lama (keputusan Abel, belum diubah).
- Seed bka sejak lama `2258cc9e` tanpa excavator: `EX-01` sampai `EX-05` hilang dari `parity/live-fixture.json` dan golden replay (35 unit live, dulu 40). Case "bukan truk" sekarang memakai `GR-01`.
- Saran pindah truk tetap Bahasa Indonesia di mode Inggris kalau nama fleet memuat spasi (misal "Fleet EX-02"): pola `^Pindahkan (.+) dari (\S+) ke (\S+)` di `internal/i18n/data.go` sama dengan `en.ts` lama. Ketemu di e2e fms-fe 26 Des; fms-fe sudah melonggarkan polanya sendiri, Go belum (keputusan Abel). Saran: longgarkan juga di Go sesudah parity.
- `GET` yang dibatalkan browser (misal pindah halaman) dicatat `server error` level ERROR dengan `context canceled` dan status 500 (`logServerError` di `internal/platform/httpx/huma.go`). Klien sudah pergi, jadi tidak ada yang melihat jawabannya, tapi log error jadi ramai. Belum diubah (keputusan Abel). Saran: catat sebagai INFO kalau konteks request memang dibatalkan.

Risiko parity yang diketahui (10 Des, hanya dicatat):
- Query laporan lama (`reports-safety-*`, `reports-type-overspeed-*`) tidak punya pemecah seri untuk operator dengan skor sama, jadi urutan operator yang seri bisa beda antar run dan case bisa gagal acak. Sudah lulus saat diulang. Perbaikannya butuh `ORDER BY` pemecah seri di dua sisi, dan sisi lama tidak boleh diubah, jadi cuma dicatat.
- Rencana query paralel Postgres mengubah urutan baris seri dan urutan penjumlahan angka desimal (digit terakhir bisa beda). Terjadi 10 Des di `reports-overview-30d` dan `reports-stats-30d` waktu `make check` jalan di Postgres yang sama. Ditutup: `tools/parity/stack.sh` mengatur `max_parallel_workers_per_gather = 0` di kedua database parity.
- `parity/handlers.yaml` menulis `GET /api/dispatch/replacements` dengan `query: false`, padahal route lama membaca `?unitId=`. Ini salah baca generator. Kalau diubah jadi `true`, gerbang mewajibkan case 400 untuk query. `handlers.yaml` sengaja tidak diubah.

## Beda yang disengaja dengan backend lama

- B-1 (3 Des, Task 7): path `/api/...` yang tidak ada dan metode yang salah. Backend lama: path yang butuh login dijawab 401 JSON `UNAUTHORIZED` kalau belum login (middleware jalan sebelum routing), 404 halaman HTML Next.js kalau sudah login atau path publik; metode salah dijawab 405 tanpa body. fms-be: 404 JSON `NOT_FOUND` (pesan "Alamat tidak ditemukan. Periksa URL yang dipanggil.") dan 405 JSON dengan header `Allow` (kode `BAD_REQUEST`, karena backend lama tidak punya kode khusus untuk metode salah dan fms-be tidak menambah kode baru di luar kontrak). Status sama, body JSON karena Android butuh JSON. Setelah auth dibuat (Tahap 2), path yang tidak ada di luar prefix publik harus dijawab 401 dulu bagi yang belum login, supaya sama dengan lama. Perlu dicatat di harness parity sebagai beda yang diizinkan (hanya body).
- B-2 (3 Des, Tahap 3): penulis database worker mencoba ulang error 25006 dan 57014 (lihat keputusan Tahap 3). Hanya terlihat saat database bermasalah; tidak masuk body API.
- B-3 (5 Des, Task 6): batas login memakai satu `MULTI` `INCR` plus `EXPIRE NX` (Redis 7.0 ke atas), bukan `INCR` lalu `EXPIRE` saat `n == 1` seperti lama. Kunci tidak pernah tersisa tanpa TTL (kunci lama yang hilang TTL-nya sembuh di percobaan berikutnya). Hasil yang terlihat klien sama.
- B-4 (5 Des, Task 8): PIN: baca counter (GET) yang lebih lama dari 300 ms atau gagal membuat percobaan itu tanpa jeda dan tanpa INCR (tidak ada hitungan sama sekali). Kode lama menunggu Redis. Terlihat klien hanya kalau Redis lambat atau mati; operator tidak terkunci. Kalau salah: tunggu Redis tanpa batas (login ikut macet saat Redis mati).
- B-5 (5 Des, Task 8): Kalau dua key body login salah, dan key yang belakangan salah tipe JSON (misal pin angka bukan string), pesan 400 memakai error tipe Huma, bukan isu zod yang lebih awal. Status dan kode sama (VALIDATION 400), detail setelah titik dua bisa beda; masuk allowlist parity. Terkait TODO urutan validasi.
- B-6 (5 Des, Task 8): Header `X-FMS-Client` dicocokkan tanpa membedakan huruf besar kecil ("Android", "ANDROID" juga dapat token di body). Header ini tambahan baru (D-P4-3), tidak ada di backend lama. Kalau salah: cocokkan persis "android".
- B-7 (5 Des, Task 9): validasi body tablet. Tipe JSON salah pada `honest` mendapat teks bawaan zod, bukan teks khusus lama. `hm`, `items` dan `body` pesan sudah sama dengan lama (diperiksa di `Resolve`, Task 13b). `"items": null` menjawab "diterima undefined" (lama: null). Key `items` dan `reasons` diperiksa urut abjad, lama urut JSON. Kalau 2 field atau lebih salah, isu yang dilaporkan pertama bisa beda (Huma cek tipe dulu). Id order hex atau `Infinity` ditolak (JS `Number()` menerima). Status dan kode sama (VALIDATION 400). Klien tablet asli tidak mengirim bentuk ini. Kalau salah: resolver khusus per kasus.
- B-8 (5 Des, Task 10): `GET /api/tablet/state` menjalankan sekitar 17 query berurutan, tidak paralel. Hasil sama. Snapshot Redis yang JSON valid tapi bukan array: kode lama membocorkan timer 60 detik, Go menutup stream (tidak ditiru). Error Redis atau snapshot rusak saat setup menutup stream.
- B-9 (5 Des, Task 9): `messages` memuat `siteconfig` per request (lama: cache). Hasil sama.
- B-10 (5 Des, Task 9): `shift-end`: kalau pencabutan token gagal, tetap dijawab ringkasan dan cookie dihapus, kegagalan dicatat di log tanpa token, bukan 500. Kalau salah: kembalikan 500.
- B-11 (5 Des, Task 5): stream SSE punya batas tulis 10 detik per tulis. Klien live yang lebih lambat dari itu diputus; `EventSource` menyambung lagi dan dapat snapshot baru. Alasannya: klien mati tidak boleh menahan `Shutdown`. Antrean per klien juga dibatasi 1 MiB (lewat itu klien diputus dan menyambung ulang). Kalau salah: hapus batas tulis, shutdown bisa menunggu sampai batas waktunya habis.
- B-12 (5 Des, Task 6): `TRUST_PROXY` adalah env var baru (backend lama tidak punya), dan `COOKIE_SECURE` ketat: hanya `true` atau `false` persis, selain itu `config.Load` gagal. Kalau salah: longgarkan pembacaan nilainya.
- B-13 (5 Des, Task 7a): `unitops.PublishOps` dengan event tidak valid menjawab 400 VALIDATION dengan teks tetap "cek isian" (lama: `opsEventSchema.parse` melempar error zod, teksnya berisi isu zod yang asli). Tidak terjangkau dengan klien asli, karena event dibentuk oleh kode sendiri.
- B-14 (6 Des, review akhir Fase 4, bug lama yang diperbaiki): token tablet hanya berlaku kalau `operator_session` yang terbuka juga cocok unit dan operatornya (lama cuma cocok id). Sesudah `make seed` atau reset, id sesi mulai lagi dari 1, jadi cookie atau token lama bisa nyantol ke sesi baru orang lain. Seed sekarang juga mengosongkan `auth_session`, jadi semua orang (tablet dan control room) harus login lagi sesudah seed. Lama: cookie control room tetap hidup sesudah seed. Klien biasa tidak melihat bedanya. Kalau salah: balikkan join ke id saja.
- B-15 (6 Des, review akhir Fase 4, bug lama yang diperbaiki): batas PIN tablet tahan request paralel. Lama: baca counter, bcrypt, baru `INCR`, jadi 10 PIN salah yang dikirim bersamaan semuanya dicek bcrypt (tebakan ke-6 sampai ke-10 bisa lolos). Sekarang percobaan dihitung (`INCR` plus `EXPIRE` yang sama) sebelum bcrypt; hitungan di atas 5 langsung `PIN_COOLDOWN` tanpa bcrypt. Request satu per satu tetap dapat jawaban, pesan dan isi Redis yang sama. Tes: 10 PIN salah paralel, bcrypt 5 kali, 4 `INVALID_PIN`, 6 `PIN_COOLDOWN`. Kalau salah: kembalikan urutan lama.
- B-16 (Tahap 5, T21, T22, T24, C4a, C4b): batas ukuran body dari Huma. Editor jalan 1 MiB (413), rambu dan DXF 8 MiB, impor fleet 8 MiB. Di bawah batas itu kode lama tetap menjawab (`DXF_TOO_BIG` di atas 5 MB, `FLEET_IMPORT_TOO_BIG` di atas 2 MiB, `PART_TOO_BIG`). Di atasnya, atau body chunked tanpa `Content-Length`, Huma menjawab 413 dengan kode `BAD_REQUEST`, bukan kode lama. Browser selalu mengirim panjang, jadi aman sekarang. Kalau salah: baca body sendiri tanpa batas Huma.
- B-17 (Tahap 5, T22): pembaca DXF Go melewati bagian HEADER, TABLES dan BLOCKS tanpa parse. File dengan header rusak tapi ENTITIES benar: lama `DXF_INVALID`, Go diterima. Kalau salah: parse bagian itu juga.
Catatan: perbaikan C1 (6 Des) bukan beda, justru mengembalikan perilaku lama. Request selain GET dan HEAD tetap jalan sampai selesai walau klien putus (Next.js lama juga begitu); sebelumnya Go berhenti di tengah, misal sesi sudah tersimpan tapi event belum terkirim. Batasnya 30 detik per request (`httpx.detachWrites`).
