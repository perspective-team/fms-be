# Progress fms-be

Fase 0 sampai 5 selesai dan sudah di `main` (PR #1, #2, #4). Fase 6 sedang jalan, fase 7 belum mulai. Pekerjaan terbuka ada di GitHub issues: https://github.com/perspective-team/fms-be/issues

File ini berisi ringkasan per fase, pustaka yang ditambah (aturan 9), dan format laporan. Catatan sesi per hari sampai 11 Des 2026 sudah dipadatkan; rinciannya ada di git history file ini (`git log -p docs/PROGRESS.md`).

## Format laporan tiap task

```markdown
## <Nama task>: selesai | sebagian | gagal

**1. Hasil**
- <apa yang jadi atau berubah, 1 baris per poin>
- Docs: <docs yang diubah, atau 1 kalimat kenapa tidak perlu>

**2. Tes**
| Cek | Hasil |
| --- | --- |
| `<perintah persis>` | lulus: <angka, misal 42 test> |
| `<perintah persis>` | gagal: <inti error> |
| <yang belum dites> | belum dites: <alasan> |

**3. Butuh dari lu**
- [ ] <aksi konkret: tes manual X, setup akun Y, isi secret Z, approve PR #n>
- Kalau tidak ada: tulis "Tidak ada."

**4. Next**
- <maks 3 langkah berikutnya, yang paling penting duluan>
```

Aturan: hasil tes hanya dari perintah yang benar-benar dijalankan. Tidak dijalankan berarti "belum dites" plus alasannya. Pertanyaan yang menunggu Abel masuk ke bagian 3.

## Ringkasan per fase

### Fase 0: fondasi (2 sampai 3 Des 2026)

- Repo, `make setup`, `make dev`, `make check` (format, golangci-lint, tes `-race`, govulncheck), git hook, `compose.yml` (TimescaleDB pg18.7 plus Redis 8.4).
- `cmd/api` dengan config env, log JSON, shutdown pelan, `GET /api/health` sama dengan lama; `apperr`, `i18n`, Huma di `httpx`.
- Dockerfile distroless 31,4 MB (`/app/api`, `/app/fmsctl`), CI 4 job, dependabot. Toolchain go1.27.4 (govulncheck bersih).
- 41 migrasi lama disalin persis, `fmsctl migrate`, `scripts/check-migrations.sh`.
- Masuk `main` lewat PR #1 (6 Des).

### Fase 1: harness parity (3 Des 2026)

- `cmd/parity record` dan `compare` membandingkan jawaban backend lama dan baru, aturan allow ketat, cookie ikut dibandingkan.
- Bukti: 13 case untuk 10 handler, lama lawan lama 0 beda; `health` lama lawan baru 0 beda.
- Masuk `main` lewat PR #1 (6 Des).

### Fase 2: data dan domain (3 Des 2026)

- TimescaleDB (hypertable `telemetry`), River (migrasi saja), sqlc, fixture seed bka dan wbn, `fmsctl seed`.
- Port murni `jsmath`, `format`, `mining`, `shift`, `geo` (graf jalan, STA, turf) yang sama sampai bit dengan JS.
- Bukti: 30.833 case vector di 8 file lulus di arm64 dan amd64; `go test -race` 31.135 tes lulus.
- Masuk `main` lewat PR #1 (6 Des).

### Fase 3: worker dan detektor (3 sampai 5 Des 2026)

- `cmd/worker`: interpreter, detektor (overspeed, idle, ritase), `dbwriter`, KPI, dispatch, event ops, rollup, retensi, kunci advisory.
- Bukti replay: bka satu shift penuh (864.019 sampel) 0 beda di 20 tabel, 8 jenis event dan key Redis; wbn 2 jam 0 beda; `TestSimCheck` sama dengan `check.ts` lama; crash replay hanya beda yang sudah dikenal.
- Golden CI `worker-replay` 0 beda. Rekaman di atas 25 MB ada di release `replay-2026-12-03` (dibuat 11 Des).
- Masuk `main` lewat PR #1 (6 Des).

### Fase 4: auth, SSE, tablet (5 sampai 6 Des 2026)

- Sesi `auth_session` (cookie untuk web, Bearer untuk Android), `/api/stream`, 20 endpoint tablet, `openapi.json` dan `docs/api/tablet-android.md`.
- Bukti: gerbang parity 226 case, 24 dari 24 handler lulus dua kali dari reset segar, tanpa entri allow baru.
- Review akhir: request tulis tetap selesai walau klien putus, batas PIN tahan request paralel (B-15), token tablet dicek unit dan operator (B-14).
- Masuk `main` lewat PR #2 (6 Des).

### Fase 5: domain control room (6 sampai 11 Des 2026)

- 4 gelombang (Task 1 sampai 27) plus catch-up `dev` lama C0 sampai C7 (basemap, overlay, tile, assign unit, mapconv), jadi 168 handler, bukan 150.
- Bukti gerbang akhir T28/T29 (10 Des): `make parity PARITY_GATE='* /api/*'` 1015 case, 0 beda, 168 dari 168 handler; `docs/api/openapi.json` 168 `operationId` (10 Des; 169 sejak `GET /api/ui/context`, satu route khusus fms-be; 173 sesudah catch-up `2258cc9e`); `make check` hijau.
- Review akhir T31: tanpa blocker; temuan kecil (helper `zodx`, `jsstr`, SQL jalan dan rambu bersama) digabung 11 Des, gerbang ulang tetap 1015/0.
- Jawaban Abel untuk Q-P3 sampai Q-P5 masuk 11 Des (`docs/QUESTIONS.md`).
- Masuk `main` lewat PR #4 (11 Des, `80017c2`).

### Fase 6 dan 7

Fase 6 sedang jalan (27 Des: fms-fe versi yang membaca semua data dari fms-be sudah di `main`, PR fms-fe #3), rencana di repo `fms-fe` (`docs/superpowers/plans/2026-12-11-phase-6-fms-fe.md`). fms-be menambah `GET /api/ui/context` (PR #35, masuk `main` bersama PR #42): halaman Next lama membaca profil site, zona waktu, jadwal shift dan sesi langsung dari DB, `fms-fe` tidak punya DB, jadi satu route ini penggantinya. Tanpa pasangan di app lama, jadi tanpa case parity; tesnya `TestUIContext`. Fase 7: load test, backup, runbook, deploy (persiapan di issue #27, #29).

## Pustaka tambahan (aturan 9)

- `github.com/caarlos0/env/v11` (v11.4.2, MIT): baca env ke struct, termasuk wajib, default, dan durasi. Dipilih supaya tidak menulis parser env sendiri (Task 3).
- `github.com/danielgtaylor/huma/v2` (v2.41.0, MIT) dengan adapter `humago` di `http.ServeMux`: routing, validasi input, dan `openapi.json` untuk kontrak Android. Sesuai DESIGN bagian 8 (Task 4).

- `github.com/jackc/pgx/v5` (v5.13.0, MIT) dan `github.com/redis/go-redis/v9` (v9.24.1, BSD-2): driver Postgres dan Redis, sesuai DESIGN bagian 8 (Task 5).

- `github.com/amacneil/dbmate/v2` (v2.38.2, MIT) sebagai library: menjalankan migrasi yang di-embed, format file sama dengan backend lama (`-- migrate:up`). Dengan `pkg/driver/postgres` (lib/pq ikut masuk) (Task 6). Sudah ada di `tools/go.mod` sebagai alat bantu, sekarang juga di `go.mod`.
- `go.yaml.in/yaml/v3` (v3.0.6, Apache-2.0 dan MIT): baca file case dan `allow.yaml` di harness parity. Pengganti `gopkg.in/yaml.v3` yang sudah tidak dirawat (Task 9).

Fase 2 (hanya dua modul baru di `go.mod` sejak Fase 1, sisanya tidak berubah):

- `github.com/riverqueue/river` dan `river/riverdriver/riverpgxv5` (v0.51.2, **MPL-2.0**, bukan MIT seperti tertulis di rencana): antrean job di Postgres, sesuai DESIGN bagian 8. MPL-2.0 copyleft per file: aman dipakai sebagai dependensi tanpa diubah, hanya file River yang kita ubah yang harus dibuka. River masih v0.x (belum 1.0), jadi versinya dikunci persis. Ikut masuk sebagai indirect: `river/riverdriver`, `river/rivershared`, `river/rivertype` (semua v0.51.2, repo dan lisensi sama). Dipakai di `internal/migrate` (tabel River dibuat oleh `migrate up`). Worker job menyusul di Fase 3 (Task 2 Fase 2).
- `github.com/jackc/puddle/v2` (v2.2.3, MIT, Fase 3): sudah ikut sebagai indirect lewat pgx, sekarang direct karena `dbwriter.IsTransient` memeriksa `puddle.ErrClosedPool`. Tidak ada modul baru.
- `golang.org/x/crypto` (v0.60.0, BSD-3): `bcrypt` untuk akun developer di `fmsctl seed` (cost sama dengan `bcryptjs` lama). Auth di Fase 4 juga akan memakainya (Task 5 Fase 2).
- `golang.org/x/sync` (v0.25.0, BSD-3): `singleflight` di `internal/sitestate`, supaya banyak request yang bersamaan memicu satu pemuatan jadwal shift. Sudah ada sebagai indirect, sekarang direct (Fase 4 Task 3).
- `golang.org/x/text` (v0.44.0, BSD-3): `collate` dan `language` di `internal/attendance/rows.go`, supaya urutan nama dan kode unit sama dengan `localeCompare` ICU di JS. Sudah ada sebagai indirect, sekarang direct (Fase 5 gelombang 2). Tidak ada modul baru.
- `github.com/xuri/excelize/v2` (v2.11.1, BSD-3, Fase 5 Task 1 dan 3): tulis Excel di `internal/xlsx` dan baca Excel di harness parity (`CompareXLSX`) serta impor fleet. Menulis xlsx sendiri jauh lebih dari 100 baris. Ikut masuk sebagai indirect: `github.com/xuri/efp`, `github.com/xuri/nfp`, `github.com/richardlehane/mscfb` v1.0.9, `github.com/richardlehane/msoleps` v1.0.6, `github.com/tiendc/go-deepcopy` v1.7.2.
- `modernc.org/sqlite` (v1.64.0, BSD-3, catch-up C4a, D-P5-10): membaca file tile MBTiles (SQLite) di `internal/sitemap`. Go murni tanpa cgo, jadi image statis tetap jalan. Ikut masuk sebagai indirect: `modernc.org/libc` v1.80.1, `modernc.org/mathutil` v1.7.1, `modernc.org/memory` v1.12.1, `github.com/dustin/go-humanize` v1.1.0, `github.com/google/uuid` v1.6.0, `github.com/mattn/go-isatty` v0.0.24, `github.com/ncruces/go-strftime` v1.1.0, `github.com/remyoudompheng/bigfft`.
- Tidak ada library untuk turf, point-in-polygon, robust-predicates, atau graf: semuanya ditulis tangan sebagai port (turf 7.4, point-in-polygon-hao 1.2.4, robust-predicates 3.0.3) karena tiap port di bawah beberapa ratus baris dan harus sama sampai bit dengan versi JS yang dikunci. Alat bantu baru di luar `go.mod`: sqlc v1.31.1 (`tools/go.mod`), Node v24.22.1 dan `tsx` dari repo lama (hanya untuk dua script `tools/seeddump` dan `tools/vectors`).

## Catatan sesi

Catatan sesi baru ditulis di sini, yang terbaru di atas. Catatan lama (2 sampai 11 Des 2026) ada di git history.

- 2 Jan 2027: **`ingest` di compose server**, branch `feat/mceasy-integration`: service `ingest` di profil `mceasy`, akun Redis yang cuma bisa `XADD` ke `tlm:raw`, `fmsctl health ingest`. Tanpa profil itu server tidak berubah dan akun Redis-nya mati.
  - Dites di container cloud dengan `deploy/compose.yml` (db, redis, migrate, dua worker, ingest; image disusun dari binary branch ini dengan isi sama seperti `Dockerfile`): webhook mbma dan wbn masuk ke site masing-masing saja, secret salah 401, 9 perintah Redis lain ditolak, Redis mati 15 detik lalu hidup lagi: 3 titik yang dikirim selama mati tersimpan semua. Mode `log`: cuma alamat ber-token yang diterima dan token tidak masuk log.
  - Ketemu: Compose tidak membuat ulang Redis waktu `redis_acl` berubah, perintahnya ditulis di `docs/DEPLOY.md`.
  - Site uji GPS bka di profil `bka`: cuma worker, tanpa simulator dan mapconv, isinya unit `SEED_GPS_UNITS` saja. Dites dengan api, ingest dan tiga worker: bka terisi 1 unit, 0 ritase, 0 fleet aktif, webhook uji cuma masuk ke bka, telemetri mbma dan wbn tetap 0, akun Redis `worker-bka` ditolak di nomor mbma.
  - Belum dites: `docker build` dari `Dockerfile`, web, simulator dan mapconv di compose ini (tidak berubah), server asli, kiriman McEasy asli.

- 2 Jan 2027: **Kejar-ketinggalan ke lama `ef80d817` (GPS McEasy), branch `feat/mceasy-integration`, sudah digabung dengan `main` `ea5e566`.** Isi lama sejak `6c092b59` cuma 6 commit tanpa migrasi dan tanpa route API baru.
  - Jadi: `cmd/ingest` dan `internal/ingest` (webhook lokasi McEasy untuk semua site, ditulis ke `tlm:raw`), `SEED_GPS_UNITS` dan `GPS_ONLY_SITES` di `fmsctl seed` dan `fmsctl site add`, `make ingest`, `/app/ingest` di image. Vector baru `ingest` (70 case) dan `gps-units` (10 case).
  - Tidak diport: kamera peta yang mengikuti unit di luar area site (kode web, tempatnya di fms-fe) dan `GPS_ONLY_SITES` di simulator (simulator tetap di repo lama).
  - Sengaja beda dari lama: tanggal yang tidak ada (30 Feb) di `last_packet` ditolak, lama menggesernya ke bulan berikutnya.
  - Lama lawan Go dijalankan berdampingan: 19 request yang sama, dengan dan tanpa token, status, isi jawaban dan titik di `tlm:raw` sama. Seed site khusus GPS di dua database: 51 tabel, jumlah baris sama. Bedanya cap waktu seed, hash PIN (salt), pembulatan koordinat di bawah 1e-15, dan `shift_date` target mundur satu hari karena dicoba jam 03:24 WITA: fixture digeser per hari UTC, perilaku lama seed Go.
  - Ujung ke ujung: webhook, `cmd/ingest`, `tlm:raw`, `cmd/worker`, satu baris di `telemetry` dan `live:unit:<kode>`.
  - Hasil: gen-check, openapi-check, fmt-check, lint (0 issues), fma-check, vuln lulus. `go test -race -p 1` per paket di 3 slot tes: 84 dari 85 paket ok (`cmd/ingest` gagal sekali karena koneksi cadangan klien tes menahan shutdown 5 detik, tesnya dibetulkan, lalu lulus 8 kali diulang). Yang gagal `cmd/worker` `TestManualClockNeedsFds`: gagal juga di `feat/catchup-6c092b5` tanpa perubahan ini, di container Linux yang sama.
  - Belum dites: signature dengan kiriman McEasy asli (belum ada akses), `docker build`, dan parity HTTP penuh (route API tidak berubah).

- 2 Jan 2027: **fms-be #50 dan fms-fe #6 masuk `main` bersamaan.** Belum di-deploy.

- 2 Jan 2027: **Compose server (issue #27)**: `deploy/compose.yml`, `deploy/.env.example`, `fmsctl health` untuk healthcheck api, batas waktu `fmsctl` 5 jadi 30 menit. Cara pakai: `docs/DEPLOY.md` bagian Jalan di server.
  - Dites di laptop (mbma dan wbn, image dari branch ini dan fms-fe #7): semua service sehat, login dan halaman jalan, batas login mencatat alamat pemakai, tiap layanan cuma bisa membuka bagian Redis miliknya, peta 5,6 MB dan 41 MB diunggah lewat web dan terkonversi, mati 4 detik dan menyala lagi 20 detik dengan data utuh.
  - Belum dites: server asli, HTTPS lewat reverse proxy.

- 2 Jan 2027: **Kecepatan halaman Semua site dan rencana pindah data** (cuma docs).
  - Diukur di laptop, database baru `fms_speed_0102` (mbma 193 unit dan wbn 61 unit, dua worker dan dua simulator `live`, 464 MB), laptop sedang berat (load 36 sampai 67). `GET /api/sites` tengah 35 ms, p95 200 ms; `GET /api/sites/tv` tengah 77 ms, p95 421 ms; 20 request bersamaan paling lama 977 ms. 922 request, tidak ada yang gagal dan tidak ada site yang lewat batas 1,5 detik. Di browser (fms-fe `edba5b0`, build produksi) kartu tampil: `/sites` tengah 212 ms, `/tv` 366 ms. `internal/sites` tidak perlu diubah.
  - Belum diukur: server asli, histori lebih dari 30 hari, lebih dari dua site.
  - Rencana pindah data lama ke fms-be: `docs/superpowers/plans/2027-01-02-import-one-site-database.md`.

- 30 Des 2026: **Kejar-ketinggalan ke lama `6c092b5` (multi-site, CCR, performance, haul plan, tablet sync): semua 7 task selesai, `feat/catchup-6c092b5`, lokal, belum di-push.** Rencana dan celahnya di `docs/superpowers/plans/2026-12-30-catchup-6c092b5.md`, keputusan per langkah di `.superpowers/sdd/2026-12-30-catchup-6c092b5/progress.md` (tidak di-commit).
  - Jadi: satu database dengan schema `core` dan satu schema per site, alamat `/<site>/api/...`, login dan sesi control room di `core`, role per site, halaman Pengguna, log aktivitas dari dua audit, kartu site (`/api/sites`) dan layar TV (`/api/sites/tv`), satu worker per site dengan kunci per schema.
  - Bukti: `cmd/api/front_test.go` (dua site, token dan data tidak bocor, satu site mati yang lain jalan, stream terpisah), `internal/sites` (site yang menggantung cuma merugikan kartunya sendiri), dan coba langsung mbma + wbn di database `fms_app` dengan 2 worker dan 2 simulator: dua-duanya `live`.
  - Task 5 dan 6 (31 Des): CCR (koreksi trip, tutup shift, kontrol unit), haul plan, batas hauler per fleet, laporan dengan grup haul, antrean tablet (`clientId` disimpan sekali), preview peta, data dan seed. `internal/contract` sudah dihapus, semua route punya handler asli.
  - Tes: 90 paket hijau di `4e566f9` (tanpa `-race`), lint, `gen-check`, `openapi-check` dan `vuln` bersih.
  - Task 7 (31 Des): parity HTTP lawan app lama `6c092b5` 1087 case 0 beda dan gate `* /api/*` lulus 201 dari 201 handler; replay worker lama lawan baru (2 jam bka) 20 tabel, 8 jenis event, 0 beda; golden dan `parity/live-fixture.json` dibuat ulang dari worker lama `6c092b5`. 12 entri baru `parity/allow.yaml` (termasuk rule baru `number-close`) disetujui Abel 2 Jan 2027. Tes penuh dengan `-race`: 90 paket, tidak ada data race. Putaran pertama 2 tes merah (`TestTabletRenewal` kena `sim:clock` sisa paket lain, `TestTabletStreamSessionClosedEndsStream` kena cek yang sudah mulai sebelum sesi ditutup); tesnya dibetulkan dan paket `auth` dan `tablet` diulang penuh, hijau.
  - Salinan app lama untuk vector, i18n dan parity: clone sendiri dari `perspective-fms`, checkout `6c092b598bf362d91b39a357e3a04d006f7de149` sebagai branch lokal `dev` (`build-old.sh` memakai `git archive dev`), `pnpm install --offline`, lalu `tools/vectors/run.sh <salinan> <modul> <commit>`. Jangan memakai checkout aslinya, sesi lain bekerja di situ.

- 27 Des 2026: **Dua bug kecil diperbaiki di `fix/i18n-fleet-spaces-canceled-log`.** Saran pindah truk sekarang diterjemahkan juga kalau nama fleet memuat spasi (`patternFixes`, sengaja beda dari app lama), dan `GET` yang dibatalkan browser dicatat satu baris INFO status 499, bukan ERROR 500. Rinciannya di `docs/QUESTIONS.md`.
  - Hasil: `go test -race -p 1` 76 paket ok, dijalankan bertahap: 8 paket (`replacement`, `replay`, `report`, `road`, `route`, `seed`, `settings`, `shiftplan`) gagal di run pertama saat Postgres Docker restart karena beban laptop, lalu lulus semua waktu diulang. gen-check, openapi-check, fmt-check, lint (0 issues), fma-check, vuln lulus. Parity penuh tidak diulang.

- 26 Des 2026: **Kejar-ketinggalan ke lama `2258cc9e` selesai dan sudah di `main` (PR #42, merge `fd54c87`, 27 Des; belum di-deploy).** `2258cc9e` isinya sama dengan `dev` lama `f32ebee` (tree `3bf50eb`). Masuk: merge period (`fromAt`/`toAt`, satu zona waktu site, setelan zona tampilan dibuang), site (database per site, profil mbma, `GET /api/map/site/{file}`, profil site terkunci 409), tablet (HM otomatis, ritase per operator, `operatorId`/`operatorRit` di event cycle), `GET /api/ui/context` (zona site + id merek aktif dari `brand.Active`), `GET /api/brand/{file}`. 172 handler; `openapi.json` 173 `operationId` (plus `GET /api/ui/context`). Katalog `en.json`, 29 vector, fixture bka/wbn, `handlers.yaml`, openapi dibuat ulang dari `2258cc9e`. Perbaikan sesudah merge: lint `cyclop` (helper `p2hFormGaps`, `p2hCheckHM`, `cycleDispatch`, `cycleOperatorRit`, perilaku sama), `goconst`, golines, tes status 8 kode editor site (`TestCustomCodeStatusSiteEditor`), allow `updatedAt` untuk `settings-save-old-zone`, dua case "bukan truk" pakai `GR-01` (seed bka tanpa excavator, `EX-01` sekarang 404 di dua sisi), `TestLiveFixture` 35 unit (dulu 40).
  - Hasil (semua dijalankan di sesi ini): `make parity PARITY_GATE='* /api/*'` di commit terakhir: `1025 case(s), 0 with diffs`, satu baris gate `POST /api/settings/site-profile: no 2xx case` (selalu 409, diterima sesuai `parity/README.md`), image lama `fms-parity-old-web:2258cc9e`. Replay CI: golden dibuat ulang dari worker lama `2258cc9e` (fixture bka baru menggeser semua waktu), lama lawan Go `20 tabel, 8 jenis event, 0 diff`; `parity/live-fixture.json` dibuat ulang. `go run ./cmd/parity check`: 1025 case, 172 dari 172. `make gen-check`, `make openapi-check`, `scripts/check-migrations.sh ... 2258cc9e` (49 migrasi cocok), `make vuln` (`No vulnerabilities found.`) lulus.
  - `make check` **tidak hijau dalam satu run**: run terakhir lint lulus, 74 paket ok, `internal/tablet` dan `internal/trail` gagal karena Postgres Docker restart di tengah run (log: `untracked child process ... exited with exit code 2`, lalu `in recovery mode`; bukan query kita). Diulang sendiri: `internal/trail` ok, `internal/tablet` ok (440 dtk, `-race -p 1`). Sekali `TestStateShapeAndOrder` gagal dengan `loginAt`/`endsAt` jam dinding: `siteclock.Now` memakai jam dinding kalau `HGET sim:clock` lebih dari 300 ms (lama `siteNow` menunggu tanpa batas), cocok dengan login 3,5 dtk saat beban tinggi, tapi tidak terbukti dari log. Diulang `-count=3` dan `-count=5` lulus.
  - Tes ulang sore 26 Des (kode sama dengan `2a4ac12`, sesudah itu cuma docs), Postgres stabil: **semua bagian `make check` lulus**, dijalankan per bagian, bukan satu perintah: gen-check, openapi-check, fmt-check, lint (0 issues), fma-check, vuln, dan `go test -race -p 1 -count=1` dalam dua kelompok bersamaan (slot tes 8 dan 9, database baru): 76 paket ok, 0 gagal. `make parity PARITY_GATE='* /api/*'`: `1025 case(s), 0 with diffs`, cuma `POST /api/settings/site-profile: no 2xx case`. Replay 2 jam bka terhadap golden yang di-commit: worker lama (`--ref 2258cc9e`) dan worker Go sama-sama `20 tabel, 8 jenis event, 0 diff`. `make replay-golden` sengaja tidak dipakai: perintah itu mengambil `dev` lokal repo lama (`f17cba9d`, lebih tua dari `2258cc9e`) dan menimpa golden.
  - Tes browser fms-fe (dijalankan sesi FE terhadap `2a4ac12`): 93 lulus, 8 dilewati, 1 gagal karena beban lalu lulus 3 kali diulang.
  - PR #42: CI lulus 5 dari 5 job, isi PR #35 ikut masuk. Next sebelum deploy: backup dan coba migrasi di salinan data (`trail_hourly` dikosongkan; gagal kalau ada `fleet.load_geofence_id` kosong), naikkan fms-be dan fms-fe bersamaan (bentuk JSON laporan berubah), pastikan Android menerima `fleet.loaderUnitId` null.

- 23 Des 2026 (cuma catatan, tanpa kode): **target kejar-ketinggalan bergeser.** `perspective-fms` `main` sekarang `0b04318`, 8 commit sesudah `1b7ae31`. Rombongan meeting 11 Des Abel (`c59b2fa`, `56a2086`, `6842886`, `cd33a91`): HM otomatis, popup tablet, ritase per operator, satu zona waktu, `SearchSelect`, `PeriodRange` dengan `fromAt`/`toAt`, versi app, migrasi `20261214000000_session_hm_system` dan `20261214000100_drop_display_setting`. Lalu Kholil: HM bisa diketik lagi terisi HM sistem + zona waktu site di `state.shift` (`f429888`), satu database per site + profil `mbma` + `GET /api/map/site/[file]` (`e8817d3`), merek + `GET /api/brand/[file]` (`0b04318`). Jadi ada 2 handler baru (172 handler) dan `GET /api/tablet/stream` ikut berubah. Sudah dikerjakan 26 Des (lihat catatan di atas).

- 12 Des 2026: **Kejar-ketinggalan ke `1b7ae31`, grup A (`feat/catchup-1b7ae31`)**: port `9834d03` lama, fleet dikunci ke front loading (`load_geofence_id` wajib, `loader_unit_id` boleh null sebagai riwayat, kode `FLEET_FRONT_IN_USE`, `DEFAULT_LOAD_MIN` 3,5): Setting fleet (`fronts`), impor fleet, dispatch, assignment, pengganti (cari pengganti excavator dihapus dari kandidat), chat, demo, units, worker kpi/dispatch, domain fleet-draft/fleet-plan/match-factor/replacement, migrasi `20261209000000_fleet_front_key`. Fixture bka/wbn, vector, katalog `en.json` dan `parity/handlers.yaml` (170 handler) dibuat ulang di `dev` lama `cb54d43`. Bug lama ikut disalin: broadcast fleet tanpa excavator menghitung penerima `null` dan publish ke `ui:unit:null`. Parity grup A (fleets, fleet-import, dispatch, dispatch-assign, replacements, zz-demo, units, tablet-assign, chat; 287 case): 2 beda, keduanya milik grup lain (`demo-zz-restore`: `urgent` dan `loadMin` geofence, grup B; `trail-errors`: jendela jejak 72/168 jam, grup C). Tes lama yang menguji excavator pengganti dan kartu alat muat dihapus seperti di repo lama.

- 11 Des 2026: **Q-P3-4 diperbaiki (`fix/alert-dedupe`)**: alert worker tanpa tabel event sendiri tidak dobel lagi saat batch diulang sesudah crash. Migrasi `20261211083907_fmsbe_alert_dedupe` membuang duplikat lama (id terkecil disimpan, aktivitas selain `created` dipindah ke situ) lalu membuat indeks unik parsial `alert_worker_once_key` (jenis, unit, `created_at`, `ref_id`, `payload.geofenceId`) untuk idle, offline, geofence_violation, hm_missing, BBM tamper (`fuel_anomaly` tanpa `ref_table`), fatigue dan left_dump_loaded. `InsertAlert` pakai `ON CONFLICT DO NOTHING`; `alert.InsertOnce` mengembalikan nil kalau kunci sudah ada, jadi tidak ada publish. Cek `AlertExists` (fatigue, left_dump_loaded) diganti indeks yang sama. Replay CI (`cmd/replay run --side new ... --until 2026-11-05T00:00:00Z` lalu `diff` dengan golden): 0 diff, `worker-allow.yaml` tidak berubah.
- 11 Des 2026: toolchain Go go1.27.4 ke go1.27.5 (go.mod, tools/go.mod, Dockerfile `golang:1.27.5-bookworm` digest baru), x/net v0.63.0 ke v0.64.0, x/crypto v0.59.0 ke v0.60.0. Alasannya govulncheck merah: GO-2026-7052, 7051, 7049, 7039, 7038, 7037. Sesudahnya `No vulnerabilities found.` (PR #33)
- 11 Des 2026: TODO dan pertanyaan terbuka dipindah ke GitHub issues #5 sampai #29 (label `todo`, `question`, `bug`). Release `replay-2026-12-03` dibuat dengan aset `bka-2026-11-05-DS.interp.ndjson.gz`, `make replay-data` lulus. Jawaban Abel 11 Des dicatat di `docs/QUESTIONS.md`.
