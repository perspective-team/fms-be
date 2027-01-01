# Rencana pindah data ke fms-be

Status: **rencana saja, belum ada yang dijalankan** (2 Jan 2027). Untuk pengurus server dan Abel. Tiap langkah butuh izin Abel.
Repo ini public: alamat server, password dan isi data tidak ditulis di sini.

**Tujuan:** data aplikasi lama (`perspective-fms`) masuk ke susunan fms-be: satu database `fms_app`, schema `core` (akun,
role, daftar site) dan satu schema per site.

**Cara:** tidak menulis alat impor baru. Alat lama (`scripts/site-db.sh import` di `perspective-fms` `6c092b59`) sudah
mengubah database satu site menjadi `core` plus schema site, dengan hitung baris dan batal otomatis. Hasilnya disalin ke
Postgres fms-be, lalu `fmsctl migrate up` menambah migrasi yang cuma ada di fms-be.

```text
Jalur A  satu database per site (fms_mbma, fms_wbn) -> [alat lama] -> fms_app lama -> lanjut ke jalur B
Jalur B  fms_app lama (sudah multi-site, PG 16)     -> [pg_dump / pg_restore] -> fms_app baru (PG 18 + TimescaleDB) -> [fmsctl migrate up]
```

Server yang sudah multi-site cuma butuh jalur B. Server yang masih satu database per site butuh A lalu B.

**Jalan balik:** Postgres, Redis, folder peta dan `.env` lama tidak pernah ditulis. fms-be memakai container dan volume sendiri
yang diisi dari salinan. Balik = matikan yang baru, nyalakan yang lama.

## Yang sudah dicek dari kode

| Hal | Hasil |
| --- | --- |
| Database satu site langsung dipakai fms-be | ditolak, `ErrLegacyDatabase` (ada `public.app_user`) |
| `fms_app` lama | lolos cek itu, karena `app_user` sudah pindah dari `public` |
| Beda migrasi dengan `6c092b59` | cuma 5 file `_fmsbe_`: 4 di site, 1 di `core` |
| Nomor migrasi fms-be lebih tua dari yang terakhir jalan | dbmate tanpa mode strict menjalankan semua yang belum tercatat; dibuktikan di gladi |
| Nomor Redis per site | ikut di `core.site.redis_db`, jadi sama |

Efek 5 migrasi itu ke data yang sudah ada:

| Migrasi | Efek | Bisa dibalik |
| --- | --- | --- |
| `20261203000001_fmsbe_timescaledb` | `telemetry` jadi hypertable, semua barisnya disalin. Terlama | tidak |
| `20261205000000_fmsbe_auth_session` | tabel baru kosong | ya |
| `20261211083907_fmsbe_alert_dedupe` | **menghapus alert kembar**, yang tertua disimpan, catatan orang dipindah ke situ | tidak |
| `20261230000000_fmsbe_alert_standby_once` | indeks unik. **Gagal kalau ada alert `standby_moving` kembar**, tidak ada pembersihnya | ya |
| `core/20261230000000_fmsbe_auth_session` | tabel baru kosong | ya |

Karena itu migrasi tidak pernah dijalankan di database asli, cuma di salinan.

## Hasil gladi kecil dengan data tiruan (2 Jan 2027)

Jalur B saja, di laptop: seed bka dan mbma, dump 9,9 MB, PG 16 ke `timescaledb-ha` pg18.7, `fmsctl` dari `1af59d2`.
**Tidak menggantikan gladi dengan dump asli.**

| Cek | Hasil |
| --- | --- |
| Dua kali dari nol | lulus: dump 3 detik, restore 7 sampai 11 detik, `migrate up` 1 sampai 2 detik, 0 pending |
| Jumlah baris tiap site dan `core` | sama, cuma `auth_session 0` yang baru |
| md5 isi 50 tabel per site | sama sebelum dan sesudah |
| 3 alert kembar disisipkan | terhapus sesuai rencana |
| 2 baris `standby_moving` kembar disisipkan | `migrate up` berhenti (23505). Sesudah kembarannya dihapus, diulang dan selesai. Jadi migrasi yang berhenti bisa dilanjutkan |
| 136 alamat GET per role, app lama lawan fms-be | status dan isi sama, kecuali urutan baris dan pembulatan sekitar 1e-7. 6 sampai 18 di antaranya dijawab 400 di dua sisi, jadi tidak membuktikan apa-apa |

Belum dites: dump asli, jalur A, salinan Redis dan peta (2e), worker di atas hasil pindahan (2f), jalan balik (2g).

## Syarat sebelum hari pindah

- [x] fms-be #50 dan fms-fe #6 sudah di `main` (2 Jan 2027).
- [ ] Image keduanya ada di GHCR. Image fms-fe baru dikirim sesudah fms-fe #7 masuk `main`.
- [ ] Compose server (`deploy/compose.yml`, cara pakai di `docs/DEPLOY.md`) sudah jalan di server uji.
- [ ] `fmsctl` berhenti menunggu sesudah 30 menit (`commandTimeout`, `cmd/fmsctl/main.go`). Kalau gladi butuh lebih dari 10
  menit per perintah, naikkan dulu batas itu di PR sendiri.
- [ ] Versi aplikasi lama di server sama dengan `6c092b59`. Kalau lebih baru, fms-be harus mengejar dulu: migrasi yang tidak
  dikenal fms-be berarti kolom yang tidak dia isi.
- [ ] Backup pernah dipulihkan di mesin lain dan jumlah barisnya sama (langkah 1).
- [ ] Gladi penuh lulus dua kali dengan dump asli (langkah 2).
- [ ] Disk kosong minimal 3 kali ukuran database ditambah 5 GB.

## Variabel dan fungsi yang dipakai semua langkah

Dijalankan di terminal server, dari folder `perspective-fms`. `LAMA` = container Postgres lama, `BARU` = container Postgres fms-be.

```bash
umask 077; B=~/backup-fmsbe; mkdir -p $B
LAMA=$(docker compose ps -q db); BARU=<container db fms-be>; SITES="mbma wbn"
ql() { docker exec -i "$LAMA" psql -U fms -v ON_ERROR_STOP=1 "$@"; }
qb() { docker exec -i "$BARU" psql -U fms -v ON_ERROR_STOP=1 "$@"; }
# hitung <container> <site> <berkas>: sebagai akun site, superuser ditolak skripnya
hitung() { docker exec -i "$1" psql -U "fms_site_$2" -d fms_app -tA -v schema="$2" < infra/db/count-rows.sql > "$3"; }
# hitung_core <container> <berkas>: count-rows.sql melewati role dan role_access, jadi dihitung terpisah
hitung_core() { { docker exec -i "$1" psql -U fms_core -d fms_app -tA -v schema=core < infra/db/count-rows.sql
  docker exec -i "$1" psql -U fms_core -d fms_app -tAc "SELECT 'role ' || count(*) FROM core.role UNION ALL SELECT 'role_access ' || count(*) FROM core.role_access"; } > "$2"; }
```

## Langkah 1: backup dan bukti bisa dipulihkan

Aplikasi tetap jalan. Backup = lima hal yang diambil berpasangan. Database tanpa folder peta (atau sebaliknya) tidak cukup:
`mapconv` menghapus file peta yang tidak punya baris di database.

```bash
docker exec "$LAMA" pg_dump -U fms -Fc fms_app > $B/fms_app.dump
docker exec "$LAMA" pg_dumpall -U fms --roles-only > $B/roles.sql
docker run --rm -v <volume site_maps>:/d:ro -v $B:/b alpine tar czf /b/site-maps.tgz -C /d .
docker run --rm -v <volume redis_data>:/d:ro -v $B:/b alpine tar czf /b/redis.tgz -C /d .
cp -p .env $B/env-lama; git rev-parse HEAD > $B/commit-lama.txt
docker ps --format '{{.Names}} {{.Image}}' > $B/image-lama.txt
for s in $SITES; do hitung "$LAMA" $s $B/$s.lama.txt; done; hitung_core "$LAMA" $B/core.lama.txt
ls -l $B; sha256sum $B/* > ~/backup-fmsbe.sha256
```

- [ ] Tidak ada berkas 0 byte. Salin ke mesin lain, cocokkan `sha256sum`. `env-lama`, `roles.sql` dan dump berisi hash atau
  password: jangan lewat chat.
- [ ] Di mesin lain: Postgres kosong dengan image yang sama seperti server lama, buat akunnya, `createdb fms_app`,
  `pg_restore -U fms -d fms_app --exit-on-error`, lalu `hitung` dan `hitung_core` lagi. Tabel yang terus ditulis boleh beda selama
  aplikasi jalan; di backup terakhir (langkah 3) semua harus sama.

Satu database per site: ganti `fms_app` dengan nama tiap database, dan `hitung` memakai `-U fms -v schema=public`. Database itu belum punya `core`, jadi `hitung_core` dilewati.

## Langkah 2: gladi di laptop atau server uji, pakai dump asli

Container dan volume baru, port sendiri. Jangan memakai database laptop yang sudah ada.

- [ ] **2a. Cuma jalur A.** Nyalakan `perspective-fms` `6c092b59` dengan `COMPOSE_PROJECT_NAME` sendiri, pulihkan dump satu site, lalu:

  ```bash
  make site-import SITE=mbma FROM=fms_mbma
  make site-import SITE=wbn FROM=fms_wbn      # cuma kalau datanya dipindah
  ```

  Alatnya berhenti dan meminta keputusan kalau username sama (`SAME`) atau menu role beda (`ROLES=core`). Catat jawabannya,
  dipakai lagi di hari pindah. Syarat dan jebakannya: `docs/17-pindah-multi-site.md` bagian A3 sampai A8 di repo lama.
  Migrasi database sumber minimal `20261226000000`. Hasilnya `fms_app` lama: buat dump-nya, lanjut 2b.

- [ ] **2b. Cek data yang bisa menggagalkan migrasi**, di `fms_app` lama, per site, **masuk sebagai akun site itu** (`psql -U fms_site_<id> -d fms_app`). Sebagai superuser nama tabelnya tidak ketemu:

  ```sql
  -- harus 0 baris. Kalau ada, migrasi 20261230000000 gagal
  SELECT unit_id, created_at, count(*) FROM alert WHERE type = 'standby_moving' GROUP BY 1, 2 HAVING count(*) > 1;
  -- jumlah alert yang akan dihapus migrasi 20261211083907
  SELECT coalesce(sum(n - 1), 0) AS dihapus FROM (SELECT count(*) AS n FROM alert WHERE unit_id IS NOT NULL
    AND (type IN ('idle','offline','geofence_violation','hm_missing','fatigue','left_dump_loaded')
         OR (type = 'fuel_anomaly' AND ref_table IS NULL))
    GROUP BY type, unit_id, created_at, coalesce(ref_id, 0), coalesce(payload->>'geofenceId', '')) x;
  -- versi yang sudah jalan. Semuanya harus ada di db/migrations fms-be
  SELECT version FROM schema_migrations ORDER BY 1;
  ```

  Ada `standby_moving` kembar: berhenti. Pembersihnya dibuat sebagai migrasi fms-be baru lewat PR, bukan SQL tangan di server.

- [ ] **2c. Salin ke Postgres fms-be.** Akun dibuat dulu, karena dump menyebut pemilik tiap schema. Pakai `pg_restore` dari
  container baru (PG 18 membaca dump PG 16; kebalikannya tidak).

  ```bash
  for r in fms_core $(printf 'fms_site_%s ' $SITES); do qb -d postgres -c "CREATE ROLE $r LOGIN"; done
  qb -d postgres -c "CREATE DATABASE fms_app"
  docker exec -i "$BARU" pg_restore -U fms -d fms_app --exit-on-error < $B/fms_app.dump
  for s in $SITES; do hitung "$BARU" $s $B/$s.salin.txt; diff $B/$s.lama.txt $B/$s.salin.txt && echo "$s SAMA"; done
  hitung_core "$BARU" $B/core.salin.txt; diff $B/core.lama.txt $B/core.salin.txt && echo "core SAMA"
  ```

- [ ] **2d. Migrasi fms-be.** `FMS_DB_PASSWORD_*` diisi nilai yang sama dengan `.env` lama. Jangan `fmsctl seed` dan jangan
  `fmsctl site add`: site sudah terdaftar, dan seed menghapus data.

  ```bash
  # di server: fmsctl = fms run --rm migrate /app/fmsctl (alias fms ada di docs/DEPLOY.md)
  time fmsctl migrate up
  fmsctl migrate status       # 0 pending di core dan tiap site
  fmsctl site list            # site dan nomor Redis sama dengan core.site lama
  for s in $SITES; do hitung "$BARU" $s $B/$s.baru.txt; diff $B/$s.lama.txt $B/$s.baru.txt; done
  hitung_core "$BARU" $B/core.baru.txt; diff $B/core.lama.txt $B/core.baru.txt
  qb -d fms_app -c "SELECT hypertable_schema, hypertable_name, num_chunks FROM timescaledb_information.hypertables"
  qb -d fms_app -c "ANALYZE"
  ```

  Beda yang boleh cuma: `auth_session 0` (tabel baru, di `core` dan tiap site), `alert` berkurang persis sebanyak angka 2b, dan `alert_activity`
  berkurang sebanyak baris `created` milik alert yang dihapus. Selain itu: gagal.

- [ ] **2e. Redis dan peta.** Salin volume Redis lama ke volume baru (stack lama mati), bukan memakai volume yang sama. Yang
  penting `sim:clock`: tanpa itu simulator mengirim ulang shift berjalan, lalu BBM dan ritase terhitung dua kali.
  Redis minimal versi 7. Isi `site_maps` disalin ke volume baru, susunan `<site>/tiles` tetap, pemilik uid 1000, dan
  harus bisa ditulis juga oleh api (di `deploy/compose.yml` api jalan sebagai uid itu).
- [ ] **2f. Nyalakan worker, api, simulator, mapconv, fms-fe**, lalu jalankan daftar cek di langkah 5.
- [ ] **2g. Coba jalan balik** (langkah 6) di gladi juga. Catat lama 2c, 2d dan waktu total. Itu perkiraan lama aplikasi mati.
- [ ] **2h. Ulangi 2c sampai 2g sekali lagi dari nol.** Hasil dan hitungan harus sama.

## Langkah 3: hari pindah, aplikasi lama mati

- [ ] Kabari semua pemakai: aplikasi mati sebentar, sesudahnya **semua orang dan semua tablet login ulang** (sesi lama ada di
  cookie, tidak bisa dipindah).
- [ ] Image fms-be dan fms-fe sudah diunduh sebelum mematikan apa pun.
- [ ] Matikan web, worker, simulator dan mapconv lama. `db` lama tetap hidup, Redis lama dimatikan sesudah datanya tertulis.
- [ ] Pastikan tidak ada yang tersambung: `SELECT count(*) FROM pg_stat_activity WHERE datname = 'fms_app' AND application_name LIKE 'fms%'` harus 0.
- [ ] Ulangi semua langkah 1. Sekarang hitungannya harus persis sama, tanpa kecuali. Salin lagi ke mesin lain.

## Langkah 4: pindahkan

- [ ] Jalankan 2b (angkanya bisa berubah sejak gladi), 2c, 2d, 2e dengan dump dari langkah 3.
- [ ] `deploy/.env`: password database dari `.env` lama, `COOKIE_SECURE=true`, `TRUST_PROXY=true` kalau di belakang nginx,
  `LEGACY_TABLET_SITE` sama dengan yang lama (tablet Android tanpa nama site), `FMS_BRAND` sama, `FMS_REDIS_DB_*` sama dengan `fmsctl site list`.
- [ ] Nyalakan: worker per site, api, mapconv, fms-fe, simulator terakhir.
- [ ] Alihkan reverse proxy ke fms-fe. Blok lama disimpan, jadi balik = satu baris. Batas ukuran body dan buffering SSE sama
  dengan yang lama (A9 di `docs/17`).

Berhenti dan balik (langkah 6) kalau ada hitungan yang beda tanpa penjelasan, atau waktu lewat dua kali lama gladi.

## Langkah 5: cek sebelum dan sesudah dibuka

| Cek | Harus |
| --- | --- |
| `GET /api/health` | 200, `core` dan Redis ok |
| `GET /api/sites` sebagai developer | semua site `live` paling lama 30 menit sesudah nyala |
| Log worker tiap site | `"live":true`, tidak ada ERROR |
| Jumlah ritase sampai jam aplikasi dimatikan | sama dengan sebelum pindah (tidak terhitung dua kali) |
| Laporan satu shift yang sudah selesai | angkanya sama dengan tangkapan layar aplikasi lama |
| Akun satu site membuka site lain | 404 |
| Login tablet web dan satu APK | pilih unit, masuk, P2H, peta tampil |
| Peta dasar upload, desain DXF | tampil, upload peta kecil sampai Siap |
| `docker stats`, `df -h` | sesuai hasil gladi |

## Langkah 6: balik ke aplikasi lama

Batas memutuskan: 4 jam sesudah dibuka, di hari yang sama. **Data yang masuk sesudah dibuka tidak ikut balik.** Lewat itu,
masalah diperbaiki di fms-be.

```bash
docker exec "$BARU" pg_dump -U fms -Fc fms_app > $B/fms_app-gagal.dump   # untuk mencari sebab dan menyalin isian orang
```

- [ ] Alihkan reverse proxy ke web lama, matikan semua container fms-be dan fms-fe (volumenya tetap).
- [ ] Nyalakan Redis lama, lalu web, worker, simulator dan mapconv lama dari `commit-lama.txt` dan `env-lama`.
- [ ] `hitung` di database lama sama dengan `$s.lama.txt` sebelum worker lama menyala: bukti tidak ada yang menulis ke sana.
- [ ] Semua orang login ulang.

Kalau volume lama ternyata rusak: pulihkan dari `fms_app.dump`, `redis.tgz` dan `site-maps.tgz` seperti di langkah 1.

## Langkah 7: sesudahnya

- [ ] Hari yang sama: backup terjadwal diarahkan ke database dan volume baru. Dump `fms_app` baru butuh cara pulih TimescaleDB
  (`timescaledb_pre_restore()` dan `timescaledb_post_restore()`); uji sekali di mesin lain.
- [ ] Hari ke-2 dan ke-7: ulangi cek `live`, memori, disk.
- [ ] Database, volume dan image lama disimpan minimal 2 minggu. Dihapus cuma sesudah Abel menulis setuju.

## Risiko

| Risiko | Penjaga |
| --- | --- |
| Migrasi gagal di tengah (alert kembar, batas 30 menit) | cek 2b, gladi, dan selalu di salinan |
| Alert kembar terhapus permanen | angkanya diketahui dari 2b, dump lama disimpan |
| Ritase dan BBM terhitung dua kali | `sim:clock` ikut lewat salinan Redis, cek di langkah 5 |
| Dua worker menulis bersamaan | stack lama dimatikan dulu, Redis dan database terpisah |
| Isian orang hilang waktu balik | batas 4 jam, `fms_app-gagal.dump` |
| Api dan mapconv (dua-duanya uid 1000) tidak bisa menulis ke folder peta hasil salinan | cek upload peta kecil di gladi, sebelum hari pindah |

## Yang harus diputuskan Abel

1. Server mana yang pindah duluan. Saran: server uji dulu, server yang dipakai orang sesudah itu.
2. WBN di server yang masih satu database: dipindah atau dibuat baru dari fixture.
3. Jam dan lama aplikasi boleh mati, sesudah angka gladi ada.
