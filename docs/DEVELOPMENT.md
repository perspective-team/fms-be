# Pengembangan sehari-hari

Kembali ke [README](../README.md). Path di dokumen ini dihitung dari root repo. Semua perintah dijalankan di laptop, di folder repo ini. Daftar lengkap target `make` ada di [COMMANDS.md](COMMANDS.md).

## Setup pertama

```bash
make setup
```

Cukup sekali setelah clone. Langkahnya: cek Go dan Docker, buat `.env` dari `.env.example` (kalau sudah ada tidak ditimpa), unduh library, siapkan alat bantu, pasang git hook, nyalakan Postgres dan Redis, lalu `make site-add SITE=bka` (buat, migrasi, daftarkan, isi data kalau kosong). Aman diulang: site yang sudah berisi tidak disentuh.

Tambah site lain: `make site-add SITE=wbn`, lihat daftarnya dengan `make site-list`. Pengisian data site baru juga mengosongkan key live di nomor Redis site itu.

`.env` dari sebelum multi-site tidak bisa dipakai apa adanya (pesannya `DATABASE_URL menunjuk ke database lama` atau `FMS_DB_PASSWORD_CORE belum diisi`), dan `make setup` tidak menimpanya. Arahkan `DATABASE_URL` ke database `fms_app` dan salin baris `FMS_DB_PASSWORD_*` dari `.env.example`.

 Kalau Docker belum jalan, setup berhenti dengan pesan `Docker belum jalan`: buka Docker Desktop, tunggu sampai siap, ulangi.

## Menjalankan

```bash
make dev
```

Nyalakan Postgres dan Redis, migrasi, jalankan satu worker per site aktif, lalu API (satu proses untuk semua site, alamat `/<site>/api/...`) dengan hot reload (otomatis build ulang kalau kode atau SQL berubah). Worker tidak ikut hot reload: kalau kode worker berubah, hentikan `make dev` dan jalankan lagi. Cek: `curl localhost:4000/api/health`. Berhenti dengan Ctrl-C (worker ikut berhenti); container tetap hidup, matikan dengan `make down`. Mau worker saja: `make worker [SITE=<id>]`. Worker membaca data dari simulator lewat Redis; satu worker aktif per site, worker kedua di site yang sama menunggu sebagai cadangan.

```bash
make infra
```

Nyalakan Postgres (127.0.0.1:5442) dan Redis (127.0.0.1:6390) di Docker saja. Port ini sengaja beda dari demo lama (5433 dan 6380); ubah lewat `DB_PORT` dan `REDIS_PORT` di `.env`. `make down` mematikannya, data tetap aman.

## Peta dasar upload (mapconv)

```bash
make mapconv-build
make mapconv SITE=bka
```

Peta dasar upload (GeoPDF/GeoTIFF) diubah jadi tile oleh service `mapconv`. Service ini tidak diport ke Go: yang jalan adalah image worker repo lama dengan perintah `dist/mapconv.js` (keputusan D-P5-10 di `docs/QUESTIONS.md`). `make mapconv-build` membangun image `fms-mapconv:current` dari `git archive dev` repo lama (`OLD_REPO`, bawaan `../perspective-fms`; beberapa menit, dilewati kalau commit itu sudah pernah dibangun, repo lama tidak disentuh). `make mapconv SITE=<id>` menyalakan satu container per site di samping Postgres dan Redis (jalankan `make infra` dulu; `make mapconv` tidak menyentuh container db/redis). Container ini cuma ada di network `internal` tanpa internet (file upload yang jahat tidak bisa menghubungi luar) dan tidak membaca `.env` (secret tidak masuk). Folder petanya `data/local/site-maps/<site>`, di dalam `SITE_MAPS_DIR` bawaan api. Status upload berubah `queued`, `processing`, lalu `ready` atau `failed`. Matikan dengan `docker rm -f fms-be-mapconv-<site>`. Pertama kali setelah perubahan ini, `make infra` membuat ulang container Postgres dan Redis sekali, jadi koneksi `make dev`, tes, dan stack parity yang sedang jalan putus (masuk network `internal`); datanya tetap di volume.

## Migrasi database

```bash
make migrate
```

Jalankan migrasi schema `core` dan semua site terdaftar (`DATABASE_URL` dari `.env`). Aman diulang, yang sudah jalan dilewati. Cek status: `go run ./cmd/fmsctl migrate status`.

```bash
make migrate-new name=tambah_sesuatu
```

Bikin file migrasi baru di `db/migrations/` (jalan sekali per schema site). Tabel akun, role dan site ada di `db/core/`, filenya dibuat tangan. Jangan edit migrasi yang sudah ada.

## Isi ulang database (seed)

```bash
make seed SITE=wbn
```

Isi ulang satu site yang sudah terdaftar dari fixture (`db/fixtures/bka.sql.gz`, `wbn.sql.gz` atau `mbma.sql.gz`, data site tambang dan histori 30 hari). **Data lama site itu hilang** (termasuk `telemetry`) dan sesi tabletnya dihapus, jadi tablet harus login lagi. Site lain, akun, dan sesi control room (schema `core`) tidak disentuh. `SITE` wajib diisi. Kalau `FMS_SITE` diisi, site lain ditolak. Semua tanggal digeser kelipatan hari penuh supaya data terbaru jatuh di hari ini. Isi `DEVELOPER_PASSWORD` di `.env` (minimal 12 karakter) kalau mau akun `developer` ikut dibuat; kalau kosong dilewati dengan pesan. Yang tidak boleh: `make seed` ke site yang sedang dipakai, karena `TRUNCATE` menahan semua query sampai selesai. Hanya mengisi kalau kosong: `make site-add SITE=<id>`. Seed menolak database di komputer lain (host selain `127.0.0.1`, `localhost`, `::1`, `db`) kecuali ditambah `--yes`, dan menolak fixture yang profil di headernya beda dengan yang diminta.

```bash
make reset
```

Buang dan buat ulang database di `DATABASE_URL`, lalu `make site-add` untuk `SITE` (bawaan bka). Data **semua site** di database itu hilang. Hanya mau jalan untuk host `127.0.0.1` atau `localhost`.

## Kode yang di-generate

```bash
make gen
make gen-check
```

`make gen` membuat ulang kode Go dari query SQL di `db/queries` (sqlc, hasilnya di `internal/dbgen`, jangan diedit tangan). `make gen-check` gagal kalau kode itu belum di-generate; sudah ikut `make check` dan CI. `make fma-check` membangun kode untuk arm64 dan gagal kalau ada instruksi gabungan kali-tambah (hasil hitungan bisa beda bit dengan JS); juga ikut `make check` dan CI.

```bash
make openapi
make openapi-check
```

`make openapi` menulis ulang `docs/api/openapi.json` dari route yang terdaftar (tanpa database dan Redis). Jalankan setiap kali route, isi body, atau kode error berubah, lalu commit hasilnya. `make openapi-check` gagal kalau berkas itu sudah usang; sudah ikut `make check` dan CI.

## Cek sebelum commit

```bash
make check
```

Cek kode yang di-generate (`gen-check`), `openapi.json` (`openapi-check`), format, lint, instruksi FMA (`fma-check`), tes, dan celah keamanan. Harus hijau sebelum commit. `make test` menjalankan paket satu per satu (`-p 1`) karena semua paket memakai Redis tes yang sama. Git hook yang dipasang `make setup` menjalankan cek format dan lint otomatis sebelum commit, dan menolak pesan commit yang bukan bentuk `tipe(scope): pesan` (pesan `Merge ...`, `Revert "...`, `fixup!` dan `squash!` tetap boleh) atau yang memuat atribusi Claude.

## Cek clone baru (`setup-check.sh`)

Setelah `make infra` jalan dan perubahan sudah di-commit:

```bash
scripts/setup-check.sh
```

Script meng-clone commit terakhir ke folder sementara, lalu memastikan `make setup` berhenti dengan pesan jelas saat Docker mati (disimulasikan, Docker tidak dimatikan), lulus saat Docker nyala, dan tidak menimpa `.env` yang sudah ada. Postgres dan Redis yang sedang jalan dipakai ulang, tidak membuat stack kedua.

## Kerja tim dengan Claude Code

Setting tim ada di repo (`.claude/settings.json`, `.claude/rules/`, `.claude/skills/`), jadi semua orang dapat aturan yang sama. Setting pribadi taruh di `.claude/settings.local.json` atau `CLAUDE.local.md` (tidak ikut di-commit).

- Mulai kerja: minta Claude "mulai issue #12" (skill `mulai-task`). Branch dibuat dari `origin/main`.
- Ketemu kerjaan lain, pertanyaan, atau bug: skill `catat` bikin GitHub issue. Daftar kerjaan tidak ditulis di `docs/` lagi.
- Selesai: ketik `/selesai-task`. Claude menjalankan tes paket yang berubah, cek docs, review untuk PR besar, lalu buka PR dengan `Closes #n`.
- Pengaman (hook, kodenya di `cmd/claudehook`): gofmt otomatis; push ke `main`, `--force`, `--no-verify`, edit migration lama dan edit `internal/dbgen` ditolak; `gh pr merge` cuma bisa kalau semua cek PR hijau, dan tetap minta persetujuan.
- Hook butuh Go (sudah wajib untuk repo ini). Kalau Go tidak ada atau build hook gagal, perintah shell dan edit file diblokir sampai Go beres, jadi pastikan `make doctor` lulus.
- Cuma clone Abel yang boleh push langsung ke `main`: `git config fms.allowMainPush true` (setting lokal, tidak ikut di-commit).
