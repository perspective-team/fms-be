# Pertanyaan untuk Abel

Sumber: `docs/DESIGN.md` bagian 12. Bug yang ketemu di backend lama juga dicatat di sini: disalin apa adanya, diperbaiki setelah parity, atas keputusan Abel.

## Terbuka

- Q-1: tanggal PoC yang pasti dan modul apa saja yang wajib ada.
- Q-2: merek dan protokol GPS. Dibutuhkan sekitar 15 Desember untuk `cmd/ingest`.
- Q-4: data peta site asli dari klien.
- Q-5: berapa lama data telemetri mentah disimpan. Bawaan: 12 bulan.
- Q-P3-1: rekaman shift diambil 5 Nov (shift DS), tapi histori fixture bka berakhir di jangkarnya (3 Des), jadi harness menggeser rekaman maju kelipatan hari penuh supaya mulai sesudah jangkar. Pilihan lain: rekam langsung hari sesudah jangkar. Sementara: pakai geser, karena satu rekaman melayani vector interpreter, sim-check, dan replay worker. Kalau salah: rekam ulang di tanggal lain (`tools/replay/record.sh ... --date`), sekitar 4 menit per profil.
- Q-P3-2: checkout repo lama sedang di branch `feat/wbn-adt-exc-only`, sedangkan perekam, runner worker lama, dan script vector butuh kode `dev`. Sementara: perekam dan runner jalan dari salinan `git archive dev` (seperti `seeddump`) dan hanya menjaga `pnpm-lock.yaml` dan `node_modules`; lu tidak perlu pindah branch. Kalau salah (mau ref lain): sebut refnya, argumen terakhir script menerima ref.
- Q-P3-3: ganti profil site di worker Go memuat fixture, bukan menjalankan generator histori TS (DESIGN 12a). Langkah progresnya sama, tapi `master` dan `history` selesai dalam satu transaksi, dan datanya beda dari histori TS yang dibuat ulang (jumlah sama). Cukup untuk demo? Butuh keputusan Abel. Kalau salah: port generator histori ke Go (pekerjaan besar).
- Q-P3-4: alert tanpa kunci dedupe (idle, BBM tamper, pelanggaran geofence, offline, hm_missing) dobel kalau satu batch diulang sesudah crash. Itu perilaku worker lama, disalin apa adanya. Perbaikan menunggu keputusan Abel sesudah parity. Kalau mau diperbaiki: tambah kunci dedupe per jenis alert (perubahan perilaku, jadi lewat persetujuan).
- Q-P3-5: wbn baru direkam 2 jam (ukuran file). Perlu satu shift penuh sebelum PoC? Sementara: 2 jam sekarang, rekaman penuh masuk `docs/TODO.md`. Kalau perlu: rekam `tools/replay/record.sh <repo lama> wbn` tanpa `--hours` (file jauh lebih besar, replay sekitar 2 jam per sisi).
- Q-P4-1: Android memakai header `X-FMS-Client: android` supaya token ikut di body login (D-P4-3). Bang Kholil harus tahu (sudah ada di `docs/api/tablet-android.md`). Pilihan lain: jalur terpisah `POST /api/tablet/token`. Sementara: header, karena body login web tetap sama persis dengan lama. Kalau salah: satu jalur baru.
- Q-P4-2: Request Bearer memilih bahasa lewat `Accept-Language` (D-P4-5). Pilihan lain: setelan bahasa per operator. Sementara: header.
- Q-P4-3: Target 14 Des: Fase 4 sendiri sekitar 15 task, Fase 5 sampai 7 masih ada. Saran: 14 Des jadi tanggal Fase 4 (tablet dan auth bisa dipakai Android), tanggal baru untuk Fase 5 sampai 7 dirundingkan.
- Q-P4-4 (butuh Abel): layar login Android mendapat pesan error Bahasa Indonesia, karena sebelum login belum ada Bearer, jadi `Accept-Language` tidak dibaca (aturan D-P4-5). Sementara: panduan menyuruh Kholil mengirim `Cookie: fms_lang=en` kalau mau Inggris, dan tidak mengirim header `Authorization` sama sekali saat login. Saran: baca `Accept-Language` juga kalau ada `X-FMS-Client: android`. Itu tambahan kontrak, jadi butuh keputusan. Kalau setuju: satu aturan di `httpx.Locale`, panduan dan `openapi.json` disesuaikan.
- Q-P4-5 (butuh Abel): `make parity` keluar dengan kode 1 selama 8 case contoh dari handler yang belum diport (units, alerts, materials, master, access) beda (Go menjawab 404). Gerbang Fase 4 sendiri lulus. Pilihan: terima sampai Fase 5, atau ubah harness supaya kode keluar mengikuti `--gate` kalau diberikan. Saran: kode keluar mengikuti `--gate`, supaya CI bisa memakainya.

## Sudah dijawab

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
- Untuk daftar sisa kecil per paket lihat `docs/TODO.md` bagian Fase 3.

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

## Butuh keputusan Abel (catch-up, 8 Des)

- Q-P5-4: bekukan backend lama selama port? Saran: ya, beku lunak sampai gerbang Task 29 untuk route API, `server/modules`, worker, `packages/{shared,domain,db}`, migrasi, seed. Kerja UI tetap bebas. Perubahan backend yang tidak bisa menunggu dicatat di antrean port dengan id commit. Alasan: perubahan 2 hari di repo lama (2 sampai 7 Des) jadi sekitar 2 minggu kerja agen (port, image parity baru, rekam ulang replay).
- Q-P5-5: setujui entri baru di `parity/allow.yaml`. T25 editor geofence: `$.data.updatedAt` di case `geofences-*-save` dan `features[*].properties.updatedAt` di `geofences-list`, `geofences-front-1`, `geofences-zone-4` (iso-time). C4b overlay: 2 entri `createdAt` (iso-time). T27 Demo Panel: `demo-j-run-blast`, `ui:events` `$[*].data.ts` (event `zone` memakai jam dinding, bukan jam site). Semuanya kolom jam yang tidak bisa sama di dua sisi. Saran: setujui.
- Q-P5-6: setujui pengecualian kolom di `parity/tables.yaml`: `geofence.created_at` dan `geofence.updated_at` (T25, T27), `site_overlay.created_at` (C4b), `site_basemap.created_at` dan `site_basemap.updated_at` (C4a). Semuanya `now()` database. Saran: setujui.
- Q-P5-7: `PARITY_NOW` masih `2026-12-03T02:00:00Z`, padahal jangkar fixture baru (C6) 7 Des 19:14Z. Akibatnya di database parity histori seed sampai sekitar 4,7 hari "di masa depan" dari jam parity. Dua sisi tetap dapat data sama, jadi gerbang masih adil, tapi query "hari ini" bisa melihat data masa depan. Pindah ke 8 Des berarti mengubah sekitar 70 case yang menulis tanggal `2026-12-03`, plus Makefile, README, CLAUDE.md dan `live-fixture.sh` ulang. Saran: biarkan sampai gerbang Task 29.
- Q-P5-8: rekaman `bka-2026-11-05-DS.interp.ndjson.gz` (27,9 MB) isinya sama dengan file lama. Upload ke release `replay-2026-12-03` hanya kalau file itu belum ada di sana. Saran: cek release dulu, upload kalau belum ada.

- D-P4-6 Stack parity: dua backend di database yang di-seed dari fixture sama dengan `--now` sama, `sim:clock` dikunci (`paused=1`), key `live:*` sama dari fixture, tanpa worker dan simulator. Event tablet ke `evt:ops` tidak diproses di kedua sisi, jadi sama dengan sendirinya; sisi worker sudah dijaga replay gate Fase 3. Kalau salah: jalankan worker di kedua sisi (jauh lebih berat dan sulit dibuat sama).

## Bug backend lama yang disalin di Tahap 3

Disalin apa adanya (parity dulu), tidak diperbaiki sebelum lu putuskan. "Kalau salah" berarti: kalau lu mau diperbaiki, ini langkahnya.

- Alert tanpa kunci dedupe dobel kalau batch diulang sesudah crash (Q-P3-4). Kalau salah: kunci dedupe per jenis alert.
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
- Body tablet: teks khusus `hm` ("Isi horse meter awal dulu" dan "... akhir dulu") hanya ada dalam Bahasa Indonesia; Inggris memakai teks bawaan zod.
- `POST /api/auth/logout` tanpa sesi control yang hidup menjawab 401 UNAUTHORIZED tanpa cookie (proxy lama). Bearer tablet yang dikirim ke sini dibiarkan dan juga dapat 401.

## Bug backend lama yang disalin di Tahap 5 catch-up

Dari laporan task C0, C1, C4a, C4b, T24, T25, T27 (8 sampai 10 Des). Disalin apa adanya sampai lu putuskan.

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
- `deactivate` tidak cek status; cek "di luar site" memakai kotak site tetap (bka dan wbn sama di `09a6923`).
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

Catatan: perbaikan C1 (6 Des) bukan beda, justru mengembalikan perilaku lama. Request selain GET dan HEAD tetap jalan sampai selesai walau klien putus (Next.js lama juga begitu); sebelumnya Go berhenti di tengah, misal sesi sudah tersimpan tapi event belum terkirim. Batasnya 30 detik per request (`httpx.detachWrites`).
