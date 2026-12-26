# fms-be

Backend Perspective FMS (sistem manajemen armada tambang), ditulis ulang dalam Go. Tujuannya satu: berperilaku persis sama dengan backend `perspective-fms` yang sekarang (Next.js), supaya web `fms-fe` dan aplikasi tablet Android bisa memakainya.

Keputusan desain ada di `docs/DESIGN.md`. Posisi kerja terakhir ada di `docs/PROGRESS.md`.

## Yang harus ada dulu

- Docker Desktop (untuk Postgres dan Redis)
- Go 1.21 atau lebih baru (proyek ini memakai Go 1.27; Go akan mengunduh versi yang pas sendiri)

## Cara pakai

Perintah di bawah dijalankan di MacBook, di folder repo ini. Daftar lengkap target `make` ada di `docs/COMMANDS.md`.

```bash
make setup
```

Cukup sekali setelah clone. Langkahnya: cek Go dan Docker, buat `.env` dari `.env.example` (kalau sudah ada tidak ditimpa), unduh library, siapkan alat bantu, pasang git hook, nyalakan Postgres dan Redis, migrasi database, lalu isi data awal profil `bka` kalau database masih kosong (`make seed-if-empty`). Aman diulang: database yang sudah berisi tidak disentuh. Kalau Docker belum jalan, setup berhenti dengan pesan `Docker belum jalan`: buka Docker Desktop, tunggu sampai siap, ulangi.

```bash
make dev
```

Nyalakan Postgres dan Redis, migrasi, jalankan worker di latar belakang, lalu jalankan API dengan hot reload (otomatis build ulang kalau kode atau SQL berubah). Worker tidak ikut hot reload: kalau kode worker berubah, hentikan `make dev` dan jalankan lagi. Cek: `curl localhost:4000/api/health`. Berhenti dengan Ctrl-C (worker ikut berhenti); container tetap hidup, matikan dengan `make down`. Mau worker saja: `make worker`. Worker membaca data dari simulator lewat Redis; satu worker saja yang aktif, worker kedua menunggu sebagai cadangan.

```bash
make infra
```

Nyalakan Postgres (127.0.0.1:5442) dan Redis (127.0.0.1:6390) di Docker saja. Port ini sengaja beda dari demo lama (5433 dan 6380); ubah lewat `DB_PORT` dan `REDIS_PORT` di `.env`. `make down` mematikannya, data tetap aman.

```bash
make mapconv-build
make mapconv
```

Peta dasar upload (GeoPDF/GeoTIFF) diubah jadi tile oleh service `mapconv`. Service ini tidak diport ke Go: yang jalan adalah image worker repo lama dengan perintah `dist/mapconv.js` (keputusan D-P5-10 di `docs/QUESTIONS.md`). `make mapconv-build` membangun image `fms-mapconv:current` dari `git archive dev` repo lama (`OLD_REPO`, bawaan `../perspective-fms`; beberapa menit, dilewati kalau commit itu sudah pernah dibangun, repo lama tidak disentuh). `make mapconv` menyalakannya di samping Postgres dan Redis (jalankan `make infra` dulu; `make mapconv` tidak menyentuh container db/redis). Container ini cuma ada di network `internal` tanpa internet (file upload yang jahat tidak bisa menghubungi luar) dan tidak membaca `.env` (secret tidak masuk). Folder petanya `data/local/site-maps`, sama dengan `SITE_MAPS_DIR` bawaan api. Status upload berubah `queued`, `processing`, lalu `ready` atau `failed`. Matikan dengan `docker compose --profile mapconv down mapconv`; `make down` ikut mematikannya. Pertama kali setelah perubahan ini, `make infra` membuat ulang container Postgres dan Redis sekali, jadi koneksi `make dev`, tes, dan stack parity yang sedang jalan putus (masuk network `internal`); datanya tetap di volume.

Di server: jangan build, kunci image worker lama di GHCR lewat digest, lalu isi alamat database dan Redis milik api (dilihat dari network `internal`) dan folder peta yang sama dengan api. Contoh isi `.env` server (digest diambil dengan `docker buildx imagetools inspect ghcr.io/perspective-team/perspective-fms-worker:<tag build 2258cc9e>`; minimal `e8817d3e`, sejak itu mapconv menulis ke subfolder `FMS_SITE`, jadi isi sama dengan site aktif api):

```bash
MAPCONV_IMAGE=ghcr.io/perspective-team/perspective-fms-worker@sha256:<digest>
MAPCONV_DATABASE_URL=postgres://<user>:<password>@db:5432/fms?sslmode=disable
MAPCONV_REDIS_URL=redis://redis:6379/0
MAPCONV_SITE_MAPS=site_maps
MAPCONV_PULL_POLICY=missing
FMS_SITE=<site>
```

`MAPCONV_SITE_MAPS=site_maps` memakai volume bernama `site_maps`; mount volume itu juga ke container api di path `SITE_MAPS_DIR`-nya. Kalau berupa folder di host, folder itu harus bisa ditulis uid 1000 (`node`). Image dibangun ulang hanya kalau mapconv di repo lama berubah.

```bash
make migrate
```

Jalankan migrasi database (`DATABASE_URL` dari `.env`). Aman diulang, yang sudah jalan dilewati. Cek status: `go run ./cmd/fmsctl migrate status`.

```bash
make migrate-new name=tambah_sesuatu
```

Bikin file migrasi baru di `db/migrations/`. Jangan edit migrasi yang sudah ada.

```bash
make seed
make seed PROFILE=wbn
make seed PROFILE=mbma
```

Isi database dari fixture (`db/fixtures/bka.sql.gz`, `wbn.sql.gz` atau `mbma.sql.gz`, data site tambang dan histori 30 hari). **Data lama di semua tabel itu hilang** (termasuk `telemetry`), dan semua sesi login (`auth_session`) dihapus, jadi tablet dan control room harus login lagi. Tanpa `PROFILE` dipakai `FMS_SITE`, lalu profil yang tersimpan di database, kalau belum ada `bka`. Kalau `FMS_SITE` diisi, profil site lain ditolak supaya database satu site tidak tertimpa data site lain. Semua tanggal digeser kelipatan hari penuh supaya data terbaru jatuh di hari ini. Isi `DEVELOPER_PASSWORD` di `.env` (minimal 12 karakter) kalau mau akun `developer` ikut dibuat; kalau kosong dilewati dengan pesan. Yang tidak boleh: `make seed` ke database yang sedang dipakai api, karena `TRUNCATE` menahan semua query sampai selesai. Hanya mengisi kalau kosong: `go run ./cmd/fmsctl seed --if-empty` atau `make seed-if-empty` (itu yang dipakai `make setup`). Seed menolak database di komputer lain (host selain `127.0.0.1`, `localhost`, `::1`, `db`) kecuali ditambah `--yes`, dan menolak fixture yang profil di headernya beda dengan yang diminta.

```bash
make reset
```

Kosongkan database di `DATABASE_URL`, migrasi lagi, lalu seed lagi (`make seed`). Data di database itu hilang. Hanya mau jalan untuk host `127.0.0.1` atau `localhost`.

```bash
make gen
make gen-check
```

`make gen` membuat ulang kode Go dari query SQL di `db/queries` (sqlc, hasilnya di `internal/dbgen`, jangan diedit tangan). `make gen-check` gagal kalau kode itu belum di-generate; sudah ikut `make check` dan CI. `make fma-check` membangun kode untuk arm64 dan gagal kalau ada instruksi gabungan kali-tambah (hasil hitungan bisa beda bit dengan JS); juga ikut `make check` dan CI.

```bash
make check
```

Cek kode yang di-generate (`gen-check`), `openapi.json` (`openapi-check`), format, lint, instruksi FMA (`fma-check`), tes, dan celah keamanan. Harus hijau sebelum commit. `make test` menjalankan paket satu per satu (`-p 1`) karena semua paket memakai Redis tes yang sama. Git hook yang dipasang `make setup` menjalankan cek format dan lint otomatis sebelum commit, dan menolak pesan commit yang bukan bentuk `tipe(scope): pesan` (pesan `Merge ...`, `Revert "...`, `fixup!` dan `squash!` tetap boleh) atau yang memuat atribusi Claude.

## Kontrak API untuk Android

`docs/api/openapi.json` adalah daftar lengkap endpoint (buka di Swagger Editor atau impor ke Postman). `docs/api/tablet-android.md` adalah panduan untuk Bang Kholil: login dengan header `X-FMS-Client: android`, token Bearer, bahasa pesan error, event live (SSE), cara menyambung ulang, dan kode error. Rencana integrasi data unit asli lewat McEasy (jalur data, jalur perintah, pertanyaan terbuka) ada di `docs/integrations/mceasy.md`.

```bash
make openapi
make openapi-check
```

`make openapi` menulis ulang `docs/api/openapi.json` dari route yang terdaftar (tanpa database dan Redis). Jalankan setiap kali route, isi body, atau kode error berubah, lalu commit hasilnya. `make openapi-check` gagal kalau berkas itu sudah usang; sudah ikut `make check` dan CI.

## Fixture seed dan test vector (jarang dipakai)

Script ini membaca repo lama `perspective-fms` (hanya baca, tidak mengubah). `seeddump.sh` dan `vectors/run.sh` butuh **Node 24** (dan `pnpm install` yang sudah jalan di repo lama); `sitedata/sync.sh` hanya butuh git, tanpa Node. Dijalankan di MacBook, di folder repo ini; repo lama harus bersih dan sama dengan branch `dev` untuk bagian yang dipakai.

```bash
tools/seeddump/seeddump.sh /path/ke/perspective-fms bka
tools/seeddump/seeddump.sh /path/ke/perspective-fms wbn
tools/seeddump/seeddump.sh /path/ke/perspective-fms mbma
```

Membuat ulang `db/fixtures/<profil>.sql.gz` dengan menjalankan seed TypeScript lama di database sementara (`fms_seeddump_<profil>`, dibuang sesudahnya) di Postgres milik fms-be, jadi `make infra` harus sudah jalan. Dipakai kalau seed lama berubah. Argumen ketiga opsional: ref git repo lama (bawaan `dev`).

```bash
tools/vectors/run.sh /path/ke/perspective-fms mining
```

Membuat ulang `testdata/vectors/<modul>.json`, yaitu input dan keluaran fungsi domain lama yang dipakai tes Go sebagai kunci jawaban. Modul yang ada (29): `jsmath`, `format`, `mining`, `mining-worker`, `shift`, `shift-rules`, `geo`, `graph`, `sta-location`, `siteconfig`, `messages`, `channels`, `detectors`, `jsjson`, `interpreter`, `dispatch`, `access`, `assignment`, `fit-check`, `live-filter`, `p2h`, `i18n-data`, `period`, `fleet-plan`, `fleet-draft`, `fleet-text`, `unit-period`, `dxf`, `urgent`. Beberapa modul juga membaca kode app lama di luar `packages/` (misal `apps/web/src/lib`, modul `roads` untuk `dxf`), jadi script ikut menjaga folder itu. Script menolak jalan kalau kode domain di repo lama beda dengan `dev` atau Node bukan v24 (angka dan tanggal diformat oleh ICU Node, versinya harus sama). Modul baru: tulis `tools/vectors/cases/<modul>.ts`, jalankan script, lalu panggil `testvec.Run(t, "<modul>", handlers)` di tes Go.

```bash
tools/sitedata/sync.sh /path/ke/perspective-fms
tools/sitedata/sync.sh /path/ke/perspective-fms --check
```

Menyalin data site dan logo yang ikut di dalam binary dari repo lama, untuk bka (`data/master`, `data/site`), `profiles/wbn` dan `profiles/mbma`: total 77 file. File yang tidak dipunyai satu profil tidak disalin, bka yang dipakai. Tujuannya:

- `internal/siteconfig/data`: `site.json`, `units.json`, `commodity-profiles.json`, dan file peta (`site-layout.geojson` untuk `GET /api/map/layout` dan nama pit di papan Dispatch, 10 file lain untuk `GET /api/map/site/{file}`).
- `internal/master/data`: `breakdown-categories.json`, `operators.json`, `delay-codes.json`, `quick-messages.json`.
- `internal/fleet/data`: `fleets.json`. `internal/demo/data`: data Demo Panel.
- `internal/brand/data`: semua merek di `data/brands` (nama dan logo).

Semua lewat `git show <ref>:<path>` (bawaan `dev`). Dengan `--check` tidak ada yang disalin; script keluar dengan kode 1 kalau ada file yang beda. Jalankan kalau data site di repo lama berubah, sebelum membuat ulang vector `siteconfig`.

```bash
tools/i18n/sync.sh /path/ke/perspective-fms
tools/i18n/sync.sh /path/ke/perspective-fms --check
```

Menulis `internal/i18n/data/en.json` (kamus Inggris lama: `EN`, `EN_DATA`, `EN_PATTERNS` dan label P2H) dari `git archive dev` repo lama. Butuh Node 24 dan `node_modules` repo lama. File itu dibuat, tidak ditulis tangan; teks khusus fms-be ada di `internal/i18n/en.go`. Dengan `--check` tidak ada yang ditulis, keluar dengan kode 1 kalau beda. Jalankan kalau kamus di repo lama berubah.

```bash
tools/replay/record.sh /path/ke/perspective-fms bka
tools/replay/record.sh /path/ke/perspective-fms wbn --hours 2
```

Merekam satu shift simulasi dari repo lama (lewat `git archive dev`, repo lama tidak diubah, butuh Node 24) ke `testdata/replay/`. Rekaman ini kunci jawaban tes worker. File di atas 25 MB (sekarang hanya `bka-2026-11-05-DS.interp.ndjson.gz`) tidak masuk git; diunduh dari GitHub release `replay-2026-12-03` (dipublikasikan 11 Des, `make replay-data`), lalu cek dengan `shasum -a 256 -c <file>.sha256` di folder itu. Format: `testdata/replay/README.md`.

## Replay worker

Tes utama worker: satu shift simulasi yang sudah direkam dimasukkan ke worker TypeScript lama dan ke worker Go dengan jam yang dikendalikan, lalu isi database (20 tabel), 8 jenis event, dan key Redis keduanya dibandingkan. Kalau ada beda, harus nol, atau tercatat sebagai beda yang disetujui. Dijalankan di MacBook, di folder repo ini. Butuh repo lama di `../perspective-fms` dan **Node 24**, tapi hanya untuk merekam dan untuk sisi worker lama; sisi Go dan perbandingannya tidak butuh Node.

```bash
make replay-up
```

Nyalakan dua Redis khusus replay: `127.0.0.1:6391` (worker lama) dan `127.0.0.1:6392` (worker Go). Ubah port lewat `REPLAY_OLD_REDIS_PORT` dan `REPLAY_NEW_REDIS_PORT`. Jangan pakai `docker compose --profile replay up` polos: dari folder lain itu ikut membuat ulang Postgres dan Redis utama.

```bash
make replay
make replay UNTIL=2026-11-04T23:00:00Z
```

Jalankan sisi lama, sisi Go, lalu bandingkan; laporan di `parity/out/replay/report.md`. Satu shift bka penuh sekitar 2 jam per sisi, wbn 2 jam sekitar 2 jam di sisi lama dan 22 menit di sisi Go, `UNTIL` memotongnya (jam rekaman asli). Tiap tick menulis satu baris progres ke stderr. Kalau berhenti, pesan error menyebut tunggu mana yang gagal dan status worker; `unexpected EOF` dengan `worker: masih jalan` berarti koneksi ke Postgres/Redis Docker putus, bukan worker lama mati (cek `docker ps`, lalu ulangi). Pakai database sementara `fms_replay_old` dan `fms_replay_new` di Postgres compose, dan menolak host selain komputer ini. Rekaman besar diunduh dulu dengan `make replay-data` (butuh `gh`; release `replay-2026-12-03`, dipublikasikan 11 Des). Worker lama dijalankan dari salinan `git archive dev` repo lama, repo itu tidak diubah.

```bash
make replay-golden
```

Hasil worker lama untuk 2 jam pertama bka, di-gzip ke `testdata/replay/golden/`, supaya CI (job `worker-replay`) cukup menjalankan worker Go tanpa Node. Dibuat ulang kalau rekaman atau data awal bka berubah. Sesudah itu buat ulang juga `parity/live-fixture.json` (data live untuk stack parity di bawah), lalu commit:

```bash
PARITY_NOW=2026-12-03T02:00:00Z tools/parity/live-fixture.sh
```

Beda yang diizinkan ada di `parity/worker-allow.yaml`. Tiap baris wajib punya alasan dan persetujuan Abel. Sekarang isinya dua kolom yang diisi `now()` oleh database (`audit_log.ts`, `dispatch_order.created_at`). Tes crash: tambahkan `--crash-after-flush 100` ke `go run ./cmd/replay run --side new ...`; worker Go dimatikan sesudah menulis batch ke-100 dan sebelum konfirmasi, dinyalakan lagi, lalu hasilnya dibandingkan dengan jalan biasa. Beda yang wajar dicatat di `docs/PROGRESS.md`.

## Slot tes

Pub/sub Redis berlaku untuk seluruh server, bukan per nomor database. Jadi dua tes yang jalan bersamaan di Redis yang sama bisa saling ganggu. Solusinya slot: satu slot berisi satu database Postgres dan satu Redis sendiri. Ada 9 slot (1 sampai 9). Satu agen atau satu terminal pakai satu slot.

```bash
make test-env N=1
```

Perintah ini membuat database `fms_test_s1` dan Redis `fms-be-test-redis-1` di `127.0.0.1:6410` (slot 2 di 6420, dan seterusnya). Aman diulang. Butuh `make infra` sudah jalan. Hasilnya dua baris `export`. Berikan nilainya ke make sebagai argumen, jangan lewat `export` atau `env`:

```bash
make check TEST_DATABASE_URL='postgres://fms:fms_dev_pw@127.0.0.1:5442/fms_test_s1?sslmode=disable' TEST_REDIS_URL='redis://127.0.0.1:6410/15'
```

Alasannya: Makefile membaca `.env` dan nilai di `.env` menang atas variabel environment, tetapi argumen make menang atas `.env`. `.env` bawaan (dari `.env.example`) mengarahkan `TEST_REDIS_URL` ke Redis dev `127.0.0.1:6390`; tes parity di `internal/parity` menolak port itu, jadi `make check` dengan `.env` bawaan gagal di sana. Tes itu juga butuh slot kedua (`TEST_DATABASE_URL_B` dan `TEST_REDIS_URL_B`) dan dilewati kalau itu kosong. Kalau menjalankan `go test` sendiri, tambahkan `-p 1`: paket yang jalan bersamaan di Redis yang sama saling melihat `PUBLISH` dan `XADD`.

## Parity ke backend lama

Stack terpisah untuk membandingkan backend lama (Next.js) dan backend baru (Go) dalam kondisi data yang sama. Tidak ada worker dan simulator. Stack ini tidak pernah menyentuh demo lama (Postgres 5433, Redis 6380, web 3200) dan tidak menyentuh Redis dev fms-be (6390). Case yang menulis tidak boleh divalidasi dengan web lama lawan dirinya sendiri di database yang sama (terhitung dua kali); lihat `tools/parity/README.md`. Detail ada di situ juga.

| Bagian | Alamat |
| --- | --- |
| web lama | `127.0.0.1:3291` |
| api baru | `127.0.0.1:3292` |
| Redis lama dan baru | `127.0.0.1:6393` dan `127.0.0.1:6394` |
| database | `fms_parity_old` dan `fms_parity_new` di Postgres compose (5442) |
| folder peta dasar | `tmp/parity/site-maps` (api baru) dan `tmp/parity/site-maps-old` (web lama), dua-duanya diisi ulang dari `parity/site-maps` tiap `make parity-reset` |

Butuh repo lama di `../perspective-fms`, Docker, dan `jq` (dipakai `tools/parity/stack.sh`). Jalankan di MacBook, di folder repo ini, satu agen saja dalam satu waktu:

```bash
make infra
make parity-build-old
make parity-up
make parity
make parity-down
```

- `make infra`: nyalakan Postgres dan Redis dev kalau belum jalan.
- `make parity-build-old`: bangun image web lama dari `git archive dev`. Lama (beberapa menit), dilewati kalau commit itu sudah pernah dibangun.
- `make parity-up`: buat dua database, migrasi, nyalakan web lama dan api baru.
- `make parity`: isi ulang kedua database dengan data yang sama (data di dua database parity diganti), lalu bandingkan jawaban dan juga efek sampingnya (isi tabel, `evt:ops`, pesan pub/sub, key Redis). Keluar dengan kode 1 kalau ada beda. Run penuh 226 case Fase 4 sekitar 5 sampai 7 menit; sekarang ada 1025 case, jadi lebih lama.
- Gerbang dipilih dengan `PARITY_GATE`, contoh Fase 4: `make parity PARITY_GATE='POST /api/auth/*,GET /api/auth/*,GET /api/stream,* /api/tablet/*'`. Hasil stack terakhir (gerbang gelombang 2 Fase 5, 7 Des): 621 case, 86 handler lulus (62 gelombang 2 plus 24 Fase 4), dua kali dari reset segar. 5 beda sisanya adalah case contoh handler yang waktu itu belum diport (units, alerts, access); gelombang 3 sudah mengport handler itu dan case contohnya diganti case gelombang 3. Gerbang gelombang 3 (Task 23) jalan 8 Des dengan image lama yang sudah dibangun ulang dari `dev` lama `09a6923`: 906 case, 13 beda, semuanya milik handler kejar-ketinggalan (catch-up C1/C2) yang waktu itu belum ada. Case catch-up ada di `parity/cases/{dispatch-assign,fleet-import,geofences,site-map,site-overlays,tablet-assign,zz-demo}`. Gerbang akhir (T28/T29, 10 Des, sesudah merge C2): `make parity PARITY_GATE='* /api/*'` hasilnya 1015 case, 0 beda, 168 dari 168 handler lulus. Gerbang catch-up ke lama `2258cc9e` (26 Des, image lama `fms-parity-old-web:2258cc9e`): 1025 case, 0 beda; gate gagal hanya di `POST /api/settings/site-profile` (tidak punya case 2xx karena selalu 409, sesuai `parity/README.md`), 171 handler lain lulus.
- `make parity-down`: matikan api dan hapus kontainer parity. Database tetap ada.
- Cek case tanpa stack: `go run ./cmd/parity check` memuat semua case, file data, roles, handlers dan allow list tanpa jaringan, lalu menulis jumlah case per handler. Hasil 26 Des (catch-up `2258cc9e`): `1025 case(s) ok, 172 of 172 handler(s) have a case`. Jalankan sebelum menyerahkan case baru.

## Catatan `.env`

- Makefile membaca `.env` sebagai sintaks Make. Tulis `KEY=VALUE` saja: tanpa tanda kutip, tanpa `$` atau `#` di dalam nilai.
- `COOKIE_SECURE`: isi `true` di server yang pakai HTTPS, supaya cookie login hanya dikirim lewat HTTPS. Di laptop biarkan `false` (kosong juga dianggap `false`). Hanya boleh `true` atau `false` persis. Nilai lain seperti `1`, `TRUE` atau `yes` membuat api tidak mau menyala dan menampilkan pesan config.
- `TRUST_PROXY`: isi `true` hanya kalau api ada di belakang proxy kita sendiri (nginx, Caddy, Traefik). Batas percobaan login lalu membaca IP klien dari entri paling kanan `X-Forwarded-For`. Kalau `false` (bawaan, kosong juga `false`), semua klien dihitung satu IP `direct`, jadi batas per IP berlaku untuk semua orang sekaligus. Jangan `true` kalau api bisa diakses langsung tanpa proxy: IP bisa dipalsukan lewat header. Hanya boleh `true` atau `false` persis; nilai lain membuat api tidak mau menyala.
- `DEMO_PANEL_ENABLED`: `true` (bawaan, kosong juga `true`) menyalakan Demo Panel. `false` membuat 5 route `/api/demo` menjawab 404, sebelum cek login. Hanya boleh `true` atau `false` persis.
- `SITE_MAPS_DIR`: folder peta dasar yang di-upload (`uploads/`, `tiles/`). Kosong berarti `data/local/site-maps` di folder kerja (tidak masuk git). Container mapconv memakai folder yang sama, jadi isi path yang sama di dua sisi.
- `FMS_SITE`: isi (`bka`, `wbn` atau `mbma`) kalau tiap site punya database sendiri, sama dengan site yang database-nya ditunjuk `DATABASE_URL`. Peta upload lalu masuk subfolder `SITE_MAPS_DIR/<site>`, dan seed menolak profil site lain. Kosong berarti satu database, tanpa subfolder. Kalau diisi, image mapconv harus dibangun dari repo lama commit `e8817d3e` atau sesudahnya; image yang lebih lama tidak kenal subfolder itu dan upload peta gagal. Mengganti isinya di server yang sudah punya peta upload: pindahkan dulu `uploads/` dan `tiles/` ke subfolder site itu.
- `FMS_BRAND`: nama produk dan logo, `btp` atau `enigma`. Kosong atau salah ketik berarti merek di `site.json` profil aktif, kalau tidak ada `btp`.
- `make test` dan `make check` berhenti dengan pesan kalau `TEST_DATABASE_URL` atau `TEST_REDIS_URL` kosong, supaya tes database tidak diam-diam dilewati. Nyalakan infra dulu dengan `make infra`.
- Database `fms_test` hanya dibuat otomatis pada volume Docker yang baru (pertama kali `make infra`). Kalau volume sudah ada dari sebelumnya dan tes bilang database `fms_test` tidak ada, buat sendiri:

```bash
docker compose exec -T db psql -U fms -d postgres -c "CREATE DATABASE fms_test OWNER fms"
```

## Cek clone baru

Setelah `make infra` jalan dan perubahan sudah di-commit:

```bash
scripts/setup-check.sh
```

Script meng-clone commit terakhir ke folder sementara, lalu memastikan `make setup` berhenti dengan pesan jelas saat Docker mati (disimulasikan, Docker tidak dimatikan), lulus saat Docker nyala, dan tidak menimpa `.env` yang sudah ada. Postgres dan Redis yang sedang jalan dipakai ulang, tidak membuat stack kedua.

## Image Docker dan CI

```bash
docker build --build-arg COMMIT=$(git rev-parse --short HEAD) -t fms-be:dev .
docker run --rm fms-be:dev /app/fmsctl
```

Image berisi dua program: `/app/api` (bawaan) dan `/app/fmsctl`. Tanpa shell, jalan sebagai user `nonroot`, membawa `/app/db/fixtures` (kerja di `/app`, jadi `/app/fmsctl seed` menemukan fixture). Contoh migrasi dari image: `docker run --rm -e DATABASE_URL=... fms-be:dev /app/fmsctl migrate up`.

Catatan deploy worker:

- `DATABASE_URL` worker harus sambungan langsung ke Postgres atau lewat PgBouncer mode session. Worker memegang kunci advisory per sesi (supaya cuma satu worker yang jalan); di PgBouncer mode transaction kunci itu bisa pindah sambungan dan lepas diam-diam.
- Setelah ganti profil site, worker keluar dengan kode 0 dan mengandalkan Docker untuk menyalakannya lagi. Pakai `restart: unless-stopped` atau `always`, jangan `on-failure` (kode 0 tidak dianggap gagal, worker tidak nyala lagi).
- Batas login memakai perintah Redis `EXPIRE ... NX`, jadi Redis server harus versi 7.0 atau lebih baru (compose dan CI memakai 8.4). Di Redis 6 login tetap jalan, tetapi batasnya dilewati dengan peringatan di log.

CI ada di `.github/workflows/ci.yml` (jalan di PR yang sudah siap review dan di setiap push ke `main`; PR draft tidak menjalankan apa pun, tandai siap dengan `gh pr ready`). Hemat menit: PR yang cuma mengubah docs (`*.md`, `.claude/`, template GitHub) melewati tes, tapi semua cek tetap muncul hijau; uji `make setup` cuma jalan kalau `Makefile`, `scripts/`, compose, `.env.example`, `go.mod` atau `ci.yml` berubah. Filternya `scripts/ci-changed.sh`. Isi job: job `check` mengosongkan disk runner dulu (sejak 7 Des `make fma-check` kehabisan disk), lalu `make gen-check`, `make openapi-check`, cek format dan lint, `make fma-check`, tes dengan `-race`, govulncheck, job `worker-replay` (worker Go lawan golden), uji `make setup` di clone baru, tolak atribusi Claude di pesan commit, lalu build image. Gerbang parity tidak ada di CI (Task 12 tidak menambahkannya; butuh repo lama dan Docker). Image hanya di-push ke `ghcr.io/perspective-team/fms-be:<sha>` kalau push ke `main`.

## Kerja tim dengan Claude Code

Setting tim ada di repo (`.claude/settings.json`, `.claude/rules/`, `.claude/skills/`), jadi semua orang dapat aturan yang sama. Setting pribadi taruh di `.claude/settings.local.json` atau `CLAUDE.local.md` (tidak ikut di-commit).

- Mulai kerja: minta Claude "mulai issue #12" (skill `mulai-task`). Branch dibuat dari `origin/main`.
- Ketemu kerjaan lain, pertanyaan, atau bug: skill `catat` bikin GitHub issue. Daftar kerjaan tidak ditulis di `docs/` lagi.
- Selesai: ketik `/selesai-task`. Claude menjalankan tes paket yang berubah, cek docs, review untuk PR besar, lalu buka PR dengan `Closes #n`.
- Pengaman (hook, kodenya di `cmd/claudehook`): gofmt otomatis; push ke `main`, `--force`, `--no-verify`, edit migration lama dan edit `internal/dbgen` ditolak; `gh pr merge` cuma bisa kalau semua cek PR hijau, dan tetap minta persetujuan.
- Hook butuh Go (sudah wajib untuk repo ini). Kalau Go tidak ada atau build hook gagal, perintah shell dan edit file diblokir sampai Go beres, jadi pastikan `make doctor` lulus.
- Cuma clone Abel yang boleh push langsung ke `main`: `git config fms.allowMainPush true` (setting lokal, tidak ikut di-commit).

## Aturan kerja

Semua aturan kode ada di `CLAUDE.md` dan `.claude/rules/`. Rencana per fase ada di `docs/PLAN.md`. Fase 2 (data dan domain) selesai, review akhir bersih; buktinya di `docs/PROGRESS.md`. Fase 3 (worker dan detektor) sudah selesai ditulis dan dites; gerbang terakhirnya (replay shift penuh, CI) dicatat di `docs/PROGRESS.md`. Fase 4 (auth, SSE, tablet) selesai dan sudah di-merge ke `main` lewat PR #2: login control room, `/api/stream`, login, logout, daftar unit, daftar operator, foto, state layar (`/api/tablet/state`), stream tablet (`/api/tablet/stream`) dan alur kerja operator (P2H, fit check, mulai kerja, status, breakdown, pesan, ack order, akhir shift, ringkasan shift). Gerbang parity Fase 4 lulus (226 case, 24 dari 24 handler); kontrak API ada di `docs/api/openapi.json` dan panduan Android di `docs/api/tablet-android.md`. Fase 5: gelombang 1 dan 2 (62 handler) ada di draft PR #4 dan gerbang parity gelombang 2 lulus (7 Des, 86 handler). Gelombang 3 (48 handler: fleet, rute custom, unit, trail, alert, tindakan korektif, laporan Excel, hak akses, log aktivitas, editor jalan, rambu dan impor DXF) sudah digabung di cabang `feat/p5-wave3-int`, gerbangnya (Task 23) jalan 8 Des. Cabang `feat/p5-catchup-int` lalu menggabung C0 sampai C7 dan T24 sampai T27 (impor fleet Excel, editor geofence, pengganti loader dan truk, Demo Panel, basemap, overlay, tile peta, peta site dan tablet, assign unit, batal order, worker assign unit, deploy mapconv; lihat `docs/QUESTIONS.md` D-P5-10). Semua 168 dari 168 handler punya kode Go dan case parity, semuanya sudah digabung. Parity penuh sebelum merge C2: 1010 case, 0 beda (10 Des); gerbang T28/T29 sesudah C2 selesai (10 Des: 1015 case, 0 beda, 168 dari 168 handler). `feat/phase-5` sudah di-push (`7e1fb86`, draft PR #4). Docs T30 selesai (10 Des). Review akhir T31 (10 Des) tanpa blocker, dua perbaikan masuk. Sisa: keputusan Abel Q-P5-4 sampai Q-P5-8. Sesudah itu catch-up ke lama `1b7ae31` lalu `2258cc9e` (cabang `feat/catchup-1b7ae31`, D-P5-15): 172 handler, parity 1025 case 0 beda (26 Des).
