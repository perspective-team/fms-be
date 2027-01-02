# fms-be

Backend Perspective FMS (sistem manajemen armada tambang) dalam Go: API, event live, dan worker telemetri untuk web [`fms-fe`](https://github.com/perspective-team/fms-fe) dan aplikasi tablet Android.

[Status](#status) | [Arsitektur](#arsitektur) | [Kebutuhan](#kebutuhan) | [Mulai cepat](#mulai-cepat) | [Konfigurasi](#konfigurasi) | [Perintah](#perintah) | [Struktur folder](#struktur-folder) | [Tes](#tes) | [Build dan deploy](#build-dan-deploy) | [Troubleshooting](#troubleshooting) | [Dokumentasi](#dokumentasi) | [Kontribusi](#kontribusi)

## Status

Backend ini penulisan ulang dari backend `perspective-fms` (Next.js), dan harus berperilaku persis sama.

| Fase | Isi | Status |
| --- | --- | --- |
| 0 sampai 5 | fondasi, data, worker, login, event live, tablet, control room | selesai |
| 6 | web `fms-fe` memakai backend ini | sedang jalan |
| 7 | load test, backup, runbook, deploy | belum mulai |

Bukti tes dan catatan per fase: [docs/PROGRESS.md](docs/PROGRESS.md). Pekerjaan terbuka: [GitHub issues](https://github.com/perspective-team/fms-be/issues).

## Arsitektur

```mermaid
flowchart LR
  fe["fms-fe (web)"] -->|"REST + SSE"| api["cmd/api"]
  tab["Tablet Android"] -->|"REST + SSE"| api
  sim["Simulator (nanti alat asli)"] -->|"telemetri mentah"| redis[("Redis")]
  gps["GPS McEasy"] -->|"webhook lokasi"| ingest["cmd/ingest"] --> redis
  redis --> worker["cmd/worker"]
  worker -->|"ritase, alert, BBM, status"| db[("Postgres + TimescaleDB")]
  worker -->|"event live"| redis
  api <--> db
  api <--> redis
  api -->|"antrean upload peta"| redis
  redis --> mapconv["mapconv"]
```

- `cmd/api`: REST dan SSE (aliran event live). Tidak menyimpan state di memori, jadi bisa dijalankan lebih dari satu.
- `cmd/worker`: mengolah telemetri jadi data turunan. Satu proses per site; di satu site hanya satu yang aktif, yang kedua menunggu sebagai cadangan.
- `cmd/ingest`: menerima webhook GPS dari McEasy untuk semua site dan meneruskannya ke worker lewat Redis ([docs/DEPLOY.md](docs/DEPLOY.md#gps-mceasy)).
- `cmd/fmsctl`: tambah site, migrasi database dan isi data awal.
- `mapconv`: mengubah peta dasar yang di-upload jadi tile. Memakai image worker `perspective-fms`, tidak ditulis ulang di Go.

Alur kode di API: route, handler, service, repository; satu paket per domain. Alasan desain: [docs/DESIGN.md](docs/DESIGN.md).

## Kebutuhan

- Docker Desktop (Postgres dan Redis jalan di sini)
- Go 1.21 atau lebih baru. Proyek ini memakai Go 1.27, versi yang pas diunduh otomatis.

Node 24, `gh`, `jq`, dan repo `perspective-fms` di `../perspective-fms` hanya dibutuhkan untuk membandingkan dengan backend lama ([docs/TESTING.md](docs/TESTING.md)).

## Mulai cepat

```bash
git clone git@github.com:perspective-team/fms-be.git
cd fms-be
make setup
make dev
```

`make setup` cukup sekali: membuat `.env`, menyalakan Postgres dan Redis, lalu membuat site bka dan mengisi data contoh kalau masih kosong. `make dev` menjalankan API (semua site, alamat `/<site>/api/...`) dan satu worker per site. Keduanya bisa makan beberapa menit di kali pertama, karena mengunduh dan membangun semuanya dari nol. Cek di terminal lain:

```bash
curl localhost:4000/api/health
```

Berhenti dengan Ctrl-C. Postgres dan Redis tetap hidup, matikan dengan `make down` (data tetap aman). Untuk tampilan webnya, jalankan [`fms-fe`](https://github.com/perspective-team/fms-fe). Data bergerak hanya kalau ada simulator yang mengirim telemetri; caranya ada di README `fms-fe`.

| Service | Alamat di laptop |
| --- | --- |
| API | `localhost:4000` |
| Postgres | `127.0.0.1:5442` |
| Redis | `127.0.0.1:6390` |

## Konfigurasi

Semua setelan ada di `.env` (salinan [.env.example](.env.example), tidak ikut di-commit). Kolom "Bawaan" berlaku kalau variabelnya kosong atau tidak ada.

| Variabel | Bawaan | Fungsi |
| --- | --- | --- |
| `DATABASE_URL` | wajib diisi | Postgres, akun superuser; satu database (`fms_app`) untuk semua site |
| `FMS_DB_PASSWORD_CORE`, `FMS_DB_PASSWORD_<ID>` | wajib diisi | Password akun `fms_core` dan `fms_site_<id>` |
| `REDIS_URL` | wajib diisi | Redis 7.0 ke atas; nomor 0 untuk login, tiap site punya nomor sendiri |
| `HTTP_ADDR` | `:4000` | Alamat dan port API |
| `DB_PORT`, `REDIS_PORT` | `5442`, `6390` | Port Postgres dan Redis dari Docker di laptop |
| `COOKIE_SECURE` | `false` | `true` di server ber-HTTPS |
| `TRUST_PROXY` | `false` | `true` hanya kalau API ada di belakang proxy kita sendiri |
| `DEMO_PANEL_ENABLED` | `true` | `false` di server klien: semua route `/api/demo` menjawab 404 |
| `FMS_SITE`, `FMS_REDIS_DB` | kosong | Hanya untuk worker yang dijalankan dengan tangan |
| `LEGACY_TABLET_SITE` | kosong | Site untuk alamat tablet dan peta tanpa awalan site |
| `FMS_BRAND` | `btp` | Nama produk dan logo: `btp` atau `enigma` |
| `SITE_MAPS_DIR` | `data/local/site-maps` | Folder peta dasar yang di-upload |
| `SITE_TZ` | `Asia/Makassar` | Hanya dicek valid saat start; zona yang tampil ikut profil site |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `SHUTDOWN_TIMEOUT` | `15s` | Batas waktu mematikan server pelan-pelan |
| `TELEMETRY_RETENTION_DAYS` | `3` | Telemetri disimpan berapa hari (1 sampai 90) |
| `TELEMETRY_SAVE_INTERVAL_S` | `5` | Satu titik jejak per unit tiap berapa detik (1 sampai 60) |
| `WORKER_CONSUMER` | `worker-1` | Nama consumer Redis; worker cadangan pakai nama yang sama |
| `WORKER_LOCK_RETRY` | `5s` | Jeda worker cadangan mencoba ambil alih |
| `DEVELOPER_PASSWORD` | kosong | Diisi (minimal 12 karakter) supaya seed membuat akun `developer` |
| `TEST_DATABASE_URL`, `TEST_REDIS_URL` | wajib untuk tes | Database dan Redis khusus tes |
| `MAPCONV_*` | bawaan laptop | Container `mapconv`, lihat [docs/DEPLOY.md](docs/DEPLOY.md#mapconv-tanpa-compose-server) |

Tulis `KEY=VALUE` tanpa tanda kutip, tanpa `$` atau `#` di nilainya. Penjelasan dan jebakan tiap variabel: [docs/CONFIGURATION.md](docs/CONFIGURATION.md).

## Perintah

| Perintah | Fungsi |
| --- | --- |
| `make setup` | Setup pertama sesudah clone, aman diulang |
| `make dev` | API dan satu worker per site (API hot reload; worker tidak) |
| `make worker [SITE=<id>]` | Worker saja, satu per site |
| `make infra` / `make down` | Nyalakan / matikan Postgres dan Redis |
| `make migrate` | Jalankan migrasi database |
| `make migrate-new name=<nama>` | Buat file migrasi baru |
| `make site-add SITE=<bka, wbn, atau mbma>` | Tambah site dan isi datanya kalau kosong |
| `make site-list` | Daftar site dan nomor Redis-nya |
| `make seed SITE=<bka, wbn, atau mbma>` | Isi ulang satu site. **Data lama site itu hilang** |
| `make reset [SITE=<id>]` | Buang database lokal (semua site), buat lagi satu site (bawaan bka). **Data lama hilang** |
| `make gen` | Buat ulang kode dari query SQL |
| `make openapi` | Buat ulang `docs/api/openapi.json` |
| `make test` | Semua tes |
| `make check` | Semua cek sebelum commit (format, lint, tes, celah keamanan) |

`make help` menampilkan semua target. Rincian: [docs/COMMANDS.md](docs/COMMANDS.md).

## Struktur folder

```
cmd/             program: api, worker, fmsctl; alat: parity, replay, claudehook
internal/        kode aplikasi, satu paket per domain
  platform/      config, HTTP, database, log
  dbgen/         hasil sqlc, jangan diedit
db/              migrations/, queries/ (SQL), fixtures/ (data contoh)
deploy/          compose server dan contoh .env
docs/            dokumentasi, docs/api/openapi.json
parity/          case pembanding dengan backend lama
testdata/        vector dan rekaman untuk tes
tools/, scripts/ alat bantu dan script
```

## Tes

```bash
make test-env N=1
make check TEST_DATABASE_URL='postgres://fms:fms_dev_pw@127.0.0.1:5442/fms_test_s1?sslmode=disable' TEST_REDIS_URL='redis://127.0.0.1:6410/15'
```

Baris pertama menyiapkan database dan Redis tes sendiri (slot 1 sampai 9), baris kedua menjalankan semua cek di slot itu. Tanpa slot, `make check` dengan `.env` bawaan gagal di `internal/parity`, karena tes itu menolak Redis dev.

| Jenis | Yang dibandingkan | Perintah |
| --- | --- | --- |
| Unit dan integrasi | Kode Go dengan Postgres dan Redis asli | `make test` |
| Parity | Jawaban API lama dan baru | `make parity` |
| Replay | Hasil worker lama dan baru dari satu shift rekaman | `make replay` |

Cara lengkap, port, dan syaratnya: [docs/TESTING.md](docs/TESTING.md).

## Build dan deploy

```bash
docker build --build-arg COMMIT=$(git rev-parse --short HEAD) -t fms-be:dev .
```

Satu image berisi `/app/api` (bawaan), `/app/worker`, `/app/ingest`, dan `/app/fmsctl`. Setiap push ke `main` yang lulus CI menghasilkan `ghcr.io/perspective-team/fms-be:<sha commit>`.

Susunan server ada di `deploy/compose.yml`, cara pakainya di [docs/DEPLOY.md](docs/DEPLOY.md#jalan-di-server). Dites di laptop, belum pernah di server, dan belum ada deploy otomatis. Sebelum naik ke server: backup database, coba migrasinya di salinan data, dan naikkan bersama `fms-fe` kalau bentuk jawaban API berubah. Syarat worker, proxy, dan `mapconv`: [docs/DEPLOY.md](docs/DEPLOY.md).

## Troubleshooting

| Gejala | Penyebab dan solusi |
| --- | --- |
| `Docker belum jalan` | Buka Docker Desktop, tunggu siap, ulangi perintahnya |
| Port 5442 atau 6390 sudah dipakai | Ganti `DB_PORT` atau `REDIS_PORT` di `.env`, lalu samakan port di `DATABASE_URL`, `REDIS_URL`, dan dua variabel `TEST_*` |
| API tidak mau menyala, pesan `config: ...` | Nilai di `.env` salah. `COOKIE_SECURE`, `TRUST_PROXY`, `DEMO_PANEL_ENABLED` hanya menerima `true` atau `false` |
| Database `fms_test` tidak ada | Volume Docker lama. Buat manual: [docs/CONFIGURATION.md](docs/CONFIGURATION.md) |
| Perubahan kode worker tidak terasa | Worker tidak ikut hot reload, jalankan ulang `make dev` |
| Koneksi database putus sesudah `make infra` atau `make dev` di worktree lain | Compose membuat ulang container karena foldernya beda. Data aman, jalankan ulang perintah yang putus |
| Upload peta berhenti di `queued` | `mapconv` belum jalan: `make mapconv-build`, lalu `make mapconv SITE=<id>` |

## Dokumentasi

| Dokumen | Isi |
| --- | --- |
| [docs/DEVELOPMENT.md](docs/DEVELOPMENT.md) | Kerja sehari-hari: setup, seed, migrasi, `mapconv`, Claude Code |
| [docs/CONFIGURATION.md](docs/CONFIGURATION.md) | Penjelasan `.env` |
| [docs/COMMANDS.md](docs/COMMANDS.md) | Semua target `make` dan alat |
| [docs/TESTING.md](docs/TESTING.md) | Slot tes, replay, parity |
| [docs/FIXTURES.md](docs/FIXTURES.md) | Membuat ulang data contoh dan vector dari repo lama |
| [docs/DEPLOY.md](docs/DEPLOY.md) | Image, CI, catatan server |
| [docs/api/openapi.json](docs/api/openapi.json) | Kontrak API (buka di Swagger Editor atau impor ke Postman) |
| [docs/api/tablet-android.md](docs/api/tablet-android.md) | Panduan API untuk aplikasi Android |
| [docs/integrations/mceasy.md](docs/integrations/mceasy.md) | Rencana data unit asli lewat McEasy |
| [docs/DESIGN.md](docs/DESIGN.md), [docs/PLAN.md](docs/PLAN.md) | Keputusan desain dan rencana fase |
| [docs/PROGRESS.md](docs/PROGRESS.md), [docs/QUESTIONS.md](docs/QUESTIONS.md) | Catatan kerja, keputusan, beda yang disengaja |

## Kontribusi

1. Mulai dari GitHub issue. Branch dari `origin/main`, nama `feat/`, `fix/`, atau `chore/` plus nomor issue.
2. Aturan kode ada di [CLAUDE.md](CLAUDE.md) dan `.claude/rules/`. Docs diubah di PR yang sama dengan kode.
3. `make check` harus hijau. Pesan commit bahasa Inggris dengan bentuk `tipe(scope): pesan`.
4. Buka PR ke `main` dengan `Closes #<nomor>`, assignee `marcoabelz`. CI jalan sesudah PR tidak lagi draft.

Tidak boleh push langsung ke `main`, mengedit migrasi yang sudah ada, atau meng-commit `.env`.
