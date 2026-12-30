# Tes

Kembali ke [README](../README.md). Path di dokumen ini dihitung dari root repo.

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

## Parity ke backend lama

Di `feat/catchup-6c092b5` stack parity dan `make replay` belum disesuaikan ke multi-site (task 7), jadi keduanya belum bisa jalan.

Stack terpisah untuk membandingkan backend lama (Next.js) dan backend baru (Go) dalam kondisi data yang sama. Tidak ada worker dan simulator. Stack ini tidak pernah menyentuh demo lama (Postgres 5433, Redis 6380, web 3200) dan tidak menyentuh Redis dev fms-be (6390). Case yang menulis tidak boleh divalidasi dengan web lama lawan dirinya sendiri di database yang sama (terhitung dua kali); lihat `tools/parity/README.md`. Detail ada di situ juga.

| Bagian | Alamat |
| --- | --- |
| web lama | `127.0.0.1:3291` |
| api baru | `127.0.0.1:3292` |
| Redis lama dan baru | `127.0.0.1:6393` dan `127.0.0.1:6394` |
| database | `fms_parity_ms_old` dan `fms_parity_ms_new` di Postgres compose (5442) |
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
- Gerbang dipilih dengan `PARITY_GATE`, contoh Fase 4: `make parity PARITY_GATE='POST /api/auth/*,GET /api/auth/*,GET /api/stream,* /api/tablet/*'`. Semua handler: `make parity PARITY_GATE='* /api/*'`. Hasil terakhir (26 Des 2026, lama `2258cc9e`): 1025 case, 0 beda; gate gagal hanya di `POST /api/settings/site-profile`, yang memang selalu menjawab 409 sehingga tidak punya case 2xx. Angka ini tidak berlaku untuk `feat/catchup-6c092b5`: kontraknya sudah berubah, gerbang baru dijalankan di task 7 rencana itu. Riwayat hasil ada di `tools/parity/README.md`.
- `make parity-down`: matikan api dan hapus kontainer parity. Database tetap ada.
- Cek case tanpa stack: `go run ./cmd/parity check` memuat semua case, file data, roles, handlers dan allow list tanpa jaringan, lalu menulis jumlah case per handler. Hasil 26 Des (catch-up `2258cc9e`): `1025 case(s) ok, 172 of 172 handler(s) have a case`. Jalankan sebelum menyerahkan case baru.
