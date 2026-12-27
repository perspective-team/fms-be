# Build, CI, dan deploy

Kembali ke [README](../README.md). Path di dokumen ini dihitung dari root repo.

## Image Docker dan CI

```bash
docker build --build-arg COMMIT=$(git rev-parse --short HEAD) -t fms-be:dev .
docker run --rm fms-be:dev /app/fmsctl
```

Image berisi tiga program: `/app/api` (bawaan), `/app/worker` dan `/app/fmsctl`. Tanpa shell, jalan sebagai user `nonroot`, membawa `/app/db/fixtures` (kerja di `/app`, jadi `/app/fmsctl seed` menemukan fixture). Contoh migrasi dari image: `docker run --rm -e DATABASE_URL=... fms-be:dev /app/fmsctl migrate up`.

Catatan deploy worker:

- `DATABASE_URL` worker harus sambungan langsung ke Postgres atau lewat PgBouncer mode session. Worker memegang kunci advisory per sesi (supaya cuma satu worker yang jalan); di PgBouncer mode transaction kunci itu bisa pindah sambungan dan lepas diam-diam.
- Setelah ganti profil site, worker keluar dengan kode 0 dan mengandalkan Docker untuk menyalakannya lagi. Pakai `restart: unless-stopped` atau `always`, jangan `on-failure` (kode 0 tidak dianggap gagal, worker tidak nyala lagi).
- Batas login memakai perintah Redis `EXPIRE ... NX`, jadi Redis server harus versi 7.0 atau lebih baru (compose dan CI memakai 8.4). Di Redis 6 login tetap jalan, tetapi batasnya dilewati dengan peringatan di log.

CI ada di `.github/workflows/ci.yml` (jalan di PR yang sudah siap review dan di setiap push ke `main`; PR draft tidak menjalankan apa pun, tandai siap dengan `gh pr ready`). Hemat menit: PR yang cuma mengubah docs (`*.md`, `.claude/`, template GitHub) melewati tes, tapi semua cek tetap muncul hijau; uji `make setup` cuma jalan kalau `Makefile`, `scripts/`, compose, `.env.example`, `go.mod` atau `ci.yml` berubah. Filternya `scripts/ci-changed.sh`. Isi job: job `check` mengosongkan disk runner dulu (sejak 7 Des `make fma-check` kehabisan disk), lalu `make gen-check`, `make openapi-check`, cek format dan lint, `make fma-check`, tes dengan `-race`, govulncheck, job `worker-replay` (worker Go lawan golden), uji `make setup` di clone baru, tolak atribusi Claude di pesan commit, lalu build image. Gerbang parity tidak ada di CI (Task 12 tidak menambahkannya; butuh repo lama dan Docker). Image hanya di-push ke `ghcr.io/perspective-team/fms-be:<sha>` kalau push ke `main`.

## mapconv di server

Di server: jangan build, kunci image worker lama di GHCR lewat digest, lalu isi alamat database dan Redis milik api (dilihat dari network `internal`) dan folder peta yang sama dengan api. Contoh isi `.env` server (digest diambil dengan `docker buildx imagetools inspect ghcr.io/perspective-team/perspective-fms-worker:<tag build 2258cc9e>`; minimal `e8817d3e`, sejak itu mapconv menulis ke subfolder `FMS_SITE`, jadi isi sama dengan site aktif api):

```bash
MAPCONV_IMAGE=ghcr.io/perspective-team/perspective-fms-worker@sha256:<digest>
MAPCONV_DATABASE_URL=postgres://<user>:<password>@db:5432/fms?sslmode=disable
MAPCONV_REDIS_URL=redis://redis:6379/0
MAPCONV_SITE_MAPS=site_maps
MAPCONV_PULL_POLICY=missing
FMS_SITE=<site>
```

`MAPCONV_SITE_MAPS=site_maps` memakai volume bernama `site_maps`; mount volume itu juga ke container api di path `SITE_MAPS_DIR`-nya. Kalau berupa folder di host, folder itu harus bisa ditulis uid 1000 (`node`). Image dibangun ulang hanya kalau mapconv di repo lama berubah.
