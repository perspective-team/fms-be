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

- `github.com/amacneil/dbmate/v2` (v2.38.2, MIT) sebagai library: menjalankan migrasi yang di-embed, format file sama dengan backend lama (`-- migrate:up`). Dengan `pkg/driver/postgres` (lib/pq ikut masuk) (Task 6). Sudah ada di `tools/go.mod` sebagai alat bantu, sekarang juga di `go.mod`.
- `go.yaml.in/yaml/v3` (v3.0.6, Apache-2.0 dan MIT): baca file case dan `allow.yaml` di harness parity. Pengganti `gopkg.in/yaml.v3` yang sudah tidak dirawat (Task 9).

## Catatan sesi

- 3 Des 2026: review akhir Fase 0-1 selesai diperbaiki. Perubahan yang terlihat: bahasa hanya dari cookie `fms_lang` (sama dengan backend lama); pesan error URL database dan Redis tidak lagi membocorkan password; 4 header keamanan (`X-Content-Type-Options`, `Referrer-Policy`, `X-Frame-Options`, `Permissions-Policy`) dikirim di semua jawaban dan ikut dibandingkan harness; log akses satu baris per request (`request_id`, `method`, `path`, `status`, `duration`); probe health yang gagal dicatat sebagai warn; `IdleTimeout` 120 detik; `make dev` menjalankan migrate dulu; versi golangci-lint dipasang per versi di `bin/`; `.env` diekspor semuanya; aturan revive ditambah. Harness: redirect tidak diikuti (status dan `Location` dibandingkan), zona waktu `+08:00` lawan `+07:00` dianggap beda, cookie dibandingkan sebagai tidak ada, dihapus, atau di-set, file YAML dengan dua dokumen ditolak, `expect_before` tanpa `repeat` ditolak. Aturan auth dan role sekarang tertulis sebagai middleware operasi Huma (sebelum input dibaca), seperti urutan di backend lama. Yang ditunda ada di `docs/TODO.md`.
- Bukti gerbang Fase 1 (api baru jalan di `:4000`, backend lama di `:3200`):

```text
$ go run ./cmd/parity compare --cases parity/cases/health.yaml --old http://localhost:3200 --new http://localhost:4000
health                           same
1 case(s), 0 with diffs, report: parity/out/report.md

$ go run ./cmd/parity compare --cases parity/cases --old http://localhost:3200 --new http://localhost:3200
13 case(s), 0 with diffs, report: parity/out/report.md
```

  Case sekarang 13, mencakup 10 handler berbeda: health, login, me, daftar unit, detail unit, delay code, quick message (baru), material (baru), alert, access. Yang lama dibandingkan dengan dirinya sendiri: 0 beda. Gerbang "CI hijau" pindah ke push pertama: repo belum di-push, jadi workflow belum pernah jalan; cek lokal setara adalah `make check` hijau.

- 3 Des 2026: Task 9 selesai (alat pembanding, dikerjakan paralel di branch `feat/parity`, lalu digabung). `go run ./cmd/parity record --base <URL lama>` merekam jawaban tiap case ke `parity/out/old`; `go run ./cmd/parity compare --old <URL> --new <URL>` membandingkan dan menulis `parity/out/report.md`. 11 case: health, login (ok, password salah, rate limit 8 kali 401 lalu 429 dengan username acak), me tanpa session, daftar unit, detail unit (ada, tidak ada), delay code, alert, satu 403 di `/api/access`. Aturan pengecualian ketat: nilai boleh beda hanya kalau jenis dan bentuknya sama (misal jam `.683Z` lawan `Z` tetap gagal); file YAML dibaca ketat; cookie (nama dan atribut) ikut dibandingkan. Rekam ke demo lama (`http://localhost:3200`) lalu bandingkan dengan dirinya sendiri: `11 case(s), 0 with diffs`. Yang belum: cek isi tabel sesudah request yang mengubah data (`tables`), menyusul saat endpoint yang mengubah data diport.

- 3 Des 2026: Task 8 selesai (belum di-push, sesuai keputusan: lokal dulu). `Dockerfile` bertahap: build `CGO_ENABLED=0 -trimpath -ldflags "-s -w -X .../version.Commit=<sha>"`, hasil akhir di `gcr.io/distroless/static-debian12:nonroot` (dikunci digest, tanpa shell, `USER nonroot`) berisi `/app/api` dan `/app/fmsctl`, ukuran 31,4 MB. Perintah bawaan `CMD ["/app/api"]` (bukan ENTRYPOINT) supaya `docker run IMAGE /app/fmsctl migrate up` jalan dari image yang sama. `.github/workflows/ci.yml` punya 4 job: `check` (format, golangci-lint, `go test -race` dengan Postgres dan Redis service container berimage sama seperti `compose.yml`, govulncheck), `setup` (`scripts/setup-check.sh`), `commit-messages` (tolak atribusi Claude di rentang commit push atau PR), `image` (build di PR, push ke `ghcr.io/perspective-team/fms-be:<sha>` hanya di push ke `main`). Semua action dikunci commit SHA. `.github/dependabot.yml` mingguan untuk gomod (`/` dan `/tools`), github-actions, docker. Divalidasi lokal dengan actionlint 1.7.12 dan zizmor 1.33.1 (lulus). Perbaikan dari review Task 7: `make setup` memakai `docker compose up -d --wait --no-recreate db redis` (switch `SETUP_SKIP_INFRA_UP` dihapus, container dari clone lain dipakai ulang), Ctrl-C kedua mematikan api saat masih menunggu request, komentar `kill_delay` di `.air.toml`. Tidak ada pustaka baru.
- 3 Des 2026: Task 7 selesai. `cmd/api` (config, buka Postgres dan Redis lalu ping keduanya maksimal 10 detik sebelum melayani, jadi salah URL atau container mati langsung gagal dengan log jelas; log JSON `log/slog` mengikuti `LOG_LEVEL`; berhenti pelan-pelan saat SIGINT atau SIGTERM dalam `SHUTDOWN_TIMEOUT`). `make setup` (doctor, `.env` tidak ditimpa, unduh library, alat bantu, git hook, infra, migrate, pesan seed belum ada), `make dev` (infra plus air; worker belum ada), `make migrate-new name=...`, `make reset` (hanya host lokal). Git hook di `.githooks/`: pre-commit menjalankan `make fmt-check lint`, commit-msg menolak judul bukan conventional dan atribusi Claude. `scripts/setup-check.sh` menguji clone baru. Path yang tidak dikenal atau metode salah sekarang dijawab JSON: lihat `docs/QUESTIONS.md` untuk bedanya dengan backend lama. Dari review Task 6: `fmsctl migrate` sekarang berhenti saat Ctrl-C atau timeout walau koneksi macet, dan `connect_timeout=10` ditambahkan ke URL kalau belum ada. `make help` diperbaiki (sebelumnya nama file ikut tercetak). Tidak ada pustaka baru.
- 3 Des 2026: Task 6 selesai. 41 file migrasi disalin persis dari branch `dev` perspective-fms ke `db/migrations/` dan di-embed (`db.FS`). `scripts/check-migrations.sh <path-perspective-fms>` membandingkan isinya dengan `git show dev:` (dan melaporkan file yang kurang atau lebih). `fmsctl migrate up|status` (`make migrate`) memakai `DATABASE_URL` saja, `REDIS_URL` tidak perlu. Ekstensi `postgis` dibuat oleh migrasi pertama sendiri. Tes `TestUpOnEmptyDB` membuat database sementara `fms_mig_*` per run dan menghapusnya sesudahnya. Perubahan Makefile: `.env` dibaca otomatis, dan `make test` (jadi juga `make check`) gagal dengan pesan kalau `TEST_DATABASE_URL` atau `TEST_REDIS_URL` kosong, jadi tes infra tidak lagi dilewati diam-diam.
- 3 Des 2026: Task 5 selesai. `compose.yml` (project `fms-be`) menjalankan Postgres dan Redis; `make infra` dan `make down` sudah ada. Image dikunci: `timescale/timescaledb-ha:pg18.7-ts2.32.2` (PostgreSQL 18.7, TimescaleDB 2.32.2, PostGIS 3.7.0 tersedia) dan `redis:8.4-alpine` (Redis 8.4.8). Ekstensi `postgis` dan `timescaledb` tersedia tapi belum dipasang di database; migrasi nanti yang `CREATE EXTENSION`. Dites di database sementara: `postgis_full_version()` dan `extversion` 2.32.2 keluar. Port di laptop: Postgres 127.0.0.1:5442, Redis 127.0.0.1:6390 (demo lama 5433 dan 6380 tidak disentuh). Database `fms_test` dibuat otomatis oleh `infra/db/init/01-test-db.sql`; tes pakai Redis DB 15. `GET /api/health` mengembalikan `{"data":{"status","db","redis","ts"}}` seperti backend lama (probe paralel, batas 1,5 detik, 503 kalau ada yang mati, `Cache-Control: no-store`). Perubahan di `httpx`: properti `$schema` dan header `Link` bawaan Huma dimatikan supaya body sama persis dengan backend lama. Body dari Huma berakhir dengan newline, tidak berpengaruh ke klien JSON. (Diperbarui di Task 6: `make test` sekarang gagal kalau `TEST_*` kosong, tidak lagi melewati tes.)

- 3 Des 2026: Task 4 selesai. Paket `internal/apperr` (7 kode error, pesan sama dengan backend lama), `internal/i18n` (`Tr` dengan `{0}`, kamus Inggris diisi seperlunya) dan `internal/platform/httpx` (Huma, request id, bahasa, tangkap panic). Bahasa: hanya cookie `fms_lang` yang menentukan (awalnya ada cadangan `Accept-Language` untuk Android, dicabut di review akhir karena backend lama tidak punya). Validasi Huma (422) jadi `VALIDATION` 400 dengan teks `Data yang dikirim tidak valid (field): alasan.`; teks alasannya diterjemahkan ke Indonesia dan Inggris dengan kata-kata yang sama seperti Zod lama (wajib diisi, terlalu kecil/besar, pilihan, pola, format). Yang beda: field wajib yang hilang tertulis "diharapkan nilai, diterima undefined" karena Huma tidak menyebut tipenya. Field berlebih di body diabaikan seperti Zod lama (`AllowAdditionalPropertiesByDefault`). Error 5xx dicatat di log sekali dengan request id; `huma.Error4xx` dilarang di luar `httpx` (lint `forbidigo`). Tes: `make check` hijau. `internal/apperr` dan `internal/i18n` ditambah ke daftar boleh-impor di aturan depguard `internal/platform`.

- 3 Des 2026: Task 3 selesai. `internal/platform/config` membaca 6 setelan dari env: `DATABASE_URL` dan `REDIS_URL` wajib, sisanya punya default (`HTTP_ADDR=:4000`, `SITE_TZ=Asia/Makassar`, `LOG_LEVEL=info`, `SHUTDOWN_TIMEOUT=15s`). Nilai salah ditolak saat start. `SESSION_SECRET` sengaja tidak ada: session nanti pakai token acak di database. Tes: `go test -race ./internal/platform/config/` lulus 9 tes, `make check` hijau.
- 3 Des 2026: Task 2 selesai. `make check` menjalankan cek format, golangci-lint (0 issue), tes dengan `-race`, dan govulncheck. Alat bantu (sqlc v1.31.1, air v1.67.4, dbmate v2.38.2, govulncheck) dikunci di `tools/go.mod`, golangci-lint v2.15.0 di `bin/`. Linter menjaga folder `internal/platform` supaya tidak mengimpor folder fitur.
- 3 Des 2026: toolchain Go dinaikkan ke go1.27.4 (go.mod dan tools/go.mod). Alasannya govulncheck menemukan 15 celah di stdlib go1.27.1; dengan go1.27.4 hasilnya `No vulnerabilities found.` Cek patch Go terbaru tiap kali `make vuln` merah.
- 2 Des 2026: repo dibuat. Kerangka, aturan, dan file tracking ditulis (Task 1 fase 0).
