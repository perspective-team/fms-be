# Build, CI, dan deploy

Kembali ke [README](../README.md). Path di dokumen ini dihitung dari root repo.

## Image Docker dan CI

```bash
docker build --build-arg COMMIT=$(git rev-parse --short HEAD) -t fms-be:dev .
docker run --rm fms-be:dev /app/fmsctl
```

Image berisi tiga program: `/app/api` (bawaan), `/app/worker` dan `/app/fmsctl`. Tanpa shell, jalan sebagai user `nonroot`, membawa `/app/db/fixtures` (kerja di `/app`, jadi `/app/fmsctl seed` menemukan fixture). Contoh migrasi dari image: `docker run --rm -e DATABASE_URL=... -e FMS_DB_PASSWORD_CORE=... -e FMS_DB_PASSWORD_<ID>=... fms-be:dev /app/fmsctl migrate up`. Tambah site: env yang sama, perintah `/app/fmsctl site add <id>`.

`DATABASE_URL` adalah akun superuser dan dipakai fmsctl untuk membuat akun; api dan worker login sebagai `fms_core` dan `fms_site_<id>`. Password di `.env.example` sudah diketahui umum: di server wajib diganti.

Catatan deploy worker:

- `DATABASE_URL` worker harus sambungan langsung ke Postgres atau lewat PgBouncer mode session. Worker memegang kunci advisory per sesi (supaya cuma satu worker per site yang jalan); di PgBouncer mode transaction kunci itu bisa pindah sambungan dan lepas diam-diam.
- Satu proses worker per site: isi `FMS_SITE`, `FMS_REDIS_DB` (nomor dari `fmsctl site list`) dan `FMS_DB_PASSWORD_<ID>`. Pakai `restart: unless-stopped`.
- Batas login memakai perintah Redis `EXPIRE ... NX`, jadi Redis server harus versi 7.0 atau lebih baru (compose dan CI memakai 8.4). Di Redis 6 login tetap jalan, tetapi batasnya dilewati dengan peringatan di log.

CI ada di `.github/workflows/ci.yml` (jalan di PR yang sudah siap review dan di setiap push ke `main`; PR draft tidak menjalankan apa pun, tandai siap dengan `gh pr ready`). Hemat menit: PR yang cuma mengubah docs (`*.md`, `.claude/`, template GitHub) melewati tes, tapi semua cek tetap muncul hijau; uji `make setup` cuma jalan kalau `Makefile`, `scripts/`, compose, `.env.example`, `go.mod` atau `ci.yml` berubah. Filternya `scripts/ci-changed.sh`. Isi job: job `check` mengosongkan disk runner dulu (sejak 7 Des `make fma-check` kehabisan disk), lalu `make gen-check`, `make openapi-check`, cek format dan lint, `make fma-check`, tes dengan `-race`, govulncheck, job `worker-replay` (worker Go lawan golden), uji `make setup` di clone baru, tolak atribusi Claude di pesan commit, lalu build image. Gerbang parity tidak ada di CI (Task 12 tidak menambahkannya; butuh repo lama dan Docker). Image hanya di-push ke `ghcr.io/perspective-team/fms-be:<sha>` kalau push ke `main`.

## Jalan di server

`deploy/compose.yml` menjalankan semuanya: Postgres, Redis, migrasi, api, web (fms-fe), dan per site satu worker, simulator dan mapconv. Dites di laptop, belum pernah di server. Butuh Docker Engine 26 dan Compose 2.25 atau lebih baru.

```bash
cp deploy/.env.example deploy/.env && chmod 600 deploy/.env   # lalu isi
alias fms='docker compose --env-file deploy/.env -f deploy/compose.yml'
fms pull
fms up -d --wait db redis
fms run --rm migrate /app/fmsctl site add mbma     # server baru saja: buat site dan isi data awal, ulangi per site
fms run --rm migrate /app/fmsctl site list         # nomor Redis harus sama dengan FMS_REDIS_DB_* di deploy/.env
fms up -d --wait
```

- Data lama dipindah (bukan data awal): jangan `site add`, ikuti [rencana pindah data](superpowers/plans/2027-01-02-import-one-site-database.md). Belum pernah dijalankan di server.
- Naik versi: backup dulu, ganti `FMS_BE_TAG` dan `FMS_FE_TAG` bersamaan, lalu `fms pull` dan `fms up -d --wait`. Migrasi jalan sendiri sebelum api menyala. Balik ke tag lama aman cuma kalau versi baru tidak membawa migrasi; selain itu pulihkan backup.
- Tiap layanan punya akun Redis sendiri (`redis_acl` di `deploy/compose.yml`): akun per site cuma bisa membuka nomor Redis site-nya (dan nomor 0, isinya cuma hitungan login), `mapconv` cuma antrean peta. Kode baru yang memakai perintah Redis lain bisa ditolak dengan `NOPERM` di log: tambahkan izinnya di situ.
- Site dinyalakan lewat `COMPOSE_PROFILES`. Site dihapus dari daftar itu: matikan dulu dengan `fms stop worker-<id> simulator-<id> mapconv-<id>`.
- Web cuma terbuka di `127.0.0.1`. Reverse proxy di server yang sama meneruskan semua alamat ke situ, mengisi `X-Forwarded-For` dan `X-Forwarded-Proto`, mematikan buffering untuk `/<site>/api/stream` dan `/<site>/api/tablet/stream`, dan menerima body sampai 22 MB di `/<site>/api/site/`.
- Jangan pernah `fms down -v`: itu menghapus database, Redis dan peta.

## mapconv tanpa compose server

Di server: jangan build, kunci image worker lama di GHCR lewat digest, lalu isi alamat database dan Redis milik api (dilihat dari network `internal`) dan folder peta yang sama dengan api. Contoh isi `.env` server (digest diambil dengan `docker buildx imagetools inspect ghcr.io/perspective-team/perspective-fms-worker:<tag build 6c092b5>`; satu container per site; image harus dari commit multi-site, `6c092b5` atau sesudahnya, belum dicoba di server):

```bash
MAPCONV_IMAGE=ghcr.io/perspective-team/perspective-fms-worker@sha256:<digest>
MAPCONV_DB_HOST=db
MAPCONV_DB_PORT=5432
MAPCONV_DB_NAME=fms_app
MAPCONV_REDIS_URL=redis://redis:6379
MAPCONV_SITE_MAPS=site_maps
MAPCONV_PULL_POLICY=missing
```

Tiap container juga butuh `FMS_SITE`, `FMS_REDIS_DB` dan `FMS_DB_PASSWORD_<ID>` site-nya. Di laptop diisi `scripts/mapconv.sh`.

`MAPCONV_SITE_MAPS=site_maps` memakai volume bernama `site_maps`; mount volume itu juga ke container api di path `SITE_MAPS_DIR`-nya. Kalau berupa folder di host, folder itu harus bisa ditulis uid 1000 (`node`). Image dibangun ulang hanya kalau mapconv di repo lama berubah.
