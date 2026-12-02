# fms-be

Backend Perspective FMS (sistem manajemen armada tambang), ditulis ulang dalam Go. Tujuannya satu: berperilaku persis sama dengan backend `perspective-fms` yang sekarang (Next.js), supaya web `fms-fe` dan aplikasi tablet Android bisa memakainya.

Keputusan desain ada di `docs/DESIGN.md`. Posisi kerja terakhir ada di `docs/PROGRESS.md`.

## Yang harus ada dulu

- Docker Desktop (untuk Postgres dan Redis)
- Go 1.21 atau lebih baru (proyek ini memakai Go 1.27; Go akan mengunduh versi yang pas sendiri)

## Cara pakai

Perintah di bawah dijalankan di MacBook, di folder repo ini. Target `make` dibuat bertahap oleh task berikutnya, jadi sebagian belum ada (lihat daftar di `CLAUDE.md`).

```bash
make setup
```

Pasang alat yang dibutuhkan, buat `.env`, nyalakan Postgres dan Redis, lalu migrasi database. Cukup sekali setelah clone.

```bash
make dev
```

Jalankan API dan worker di laptop.

```bash
make infra
```

Nyalakan Postgres (127.0.0.1:5442) dan Redis (127.0.0.1:6390) di Docker saja. Port ini sengaja beda dari demo lama (5433 dan 6380); ubah lewat `DB_PORT` dan `REDIS_PORT` di `.env`. `make down` mematikannya, data tetap aman.

```bash
make migrate
```

Jalankan migrasi database (`DATABASE_URL` dari `.env`). Aman diulang, yang sudah jalan dilewati. Cek status: `go run ./cmd/fmsctl migrate status`.

`make test` dan `make check` membaca `.env` (salin dari `.env.example`) dan berhenti dengan pesan kalau `TEST_DATABASE_URL` atau `TEST_REDIS_URL` kosong, supaya tes database tidak diam-diam dilewati. Nyalakan infra dulu dengan `make infra`.

```bash
make check
```

Cek format, lint, tes, dan celah keamanan. Harus hijau sebelum commit.

## Aturan kerja

Semua aturan kode ada di `CLAUDE.md`. Rencana per fase ada di `docs/PLAN.md`.
