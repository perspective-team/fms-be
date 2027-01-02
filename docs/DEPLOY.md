# Build, CI, dan deploy

Kembali ke [README](../README.md). Path di dokumen ini dihitung dari root repo.

## Image Docker dan CI

```bash
docker build --build-arg COMMIT=$(git rev-parse --short HEAD) -t fms-be:dev .
docker run --rm fms-be:dev /app/fmsctl
```

Image berisi empat program: `/app/api` (bawaan), `/app/worker`, `/app/ingest` (GPS McEasy) dan `/app/fmsctl`. Tanpa shell, jalan sebagai user `nonroot`, membawa `/app/db/fixtures` (kerja di `/app`, jadi `/app/fmsctl seed` menemukan fixture). Contoh migrasi dari image: `docker run --rm -e DATABASE_URL=... -e FMS_DB_PASSWORD_CORE=... -e FMS_DB_PASSWORD_<ID>=... fms-be:dev /app/fmsctl migrate up`. Tambah site: env yang sama, perintah `/app/fmsctl site add <id>`.

`DATABASE_URL` adalah akun superuser dan dipakai fmsctl untuk membuat akun; api dan worker login sebagai `fms_core` dan `fms_site_<id>`. Password di `.env.example` sudah diketahui umum: di server wajib diganti.

Catatan deploy worker:

- `DATABASE_URL` worker harus sambungan langsung ke Postgres atau lewat PgBouncer mode session. Worker memegang kunci advisory per sesi (supaya cuma satu worker per site yang jalan); di PgBouncer mode transaction kunci itu bisa pindah sambungan dan lepas diam-diam.
- Satu proses worker per site: isi `FMS_SITE`, `FMS_REDIS_DB` (nomor dari `fmsctl site list`) dan `FMS_DB_PASSWORD_<ID>`. Pakai `restart: unless-stopped`.
- Batas login memakai perintah Redis `EXPIRE ... NX`, jadi Redis server harus versi 7.0 atau lebih baru (compose dan CI memakai 8.4). Di Redis 6 login tetap jalan, tetapi batasnya dilewati dengan peringatan di log.

CI ada di `.github/workflows/ci.yml` (jalan di PR yang sudah siap review dan di setiap push ke `main`; PR draft tidak menjalankan apa pun, tandai siap dengan `gh pr ready`). Hemat menit: PR yang cuma mengubah docs (`*.md`, `.claude/`, template GitHub) melewati tes, tapi semua cek tetap muncul hijau; uji `make setup` cuma jalan kalau `Makefile`, `scripts/`, compose, `.env.example`, `go.mod` atau `ci.yml` berubah. Filternya `scripts/ci-changed.sh`. Isi job: job `check` mengosongkan disk runner dulu (sejak 7 Des `make fma-check` kehabisan disk), lalu `make gen-check`, `make openapi-check`, cek format dan lint, `make fma-check`, tes dengan `-race`, govulncheck, job `worker-replay` (worker Go lawan golden), uji `make setup` di clone baru, tolak atribusi Claude di pesan commit, lalu build image. Gerbang parity tidak ada di CI (Task 12 tidak menambahkannya; butuh repo lama dan Docker). Image hanya di-push ke `ghcr.io/perspective-team/fms-be:<sha>` kalau push ke `main`.

## Jalan di server

`deploy/compose.yml` menjalankan semuanya: Postgres, Redis, migrasi, api, web (fms-fe), per site satu worker, simulator dan mapconv, dan `ingest` (GPS McEasy) kalau profil `mceasy` dinyalakan. Dites di laptop, belum pernah di server. Butuh Docker Engine 26 dan Compose 2.25 atau lebih baru.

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
- Tiap layanan punya akun Redis sendiri (`redis_acl` di `deploy/compose.yml`): akun per site cuma bisa membuka nomor Redis site-nya (dan nomor 0, isinya cuma hitungan login), `mapconv` cuma antrean peta, `ingest` cuma menulis ke `tlm:raw`. Kode baru yang memakai perintah Redis lain bisa ditolak dengan `NOPERM` di log: tambahkan izinnya di situ. Compose tidak membuat ulang Redis kalau cuma `redis_acl` atau password-nya yang berubah: jalankan `fms up -d --wait --force-recreate --no-deps redis`, kalau tidak akun baru dijawab `WRONGPASS`.
- Site dinyalakan lewat `COMPOSE_PROFILES`. Site dihapus dari daftar itu: matikan dulu dengan `fms stop worker-<id> simulator-<id> mapconv-<id>`.
- Web cuma terbuka di `127.0.0.1`. Reverse proxy di server yang sama meneruskan semua alamat ke situ, mengisi `X-Forwarded-For` dan `X-Forwarded-Proto`, mematikan buffering untuk `/<site>/api/stream` dan `/<site>/api/tablet/stream`, dan menerima body sampai 22 MB di `/<site>/api/site/`.
- Jangan pernah `fms down -v`: itu menghapus database, Redis dan peta.

## GPS McEasy

`/app/ingest` menerima webhook lokasi dari McEasy dan meneruskannya ke `tlm:raw` di nomor Redis site pemilik unitnya, lalu worker site itu yang mengolah. Satu proses untuk semua site aktif, tanpa migrasi baru. Env-nya: `DATABASE_URL`, `REDIS_URL`, `FMS_DB_PASSWORD_CORE`, `FMS_DB_PASSWORD_<ID>` tiap site aktif, dan `MCEASY_*`. Database cuma dibaca. Ada site aktif yang tidak bisa dibaca saat start berarti ingest tidak mau menyala.

1. Di `deploy/.env`: tambah `mceasy` ke `COMPOSE_PROFILES`, isi `REDIS_PASSWORD_INGEST` (`openssl rand -hex 24`) dan `MCEASY_WEBHOOK_SECRET` (`openssl rand -hex 32`), lalu `fms up -d --wait --force-recreate --no-deps redis` (datanya tetap, layanan lain menyambung lagi sendiri) dan `fms up -d --wait`. Ingest cuma terbuka di `127.0.0.1:3210` (`INGEST_PORT`). Tanpa compose server: jalankan `/app/ingest` dengan env di atas.
2. Reverse proxy HTTPS: arahkan `/webhooks/mceasy` ke port itu. Alamat lain tidak perlu dibuka. Nginx: `location ^~ /webhooks/mceasy { proxy_pass http://127.0.0.1:3210; access_log off; }` di blok `server` HTTPS, di atas `location /`. Log dimatikan karena alamatnya bisa memuat token.
3. McEasy, Settings > Webhook: isi alamat `https://<domain>/webhooks/mceasy`, secret yang sama, dan event Location (`DVC-DU/L1`).
4. FMS, Master Data > Unit: isi GPS IMEI unit dengan `imei` di McEasy. Perubahan terbaca paling lama 15 detik. Supaya unitnya dibuat lagi tiap seed, tulis juga di `SEED_GPS_UNITS`. Untuk site khusus uji GPS isi `GPS_ONLY_SITES` sebelum `fmsctl site add`.
5. FMS, Pengaturan: naikkan batas offline jadi 180 detik (site `GPS_ONLY_SITES` sudah otomatis). McEasy mengirim sekitar tiap 1 menit, jadi dengan bawaan 60 detik unit bolak-balik offline.

Site uji GPS: bka, terpisah dari mbma dan wbn. Isinya cuma unit `SEED_GPS_UNITS`, tanpa unit demo, histori, dan simulator, dan batas offline langsung 180 detik.

1. Di `deploy/.env`: tambah `bka` ke `COMPOSE_PROFILES`, isi `FMS_DB_PASSWORD_BKA` dan `REDIS_PASSWORD_WORKER_BKA`, biarkan `GPS_ONLY_SITES=bka`, dan tulis kendaraan uji di `SEED_GPS_UNITS`.
2. `fms up -d --wait --force-recreate --no-deps redis`, lalu `fms run --rm migrate /app/fmsctl site add bka`. Nomor Redis di `fmsctl site list` harus sama dengan `FMS_REDIS_DB_BKA`.
3. `fms up -d --wait`. Site bka langsung terdaftar sesudah langkah 2, jadi api dan ingest lama belum punya password-nya sampai langkah ini selesai.
4. Kendaraan uji berikutnya ditambah di Master Data > Unit. Mengubah `SEED_GPS_UNITS` sesudah site terisi tidak berpengaruh.

Peta dasar yang di-upload di bka tidak dikonversi, karena mapconv-nya tidak ada.

Signature McEasy belum terbukti cocok dengan kiriman asli. Sampai terbukti:

1. Isi `MCEASY_SIGNATURE_MODE=log` dan `MCEASY_WEBHOOK_TOKEN` hasil `openssl rand -hex 32`, lalu `fms up -d --wait`. Alamat di McEasy jadi `https://<domain>/webhooks/mceasy/<token>`. Kiriman tanpa signature diterima, jadi siapa pun yang tahu alamat itu bisa memasukkan posisi palsu: jangan dibagikan.
2. Pasang secret yang sama di dua sisi, lalu cari `signature McEasy cocok` di log ingest.
3. Sudah muncul: kosongkan `MCEASY_SIGNATURE_MODE`, lalu `fms up -d --wait`. Token boleh tetap dipakai.

Yang perlu diketahui:

- Unit dicari lewat GPS IMEI. Kalau tidak ada yang cocok: kode unit yang sama dengan nomor lambung (`hull_no`), lalu plat nomor di McEasy. IMEI yang dipakai dua unit ditolak.
- Unit data awal digerakkan simulator. Jangan pasang GPS asli ke unit itu selagi simulator jalan, karena data asli dan simulasi tercampur.
- Yang masuk cuma posisi, kecepatan, arah, dan mesin hidup. Event lain dilewati dan data mentahnya tidak disimpan. BBM, HM, dan muatan tidak ada di event ini.
- Cek: `curl -s http://127.0.0.1:3210/health`, lalu `fms logs ingest`. `GPS belum terdaftar` berarti IMEI belum diisi, `signature McEasy tidak cocok` berarti secret beda atau belum dipasang di McEasy.
- Redis mati: titik ditahan di memori (maksimal 50.000, sesudah itu dijawab 503) dan dikirim setelah hidup lagi. Ingest yang mati mendadak kehilangan titik yang belum terkirim, biasanya 2 detik terakhir.
- Di laptop: `make ingest` selagi `make dev` jalan.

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
