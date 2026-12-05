# Parity stack

Tumpukan terpisah untuk membandingkan backend lama (Next.js) dan backend baru (Go) lewat `cmd/parity`. Tidak menyentuh demo lama (Postgres 5433, Redis 6380, web 3200) maupun Redis dev fms-be (6390).

| Bagian | Alamat |
| --- | --- |
| web lama (image dari `git archive dev` repo lama) | `127.0.0.1:3291` |
| api baru (`cmd/api`, jalan di laptop) | `127.0.0.1:3292` |
| Redis lama / baru | `127.0.0.1:6393` / `127.0.0.1:6394` |
| database lama / baru | `fms_parity_old` / `fms_parity_new` di Postgres compose (5442) |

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

Cek alat sendiri: lama lawan dirinya sendiri harus 0 beda.

```bash
go run ./cmd/parity compare --old http://127.0.0.1:3291 --new http://127.0.0.1:3291
```

## Skrip

| Skrip | Fungsi |
| --- | --- |
| `build-old.sh <repo lama> [ref=dev]` | `git archive <ref>` lalu `docker build`, tag `fms-parity-old-web:<sha>` dan `:current`. Menolak kalau bukan repo git. Tidak menulis apa pun di repo lama |
| `stack.sh up\|reset\|down` | semua langkah di atas. Menolak host selain laptop, port 5433, 6380, 3200, 6390, dan database selain `fms_parity_old` atau `fms_parity_new` |
| `live-fixture.sh [--check]` | membuat `parity/live-fixture.json` dari snapshot Redis golden replay (`testdata/replay/golden/bka-2026-11-05-DS`), tanggalnya digeser kelipatan hari ke shift yang memuat `PARITY_NOW`. Jangan diedit tangan. `--check` gagal kalau file tidak cocok dengan `PARITY_NOW` (dipakai `parity-reset`) |
| `handlers.sh <repo lama> [ref=dev]` | menulis ke stdout daftar handler repo lama (`METHOD /api/path/{param}` dengan tanda `session`, `body`, `query`); jalankan dengan `> parity/handlers.yaml`. Membaca `apps/web/src/app/api` lewat `git archive`, repo lama tidak diubah, butuh Node 24. `handlers.mjs` yang mem-parse. Isinya dipakai `cmd/parity` untuk syarat tiap request cocok satu handler dan untuk `--gate`; jangan diedit tangan |

Rahasia sesi web lama dibuat sekali ke `tmp/parity/.env` (git-ignored). Log api baru: `tmp/parity/api.log`, pid: `tmp/parity/api.pid`.

## Yang perlu diperhatikan

- `parity-reset` memakai `fmsctl seed`, yang hanya mengosongkan tabel milik fixture dan `telemetry`. `auth_session` tidak ada di fixture dan tidak ada di web lama, jadi `stack.sh reset` mengosongkannya sendiri di database baru (`TRUNCATE auth_session`). Tabel berikutnya yang hanya ada di fms-be harus ditambahkan ke langkah itu.
- Key `live:unit:*` diisi tanpa TTL (worker asli memberi `EX 300`), supaya tidak hilang karena tidak ada worker.
- Ganti `PARITY_NOW`: jalankan `PARITY_NOW=<ISO> tools/parity/live-fixture.sh` dan commit hasilnya.
- `parity-up` membangun api ke `tmp/parity/api` lalu menjalankannya (bukan `go run`, supaya `kill` mengenai proses api sendiri, bukan hanya `go run`).
