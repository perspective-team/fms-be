# Parity stack

Tumpukan terpisah untuk membandingkan backend lama (Next.js) dan backend baru (Go) lewat `cmd/parity`. Tidak menyentuh demo lama (Postgres 5433, Redis 6380, web 3200) maupun Redis dev fms-be (6390).

| Bagian | Alamat |
| --- | --- |
| web lama (image dari `git archive dev` repo lama) | `127.0.0.1:3291` |
| api baru (`cmd/api`, jalan di laptop) | `127.0.0.1:3292` |
| Redis lama / baru | `127.0.0.1:6393` / `127.0.0.1:6394` |
| database lama / baru | `fms_parity_old` / `fms_parity_new` di Postgres compose (5442) |
| folder peta (`SITE_MAPS_DIR`) lama / baru | `tmp/parity/site-maps-old` (di-mount di path folder baru) / `tmp/parity/site-maps` |

**Folder peta dasar.** `SITE_MAPS_DIR` kedua sisi bernilai sama: path absolut `tmp/parity/site-maps` di laptop. Api baru membacanya langsung; web lama mendapat `tmp/parity/site-maps-old` yang di-mount di path itu (`compose.yml`, variabel `PARITY_SITE_MAPS_DIR` dan `PARITY_OLD_SITE_MAPS` dari `stack.sh`). Isi awal keduanya dari fixture `parity/site-maps/`. Sengaja dua salinan, bukan satu folder bersama: upload menulis potongan ke `uploads/<id>/part-<n>` dan id-nya sama di kedua sisi, jadi satu folder bersama membuat sisi baru melihat potongan sisi lama (daftar `received` beda palsu). `parity-up` hanya membuat salinan yang belum ada; `parity-reset` mengosongkan keduanya lalu menyalin fixture lagi, dan mengosongkan `site_basemap`, `site_overlay` beserta sequence-nya di kedua database (seed tidak menyentuh tabel itu; dilewati kalau migrasinya belum ada).

Tidak ada worker dan simulator. Kedua sisi di-seed dari fixture yang sama dengan `--now` yang sama, `sim:clock` dikunci (`paused=1`), dan key `live:*` yang sama diisi dari `parity/live-fixture.json`. Event yang dikirim tablet ke `evt:ops` tidak diproses di kedua sisi, jadi sama dengan sendirinya. Sisi worker sudah dijaga replay gate.

## Cara jalan

Satu agen saja yang memakai stack ini dalam satu waktu.

```bash
make infra              # Postgres dan Redis dev, kalau belum jalan
make parity-build-old   # build image web lama (beberapa menit; dilewati kalau commit itu sudah ada)
make parity-up          # buat database, migrate, nyalakan web lama dan api baru
make parity-reset       # seed ulang kedua database, flush Redis, kunci jam, isi live fixture, restart keduanya
make parity             # parity-reset lalu compare lama :3291 lawan baru :3292, dengan flag --old-db/--new-db dan --old-redis/--new-redis, jadi tabel, evt:ops, pub/sub dan key ikut dibandingkan
make parity-down        # matikan api dan hapus kontainer parity (database tetap)
```

`PARITY_NOW` (default `2026-12-03T02:00:00Z`, shift siang fixture bka) dan `OLD_REPO` (default `../perspective-fms`) hanya ada di Makefile.

Cek case tanpa stack dan tanpa jaringan: `go run ./cmd/parity check` (memuat case, role, handler, tabel dan file di `parity/cases/data/`, lalu mencetak status yang tercakup per handler; lihat `parity/README.md`, bagian harness v3). Stack ini hanya perlu untuk `make parity`.

Cek alat sendiri tanpa efek samping: lama lawan dirinya sendiri harus 0 beda.

```bash
go run ./cmd/parity compare --old http://127.0.0.1:3291 --new http://127.0.0.1:3291
```

Jangan pakai cara ini untuk case yang menulis (flag `--old-db`/`--new-db`, `--old-redis`/`--new-redis`): dua sisi memakai satu database dan satu Redis, jadi tiap case terhitung dua kali dan muncul beda palsu (di Task 13a: 160 dari 217 case). Untuk memvalidasi case baru (0 beda) pakai web lama kedua dengan database dan Redis sendiri:

1. `make parity-reset`, lalu matikan api Go yang dinyalakannya (`kill` pid di `tmp/parity/api.pid`), karena port 3292 dipakai kontainer kedua.
2. Nyalakan web lama kedua dari image yang sama, ke database baru, Redis baru dan folder peta baru (ganti `<rahasia sesi>` dengan isi `PARITY_SESSION_SECRET` di `tmp/parity/.env`, `<jaringan compose>` dengan jaringan compose repo ini, di repo utama `fms-be_default`, dan `<folder peta>` dengan path absolut `tmp/parity/site-maps` repo ini):

```bash
docker run -d --name fms-parity-old2 --network <jaringan compose> -p 127.0.0.1:3292:3200 -e DATABASE_URL="postgres://fms:fms_dev_pw@db:5432/fms_parity_new?sslmode=disable" -e REDIS_URL=redis://redis-parity-new:6379 -e SESSION_SECRET=<rahasia sesi> -e COOKIE_SECURE=false -e TRUST_PROXY=false -e DEMO_PANEL_ENABLED=true -e TZ=UTC -e SITE_MAPS_DIR=<folder peta> -v <folder peta>:<folder peta> --pull never fms-parity-old-web:current
```

3. Bandingkan lama `:3291` (database lama, Redis 6393) lawan kontainer kedua `:3292` (database baru, Redis 6394), memakai perintah di `parity/README.md` bagian "Menjalankan dengan efek samping" (empat flag db dan Redis plus `--gate`).
4. Selesai: `docker rm -f fms-parity-old2`. Jalankan `make parity-reset` lagi sebelum run berikutnya, karena case meninggalkan data.

Hasil Task 13a dengan cara ini: 226 case, 0 beda, gate lulus untuk 24 handler, dua kali jalan dari `parity-reset` yang segar.

Task 13b: lama `:3291` lawan Go `:3292`, 226 case, gate `Lulus` dua kali dari `parity-reset` yang segar; 8 case beda untuk handler yang belum diport (Go menjawab 404).

Task 14 (gerbang gelombang 2 Fase 5, 7 Des): lama lawan lama kedua dulu, 12 case salah dibetulkan di case-nya (tanpa entri allow), lalu 621 case 0 beda. Lama lawan Go: 621 case, gate `Lulus` untuk 86 handler dua kali dari reset segar; 5 beda sisa adalah case contoh handler yang waktu itu belum diport (sudah dihapus di gelombang 3).

Image lama harus dari commit yang sama dengan yang diport. `build-old.sh` memakai branch `dev` lokal repo lama, bukan `origin/dev`: jalankan `git -C ../perspective-fms pull` di branch `dev` dulu. Image `:current` yang dipakai sampai Task 14 ternyata dibangun dari `f185bc0` (2 Des), sedangkan kode gelombang 3 diport dari `09a6923` (7 Des). Sebelum gerbang Task 23: bangun ulang di `09a6923` (lihat `docs/QUESTIONS.md` D-P5-10). Case baru tetap divalidasi lama lawan lama kedua seperti di atas.

Task 23 (gerbang gelombang 3, 8 Des, image `09a6923`): 906 case, 13 beda milik catch-up C1/C2. Gerbang akhir T28/T29 (10 Des, sesudah merge C2): `make parity PARITY_GATE='* /api/*'` 1015 case, 0 beda, gate `Lulus` untuk 168 dari 168 handler. Catch-up ke lama `2258cc9e` (26 Des, image `2258cc9e`): 1025 case, 0 beda, cuma `POST /api/settings/site-profile: no 2xx case` (selalu 409).

`stack.sh` butuh `jq` (memuat `live-fixture.json` ke Redis). Pasang dulu (`brew install jq`) sebelum `make parity-up`.

## Skrip

| Skrip | Fungsi |
| --- | --- |
| `build-old.sh <repo lama> [ref=dev]` | `git archive <ref>` lalu `docker build`, tag `fms-parity-old-web:<sha>` dan `:current`. Menolak kalau bukan repo git. Tidak menulis apa pun di repo lama |
| `stack.sh up\|reset\|down` | semua langkah di atas. Menolak host selain laptop, port 5433, 6380, 3200, 6390, dan database selain `fms_parity_old` atau `fms_parity_new` |
| `live-fixture.sh [--check]` | membuat `parity/live-fixture.json` dari snapshot Redis golden replay (`testdata/replay/golden/bka-2026-11-05-DS`), tanggalnya digeser kelipatan hari ke shift yang memuat `PARITY_NOW`. Jangan diedit tangan. `--check` gagal kalau file tidak cocok dengan `PARITY_NOW` (dipakai `parity-reset`) |
| `handlers.sh <repo lama> [ref=dev]` | menulis ke stdout daftar handler repo lama (`METHOD /api/path/{param}` dengan tanda `session`, `body`, `query`); jalankan dengan `> parity/handlers.yaml`. Membaca `apps/web/src/app/api` lewat `git archive`, repo lama tidak diubah, butuh Node 24. `handlers.mjs` yang mem-parse; tanda `session` true kalau kode memanggil cek sesi atau kalau path di luar daftar publik `proxy.ts` lama (`PROXY_PUBLIC` di `handlers.mjs`). Isinya dipakai `cmd/parity` untuk syarat tiap request cocok satu handler dan untuk `--gate`; jangan diedit tangan |

Rahasia sesi web lama dibuat sekali ke `tmp/parity/.env` (git-ignored). Log api baru: `tmp/parity/api.log`, pid: `tmp/parity/api.pid`.

## Yang perlu diperhatikan

- `parity-reset` memakai `fmsctl seed`, yang hanya mengosongkan tabel milik fixture dan `telemetry`. `auth_session` tidak ada di fixture dan tidak ada di web lama, jadi `stack.sh reset` mengosongkannya sendiri di database baru (`TRUNCATE auth_session`). Tabel berikutnya yang hanya ada di fms-be harus ditambahkan ke langkah itu.
- Key `live:unit:*` diisi tanpa TTL (worker asli memberi `EX 300`), supaya tidak hilang karena tidak ada worker.
- Ganti `PARITY_NOW`: jalankan `PARITY_NOW=<ISO> tools/parity/live-fixture.sh` dan commit hasilnya.
- Image lama `09a6923` butuh dua migrasi lama `20261204000000_site_map_import.sql` dan `20261206000000_unit_assign.sql`; tanpa itu web lama menjawab 500 (`fa.dump_geofence_id`). Sejak catch-up C0 keduanya ada di `db/migrations`, jadi `migrate up` biasa cukup dan jalan pintas di `stack.sh` sudah dibuang. Database parity yang dibuat sebelum C0 (saat jalan pintas itu masih ada) harus di-drop dulu (`DROP DATABASE fms_parity_old WITH (FORCE)`, sama untuk `fms_parity_new`), karena `migrate up` gagal di kolom yang sudah ada.
- Kedua database parity memakai `plan_cache_mode = force_custom_plan` (diset `stack.sh`). Query lama tanpa `ORDER BY` (misal `statusSecondsByUnit`) mengembalikan baris seri dalam urutan rencana query; pgx pindah ke rencana generik sesudah 5 kali jalan, jadi urutan berubah di tengah run (Task 23, `reports-stats-mtd`). Keduanya juga memakai `max_parallel_workers_per_gather = 0` (diset `stack.sh`): rencana paralel mengubah urutan baris seri dan menjumlah angka desimal dalam urutan lain, jadi digit terakhir bisa beda (10 Des, `reports-overview-30d` dan `reports-stats-30d` waktu Postgres yang sama sibuk menjalankan `make check`). Sejak 25 Des juga `default_statistics_target = 10000` dan `ANALYZE` langsung sesudah seed: ANALYZE biasa mengambil sampel acak, jadi perkiraan jumlah baris beda di dua database, ukuran hash aggregate ikut beda, dan urutan baris seri juga (`reports-stats-mtd`, `reports-overview-mtd`). Sampel yang lebih besar dari tabel membaca semua baris, jadi statistiknya sama. Urutan fisik tabel (baris dibaca tanpa `ORDER BY`) bisa juga beda karena UPDATE HOT tergantung pruning halaman; case yang membacanya merapikan tabel dulu (`CLUSTER breakdown` di `demo-z-reset`).
- `start_api` menolak jalan kalau port api sudah menjawab: di Task 23 api lama dari worktree lain masih memegang 3292 dan semua case dibandingkan dengan binary yang salah.
- Postgres compose dipakai bersama slot tes agen lain. Di Task 23 Postgres crash dan recovery di tengah run (proses latar belakang keluar dengan kode 2, `docker logs fms-be-db-1`): case jadi `conn closed` dan beda berantai. Run seperti itu tidak sah, ulangi dari reset.
- `parity-up` membangun api ke `tmp/parity/api` lalu menjalankannya (bukan `go run`, supaya `kill` mengenai proses api sendiri, bukan hanya `go run`).
