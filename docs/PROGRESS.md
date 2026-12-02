# Progress fms-be

Catat di sini apa yang selesai, bukti (output perintah), pustaka yang ditambah beserta alasannya (aturan 9), dan catatan sesi. Yang terbaru di atas.

## Format laporan tiap task

```markdown
## <Nama task>: selesai | sebagian | gagal

**1. Hasil**
- <apa yang jadi atau berubah, 1 baris per poin>
- Docs: <docs yang diubah, atau 1 kalimat kenapa tidak perlu>

**2. Tes**
| Cek | Hasil |
| --- | --- |
| `<perintah persis>` | lulus: <angka, misal 42 test> |
| `<perintah persis>` | gagal: <inti error> |
| <yang belum dites> | belum dites: <alasan> |

**3. Butuh dari lu**
- [ ] <aksi konkret: tes manual X, setup akun Y, isi secret Z, approve PR #n>
- Kalau tidak ada: tulis "Tidak ada."

**4. Next**
- <maks 3 langkah berikutnya, yang paling penting duluan>
```

Aturan: hasil tes hanya dari perintah yang benar-benar dijalankan. Tidak dijalankan berarti "belum dites" plus alasannya. Pertanyaan yang menunggu Abel masuk ke bagian 3.

## Pustaka tambahan (aturan 9)

- `github.com/caarlos0/env/v11` (v11.4.2, MIT): baca env ke struct, termasuk wajib, default, dan durasi. Dipilih supaya tidak menulis parser env sendiri (Task 3).
- `github.com/danielgtaylor/huma/v2` (v2.41.0, MIT) dengan adapter `humago` di `http.ServeMux`: routing, validasi input, dan `openapi.json` untuk kontrak Android. Sesuai DESIGN bagian 8 (Task 4).

- `github.com/jackc/pgx/v5` (v5.13.0, MIT) dan `github.com/redis/go-redis/v9` (v9.24.1, BSD-2): driver Postgres dan Redis, sesuai DESIGN bagian 8 (Task 5).

- `go.yaml.in/yaml/v3` (v3.0.6, Apache-2.0 dan MIT): baca file case dan `allow.yaml` di harness parity. Pengganti `gopkg.in/yaml.v3` yang sudah tidak dirawat; menulis parser YAML sendiri tidak masuk akal (Task 9).

## Catatan sesi

- 3 Des 2026: Task 9 diperbaiki setelah review. `ignore-value` sekarang mewajibkan jenis JSON yang sama dan ditolak untuk object atau array; `iso-time` dan `uuid` mewajibkan bentuk yang sama (angka dan hex boleh beda, `.683Z` lawan `Z` dan huruf besar lawan kecil gagal); file case, `roles.yaml` dan `allow.yaml` dibaca ketat (key salah ketik gagal, `.yml` ditolak, nol case error); `repeat` menyimpan dan membandingkan semua jawaban, case rate limit memakai username acak baru tiap run (`{{rand}}`) dan mewajibkan 8 kali 401 lalu 429; cookie yang di-set dibandingkan (nama dan atribut); body lebih dari 32 MB gagal; peringatan untuk entri allow yang tidak cocok dengan case mana pun; prefix path di `--base` dipertahankan. Rekam dan bandingkan lama dengan dirinya sendiri lagi: `11 recorded in parity/out/old`, lalu `11 case(s), 0 with diffs`.

- 3 Des 2026: Task 9 selesai (harness parity). `go run ./cmd/parity record --base <URL lama>` merekam jawaban tiap case ke `parity/out/old`; `go run ./cmd/parity compare --old <URL> --new <URL>` membandingkan dan menulis `parity/out/report.md`. Ada 11 case (`parity/cases/health.yaml` dan `parity/cases/sample/*.yaml`): health, login (ok, password salah, rate limited), me tanpa session, daftar unit, detail unit (ada, tidak ada), daftar delay code, daftar alert, dan satu case 403. Rekam ke demo lama (container `perspective-fms-web-1`, `http://localhost:3200`, bukan port 3000 seperti di rencana): `11 recorded in parity/out/old`, semua status sesuai `expect_status`. Bandingkan lama dengan dirinya sendiri: `11 case(s), 0 with diffs`. Allow yang dibutuhkan cuma satu: `health` `$.data.ts` (`iso-time`); tanpa allow itu `health` beda 1 dan sisanya sama. Dua penyimpangan dari rencana: (1) tidak ada role seed yang kena 403 di `/api/alerts` (semua role punya kunci `live`), jadi 403 dites di `/api/access` dengan role `safety`, dan `alerts-list` memakai filter alert yang sudah selesai (`status=resolved,dismissed&hours=744`) karena daftar alert terbuka berubah selama simulator jalan; (2) `tables` (cek isi tabel sesudah panggilan) belum didukung dan case yang mengisinya ditolak.

- 3 Des 2026: Task 5 selesai. `compose.yml` (project `fms-be`) menjalankan Postgres dan Redis; `make infra` dan `make down` sudah ada. Image dikunci: `timescale/timescaledb-ha:pg18.7-ts2.32.2` (PostgreSQL 18.7, TimescaleDB 2.32.2, PostGIS 3.7.0 tersedia) dan `redis:8.4-alpine` (Redis 8.4.8). Ekstensi `postgis` dan `timescaledb` tersedia tapi belum dipasang di database; migrasi nanti yang `CREATE EXTENSION`. Dites di database sementara: `postgis_full_version()` dan `extversion` 2.32.2 keluar. Port di laptop: Postgres 127.0.0.1:5442, Redis 127.0.0.1:6390 (demo lama 5433 dan 6380 tidak disentuh). Database `fms_test` dibuat otomatis oleh `infra/db/init/01-test-db.sql`; tes pakai Redis DB 15. `GET /api/health` mengembalikan `{"data":{"status","db","redis","ts"}}` seperti backend lama (probe paralel, batas 1,5 detik, 503 kalau ada yang mati, `Cache-Control: no-store`). Perubahan di `httpx`: properti `$schema` dan header `Link` bawaan Huma dimatikan supaya body sama persis dengan backend lama. Body dari Huma berakhir dengan newline, tidak berpengaruh ke klien JSON. `make test` biasa melewati tes yang butuh infra kalau `TEST_*` tidak diisi.

- 3 Des 2026: Task 4 selesai. Paket `internal/apperr` (7 kode error, pesan sama dengan backend lama), `internal/i18n` (`Tr` dengan `{0}`, kamus Inggris diisi seperlunya) dan `internal/platform/httpx` (Huma, request id, bahasa, tangkap panic). Bahasa: cookie `fms_lang` menentukan; `Accept-Language` hanya dipakai kalau cookie tidak ada (Android). Validasi Huma (422) jadi `VALIDATION` 400 dengan teks `Data yang dikirim tidak valid (field): alasan.`; teks alasannya diterjemahkan ke Indonesia dan Inggris dengan kata-kata yang sama seperti Zod lama (wajib diisi, terlalu kecil/besar, pilihan, pola, format). Yang beda: field wajib yang hilang tertulis "diharapkan nilai, diterima undefined" karena Huma tidak menyebut tipenya. Field berlebih di body diabaikan seperti Zod lama (`AllowAdditionalPropertiesByDefault`). Error 5xx dicatat di log sekali dengan request id; `huma.Error4xx` dilarang di luar `httpx` (lint `forbidigo`). Tes: `make check` hijau. `internal/apperr` dan `internal/i18n` ditambah ke daftar boleh-impor di aturan depguard `internal/platform`.

- 3 Des 2026: Task 3 selesai. `internal/platform/config` membaca 6 setelan dari env: `DATABASE_URL` dan `REDIS_URL` wajib, sisanya punya default (`HTTP_ADDR=:4000`, `SITE_TZ=Asia/Makassar`, `LOG_LEVEL=info`, `SHUTDOWN_TIMEOUT=15s`). Nilai salah ditolak saat start. `SESSION_SECRET` sengaja tidak ada: session nanti pakai token acak di database. Tes: `go test -race ./internal/platform/config/` lulus 9 tes, `make check` hijau.
- 3 Des 2026: Task 2 selesai. `make check` menjalankan cek format, golangci-lint (0 issue), tes dengan `-race`, dan govulncheck. Alat bantu (sqlc v1.31.1, air v1.67.4, dbmate v2.38.2, govulncheck) dikunci di `tools/go.mod`, golangci-lint v2.15.0 di `bin/`. Linter menjaga folder `internal/platform` supaya tidak mengimpor folder fitur.
- 3 Des 2026: toolchain Go dinaikkan ke go1.27.4 (go.mod dan tools/go.mod). Alasannya govulncheck menemukan 15 celah di stdlib go1.27.1; dengan go1.27.4 hasilnya `No vulnerabilities found.` Cek patch Go terbaru tiap kali `make vuln` merah.
- 2 Des 2026: repo dibuat. Kerangka, aturan, dan file tracking ditulis (Task 1 fase 0).
