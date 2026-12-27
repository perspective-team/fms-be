# Konfigurasi `.env`

Kembali ke [README](../README.md). Path di dokumen ini dihitung dari root repo.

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
