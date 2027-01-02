# Konfigurasi `.env`

Kembali ke [README](../README.md). Path di dokumen ini dihitung dari root repo.

- Makefile membaca `.env` sebagai sintaks Make. Tulis `KEY=VALUE` saja: tanpa tanda kutip, tanpa `$` atau `#` di dalam nilai.
- `COOKIE_SECURE`: isi `true` di server yang pakai HTTPS, supaya cookie login hanya dikirim lewat HTTPS. Di laptop biarkan `false` (kosong juga dianggap `false`). Hanya boleh `true` atau `false` persis. Nilai lain seperti `1`, `TRUE` atau `yes` membuat api tidak mau menyala dan menampilkan pesan config.
- `TRUST_PROXY`: isi `true` hanya kalau api ada di belakang proxy kita sendiri (nginx, Caddy, Traefik). Batas percobaan login lalu membaca IP klien dari entri paling kanan `X-Forwarded-For`. Kalau `false` (bawaan, kosong juga `false`), semua klien dihitung satu IP `direct`, jadi batas per IP berlaku untuk semua orang sekaligus. Jangan `true` kalau api bisa diakses langsung tanpa proxy: IP bisa dipalsukan lewat header. Hanya boleh `true` atau `false` persis; nilai lain membuat api tidak mau menyala.
- `DEMO_PANEL_ENABLED`: `true` (bawaan, kosong juga `true`) menyalakan Demo Panel. `false` membuat 5 route `/api/demo` menjawab 404, sebelum cek login. Hanya boleh `true` atau `false` persis.
- `SITE_MAPS_DIR`: folder peta dasar yang di-upload (`uploads/`, `tiles/`). Kosong berarti `data/local/site-maps` di folder kerja (tidak masuk git). Container mapconv memakai folder yang sama, jadi isi path yang sama di dua sisi.
- `FMS_SITE` dan `FMS_REDIS_DB`: hanya untuk worker yang dijalankan dengan tangan (`make dev`, `make worker` dan `make mapconv` mengisinya sendiri). Api melayani semua site aktif dan tidak membacanya. Biarkan kosong di `.env`: `make seed` menolak `SITE` yang beda dengan `FMS_SITE`. Peta upload selalu di `SITE_MAPS_DIR/<site>`.
- `FMS_DB_PASSWORD_CORE` dan `FMS_DB_PASSWORD_<ID SITE>`: password akun database `fms_core` dan `fms_site_<id>`, dibuat atau diganti oleh `fmsctl`. Nilai di `.env.example` hanya untuk laptop.
- `LEGACY_TABLET_SITE`: site yang dilayani alamat tablet dan peta tanpa awalan site (`/api/tablet/...`, `/api/map/...`) untuk aplikasi lama. Kosong berarti alamat itu menjawab 404.
- `FMS_BRAND`: nama produk dan logo, `btp` atau `enigma`. Kosong atau salah ketik berarti `btp`. Satu merek untuk semua site.
- `MCEASY_WEBHOOK_SECRET`, `MCEASY_SIGNATURE_MODE`, `MCEASY_WEBHOOK_TOKEN`, `INGEST_PORT`: penerima GPS McEasy (`cmd/ingest`), tidak dibaca api dan worker. Secret wajib, kecuali mode `log`; di mode `log` token yang wajib. Token minimal 32 karakter dari huruf, angka, `_` atau `-`. Port kosong berarti 3210. Cara pasang ada di [DEPLOY.md](DEPLOY.md#gps-mceasy).
- `SEED_GPS_UNITS`: unit ber-GPS asli yang dibuat `make seed` dan `make site-add`, format `<site>:<kode unit>:<imei 15 angka>[:<id model>]`, dipisah koma. Salah tulis membuat seed berhenti sebelum data lama dihapus. Site mbma dan wbn tidak punya model kendaraan ringan, jadi modelnya wajib disebut.
- `GPS_ONLY_SITES`: site yang isinya cuma unit `SEED_GPS_UNITS`, id dipisah koma. Seed tidak memuat unit demo, roster dan histori, fleet demo dimatikan, dan batas offline jadi 180 detik. Simulator ada di repo lama: isi nilai yang sama di `.env` repo lama supaya simulator site itu juga mati.
- `make test` dan `make check` berhenti dengan pesan kalau `TEST_DATABASE_URL` atau `TEST_REDIS_URL` kosong, supaya tes database tidak diam-diam dilewati. Nyalakan infra dulu dengan `make infra`.
- Database `fms_test` hanya dibuat otomatis pada volume Docker yang baru (pertama kali `make infra`). Kalau volume sudah ada dari sebelumnya dan tes bilang database `fms_test` tidak ada, buat sendiri:

```bash
docker compose exec -T db psql -U fms -d postgres -c "CREATE DATABASE fms_test OWNER fms"
```
