# fms-be

Backend Perspective FMS (sistem manajemen armada tambang), ditulis ulang dalam Go. Tujuannya satu: berperilaku persis sama dengan backend `perspective-fms` yang sekarang (Next.js), supaya web `fms-fe` dan aplikasi tablet Android bisa memakainya.

Keputusan desain ada di `docs/DESIGN.md`. Posisi kerja terakhir ada di `docs/PROGRESS.md`.

## Yang harus ada dulu

- Docker Desktop (untuk Postgres dan Redis)
- Go 1.21 atau lebih baru (proyek ini memakai Go 1.27; Go akan mengunduh versi yang pas sendiri)

## Cara pakai

Perintah di bawah dijalankan di MacBook, di folder repo ini. Daftar lengkap target `make` ada di `CLAUDE.md`.

```bash
make setup
```

Cukup sekali setelah clone. Langkahnya: cek Go dan Docker, buat `.env` dari `.env.example` (kalau sudah ada tidak ditimpa), unduh library, siapkan alat bantu, pasang git hook, nyalakan Postgres dan Redis, lalu migrasi database. Aman diulang. Kalau Docker belum jalan, setup berhenti dengan pesan `Docker belum jalan`: buka Docker Desktop, tunggu sampai siap, ulangi. Langkah isi data awal (seed) belum ada, menyusul di Tahap 2.

```bash
make dev
```

Nyalakan Postgres dan Redis, lalu jalankan API dengan hot reload (otomatis build ulang kalau kode atau SQL berubah). Cek: `curl localhost:4000/api/health`. Berhenti dengan Ctrl-C; container tetap hidup, matikan dengan `make down`. Worker menyusul di fase berikutnya.

```bash
make infra
```

Nyalakan Postgres (127.0.0.1:5442) dan Redis (127.0.0.1:6390) di Docker saja. Port ini sengaja beda dari demo lama (5433 dan 6380); ubah lewat `DB_PORT` dan `REDIS_PORT` di `.env`. `make down` mematikannya, data tetap aman.

```bash
make migrate
```

Jalankan migrasi database (`DATABASE_URL` dari `.env`). Aman diulang, yang sudah jalan dilewati. Cek status: `go run ./cmd/fmsctl migrate status`.

```bash
make migrate-new name=tambah_sesuatu
```

Bikin file migrasi baru di `db/migrations/`. Jangan edit migrasi yang sudah ada.

```bash
make reset
```

Kosongkan database di `DATABASE_URL`, lalu migrasi lagi. Data di database itu hilang. Hanya mau jalan untuk host `127.0.0.1` atau `localhost`.

```bash
make check
```

Cek format, lint, tes, dan celah keamanan. Harus hijau sebelum commit. Git hook yang dipasang `make setup` menjalankan cek format dan lint otomatis sebelum commit, dan menolak pesan commit yang bukan bentuk `tipe(scope): pesan` (pesan `Merge ...`, `Revert "...`, `fixup!` dan `squash!` tetap boleh) atau yang memuat atribusi Claude.

## Catatan `.env`

- Makefile membaca `.env` sebagai sintaks Make. Tulis `KEY=VALUE` saja: tanpa tanda kutip, tanpa `$` atau `#` di dalam nilai.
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

Image berisi dua program: `/app/api` (bawaan) dan `/app/fmsctl`. Tanpa shell, jalan sebagai user `nonroot`. Contoh migrasi dari image: `docker run --rm -e DATABASE_URL=... fms-be:dev /app/fmsctl migrate up`.

CI ada di `.github/workflows/ci.yml` (jalan di PR dan di push ke `main`): cek format dan lint, tes dengan `-race`, govulncheck, uji `make setup` di clone baru, tolak atribusi Claude di pesan commit, lalu build image. Image hanya di-push ke `ghcr.io/perspective-team/fms-be:<sha>` kalau push ke `main`.

## Aturan kerja

Semua aturan kode ada di `CLAUDE.md`. Rencana per fase ada di `docs/PLAN.md`.
