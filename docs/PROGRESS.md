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

Fase 2 (hanya dua modul baru di `go.mod` sejak Fase 1, sisanya tidak berubah):

- `github.com/riverqueue/river` dan `river/riverdriver/riverpgxv5` (v0.51.2, **MPL-2.0**, bukan MIT seperti tertulis di rencana): antrean job di Postgres, sesuai DESIGN bagian 8. MPL-2.0 copyleft per file: aman dipakai sebagai dependensi tanpa diubah, hanya file River yang kita ubah yang harus dibuka. River masih v0.x (belum 1.0), jadi versinya dikunci persis. Ikut masuk sebagai indirect: `river/riverdriver`, `river/rivershared`, `river/rivertype` (semua v0.51.2, repo dan lisensi sama). Dipakai di `internal/migrate` (tabel River dibuat oleh `migrate up`). Worker job menyusul di Fase 3 (Task 2 Fase 2).
- `github.com/jackc/puddle/v2` (v2.2.3, MIT, Fase 3): sudah ikut sebagai indirect lewat pgx, sekarang direct karena `dbwriter.IsTransient` memeriksa `puddle.ErrClosedPool`. Tidak ada modul baru.
- `golang.org/x/crypto` (v0.59.0, BSD-3): `bcrypt` untuk akun developer di `fmsctl seed` (cost sama dengan `bcryptjs` lama). Auth di Fase 4 juga akan memakainya (Task 5 Fase 2).
- `golang.org/x/sync` (v0.25.0, BSD-3): `singleflight` di `internal/sitestate`, supaya banyak request yang bersamaan memicu satu pemuatan jadwal shift. Sudah ada sebagai indirect, sekarang direct (Fase 4 Task 3).
- Tidak ada library untuk turf, point-in-polygon, robust-predicates, atau graf: semuanya ditulis tangan sebagai port (turf 7.4, point-in-polygon-hao 1.2.4, robust-predicates 3.0.3) karena tiap port di bawah beberapa ratus baris dan harus sama sampai bit dengan versi JS yang dikunci. Alat bantu baru di luar `go.mod`: sqlc v1.31.1 (`tools/go.mod`), Node v24.22.1 dan `tsx` dari repo lama (hanya untuk dua script `tools/seeddump` dan `tools/vectors`).

## Catatan sesi

- 5 Des 2026: **Fase 4 berjalan** (cabang `feat/phase-4`). Task 1, 2, 2P, 3, 4, 5, 7a, 7b, 7c dan 13a sudah digabung ke `feat/phase-4`:
  - Task 1, stack parity: web lama :3291, api baru :3292, Redis :6393 dan :6394, dua database parity, slot tes (`make test-env N=<n>`).
  - Task 2, harness v2: format case `steps`, `sse`, `setup_sql`, `redis_setup`, `redis_keys`, `tables`, role tablet; allow `source` dan `channel`; tangkap efek samping dan efek yang masuk terlambat; laporan per handler dan `--gate`; `make parity` memakai empat flag db dan Redis; `parity/handlers.yaml` (150 handler) dari `tools/parity/handlers.sh`.
  - Task 2P, port murni dengan vektor: `internal/access`, plus `assignment_kind`, `p2h` dan `fit` di `internal/mining`.
  - Task 3, lapisan request: `internal/sitestate`, `internal/siteclock`, `redisx.Race`, kode error custom di `apperr`, `realtime.PublishOps`, jadwal shift pindah ke `sitectx.ShiftSchedule`, aturan urutan di `cmd/api/routes.go`, `make seed-if-empty`. D-P4-5 mengembalikan `Accept-Language`, hanya untuk request Bearer (cookie `fms_lang` tetap menang).
  - Task 4, sesi dan auth: tabel `auth_session` (migrasi `20261205000000_fmsbe_auth_session`), `internal/auth` (`Store`, cookie dan Bearer, `RequireUser`, `RequireAccess`, `RequireTablet`, `AccessCache`), `httpx.BearerToken`. `COOKIE_SECURE` hanya `true` atau `false` (nilai lain: config gagal). Snapshot replay melewati `auth_session` (`otherTables`), `tools/parity/stack.sh` mengosongkannya di database baru.
  - Task 5, hub SSE: `internal/sse` (`Hub`, `Serve`, `Stream`, `NewTabletUnits`), belum dipasang di `cmd/api`.
  - Task 7a, bahan bersama tablet: `internal/unitops` (plus `unitops/redisrec`), `dispatch.APIService`, dan ekspor `opsession` untuk api (`OpenSessions`, `FillMissingHmEnd`, `LoginAt`, `UnitKind`, `ParseTabletSeen`).
  - Task 7b, irisan tablet: `internal/breakdown` (sisi api), `internal/chat`, `internal/master`, `internal/material`. Aturan depguard `dbgen-only-repository` jadi `!**/*repository.go`. `getBreakdown` ditulis pgx tangan karena sqlc tidak bisa mengetik nullability PostGIS, range dan sub-select. `tools/sitedata/sync.sh` ikut menyalin `breakdown-categories.json`.
  - Task 7c, bacaan tablet: `internal/road` (`GET /api/tablet/roads`, `Cache-Control: no-store`), `internal/geofence` (`GET /api/tablet/geofences`, termasuk yang nonaktif), `internal/operator` (`Photo`, `WritePhoto`; rutenya dipasang Task 8). Road dan geofence terpasang di `cmd/api/routes.go` di bawah `auth.RequireTablet`; helper tes `internal/auth/authtest`. Query `RoadSigns` beda bentuk dari teks lama (tanpa cast `int` pada `speed_limit_kmh`, `lon` dan `lat` di-cast `float8`, bearing NULL dikirim sebagai `no_bearing` plus nilai karena sqlc tidak bisa menandai CASE dengan NULL sebagai nullable); tidak ada nilai yang berubah.
  - Task 13a, case parity (ditulis lawan backend lama saja): 226 case di `parity/cases/{auth,tablet,stream}`. `tools/parity/handlers.mjs` memakai daftar publik proxy lama (`PROXY_PUBLIC`), jadi `POST /api/auth/logout` sekarang `session: true` di `parity/handlers.yaml`. `parity/roles.yaml` dapat `tablet-e` sampai `tablet-m`, `tablet-closed`, `deactivated`, `role-changed`. `parity/tables.yaml` mengabaikan `app_user.created_at`. Validasi: web lama lawan kontainer web lama kedua (database dan Redis sendiri), bukan lawan dirinya sendiri di database yang sama (terhitung dua kali). Satu run penuh 5 sampai 7 menit. Hasil: 226 case, 0 beda, gate lulus untuk 24 handler, dua kali jalan dari `make parity-reset` yang segar.
  - Tes: tiap task dites oleh implementernya di slot tes sendiri dan sudah direview. Gate penuh di Task 13b.
  - Docs: `CLAUDE.md`, `README.md`, `docs/DESIGN.md`, `docs/PLAN.md`, `docs/TODO.md`, `parity/README.md`, `tools/parity/README.md`, `parity/roles.yaml` dan `parity/tables.yaml` disesuaikan dengan Task 1 sampai 5, 7c dan 13a.

- 4 Des 2026: **perbaikan review akhir Fase 3** (cabang `fix/p3-final` dari `feat/phase-3`). Harness replay tidak lagi menghapus Redis dev saat seed (`REDIS_URL` kosong untuk `fmsctl`) dan mengunci setelan worker sisi baru ke bawaan; query `sitectx` di bawah batas waktu 10 detik; `make replay-golden` menolak `GOLDEN` di luar `testdata/replay/golden/`; ganti profil site yang terputus SIGTERM ditulis `error` (bukan `running`) dan tidak seed kalau kunci hilang; `LoaderRef` tanpa escape HTML; payload `-0` jadi `0` di `worker:state`. Rollup dan retensi dipindah ke goroutine sendiri di jam dinding, diukur dulu di database dev (fixture bka 30 hari plus 2.764.800 baris telemetri sintetis, 40 unit tiap 5 detik, 4 hari):

  | Kerja | Waktu |
  | --- | --- |
  | KPI (`kpi.Compute`, 3 kali) | 0,46 / 0,18 / 0,21 detik, tetap di loop |
  | `RefreshStateDaily` pertama / berikutnya | 0,56 / 0,11 detik |
  | `RefreshTrailHourly` pertama (26 jam) / berikutnya | 18,6 / 0,005 detik |
  | `Retention` pertama (hapus 691.160) / per jam (hapus 28.800), termasuk `ANALYZE` | 14,6 / 10,3 detik |

  Jam manual (replay) tidak berubah, jadi replay tetap 0 beda. Docs: `README.md` (catatan deploy worker: sambungan langsung atau PgBouncer session, `restart: unless-stopped`), `.env.example`, `docs/QUESTIONS.md`, `docs/TODO.md`.
- 3 Des 2026: **Fase 3 (worker) selesai ditulis, gerbang menunggu hasil terakhir.** Cabang `feat/phase-3`, rencana `docs/superpowers/plans/2026-12-03-phase-3-worker.md`. Tidak ada pustaka baru (`go.mod` hanya memindah `puddle/v2` dari indirect ke direct). Docs: `CLAUDE.md`, `README.md`, `docs/PLAN.md`, `docs/TODO.md`, `docs/QUESTIONS.md`, `testdata/replay/README.md`.

  **Hasil replay (bukti gerbang).** Satu rekaman bka (shift DS 5 Nov, 864.019 sampel) dimasukkan ke worker lama dan worker Go, lalu `go run ./cmd/replay diff`:

  | Cek | Hasil |
  | --- | --- |
  | `make replay` bka satu shift penuh | 0 beda: 20 tabel, 8 jenis event, key Redis. Dua baris `worker-allow.yaml` (`audit_log.ts`, `dispatch_order.created_at`) tidak terpakai |
  | `make replay UNTIL=2026-11-04T23:00:00Z` (1 jam bka, penelusuran awal) | 1 beda: `worker:state` interpreter (`cycle.rules.suspect_if` hilang di Go x40, `inDump.loaderUnitId: null` hilang x7). Diperbaiki di `870b82b`, lalu shift penuh 0 beda |
  | crash replay bka penuh (`--crash-after-flush 100`) lawan jalan biasa Go | 26.844 beda posisi, semuanya beda yang sudah didokumentasikan (rincian di bawah), tidak ada yang tak terduga |
  | `go test -count=1 ./internal/interp/` (`TestReplayBka` 864.019 sampel, `TestReplayWbn` 1.087.347 sampel, `TestSimCheck`) | 0 beda, 0 sampel tidak sama byte; angka sim-check sama dengan `check.ts` lama (bka: F1 148 rit, 5.911,9 payload; F2 186; F4 87; F3 68; overspeed 0, idle 8) |
  | wbn replay 2 jam (`wbn-2026-11-05-DS-2h`) | 0 beda: 20 tabel, 6 jenis event, key Redis (120 tick, 2.280 chunk, 1.087.937 entri, 7.465 event per sisi). Sisi lama 7.247 dtk (sekitar 45 sampai 135 dtk per tick), sisi Go 1.334 dtk. Dua jalan sebelumnya putus karena koneksi Postgres/Redis Docker hilang, bukan worker lama mati; harness sekarang menyebut tunggu mana yang gagal, status worker, dan sinyal/exit node |
  | CI `worker-replay` dan `make check` di PR | lulus di lokal 5 Des: golden `testdata/replay/golden/bka-2026-11-05-DS` (4,5 MB) dari `make replay-golden`, sisi Go 2 jam lawan golden 0 diff (20 tabel, 8 jenis event), `make check` lulus (govulncheck bersih); CI GitHub belum jalan karena belum di-push |

  Beda crash replay yang sudah dikenal (analisis lengkap: 20 tabel dibandingkan sebagai himpunan tanpa kolom `id`, event per jenis): `fuel_hourly` 40 baris dihitung dua kali (upsert tambah, sama seperti worker lama) yang ikut mengubah `fuelUsedL` dan `fuelRatio` di sekitar 4.116 event `kpi`; `id` bergeser (`geofence_event` +3, `unit_state_log` +1) karena `ON CONFLICT` memakai nomor urut tanpa menambah baris; 1 event `kpi` dan 1 `cmd:sim shift_schedule` ekstra saat start ulang; 361 event `units` beda sedikit (di bawah 6e-6 derajat) karena cache delta UI mulai kosong (worker lama sama). Baris `cycle`, `alert`, `overspeed_event`, `refuel_event` dan tabel lain identik. Alert ganda tanpa kunci dedupe tidak terpicu di titik crash ini (Q-P3-4 tetap berlaku).

  **Keputusan River.** River tidak dipakai di Fase 3. Semua timer lama (posisi 1 detik, offline 5 detik, sesi 1 menit, dispatch 10 detik, KPI 10 detik, rollup 5 menit, retensi 1 jam) membaca state di memori proses, sehingga tidak ada yang bisa jadi job River tanpa mengubah perilaku (job River jalan di proses lain atau di antrean, tanpa akses ke state itu). Jadi tetap timer biasa lewat `Clock`. River tetap dipakai untuk migrasinya saja (Fase 2).

  **Laporan per task (1 sampai 19).** Semuanya lulus review (opus, atau sonnet untuk putaran perbaikan kecil) sebelum digabung ke `feat/phase-3`. `make check` hijau (lint 0 issue, `fma-check`, tes `-race`, govulncheck bersih) di `872adb5`. Tes database dijalankan `-p 1` karena Postgres bersama.

  Gelombang 1:
  - Task 1, `jsjson` dan `realtime` (`96db2f1..525bc84`): encoder JSON yang sama persis dengan `JSON.stringify` (`Num`, `Time`, `Object` dengan urutan key JS), nama channel dan key Redis, `Publish`. 1 putaran perbaikan: `jsjson.CheckType` menolak `float64`, `time.Time`, `map`. Tes: 67 lulus; vector `jsjson` 35 case, `channels` 22 case.
  - Task 2, perekam (`25b2ea1`): `tools/replay/record.sh` dan `record.ts` merekam satu shift dari `git archive dev` (seed 42, Node 24.22.1). bka penuh 864.019 sampel, wbn 2 jam 1.087.347 sampel; tabel `check.ts` sama baris demi baris. Tiga file di atas 25 MB masuk `.gitignore` plus `.sha256`; release GitHub belum dibuat.
  - Task 3, `detect` (`62621aa`): overspeed, idle, ritase. Vector `detectors` 1.234 case (11,5 MB), bandingan bit demi bit. Waktu pecahan ms di `CycleRecord` disimpan `float64`.
  - Task 4, tambahan `mining` (`d80ddf3..fb7e76e`): kelas unit, penugasan, aturan material. Vector `mining-worker` 577 case.
  - Task 5, `siteconfig` (`aa07639`): `site.json` dan `units.json` bka dan wbn ter-embed, `MergeRules` dan `MergeTargets` memvalidasi seperti zod. Vector `siteconfig` 258 case; `tools/sitedata/sync.sh`.
  - Task 6, baca pesan (`48ac340`): telemetri, event ops, perintah worker seperti zod (key persis, panjang catatan dihitung per code point). Vector `messages` 964 case.
  - Task 7, `dbwriter` (`70f8b06`, `4b5fd02`): antrean job berurutan, batch telemetri 2.000 baris, fuel dijumlah per jam. 1 putaran perbaikan: tiap job dalam transaksi dengan `statement_timeout` 25 dtk (tidak ada penjumlahan BBM ganda saat coba ulang), 25006 dan 57014 dianggap sementara. Tes: 13 lulus.
  - Task 8, `statelog` dan `rollup` (`88f53c2`): ganti status unit, `unit_state_daily`, `trail_hourly`, retensi. `unit_state_daily` hasil Go sama persis dengan fixture TS (8.672 baris). Tes: 6 + 4 lulus.

  Gelombang 2:
  - Task 9, `interp` (`e64f4bf..67b8c66`): interpreter telemetri. Vector `interpreter` 22 case (22,7 MB); replay bka 864.019 dan wbn 1.087.347 sampel, 0 beda; `TestSimCheck` cocok dengan `check.ts`. Di `-race` bka hanya 150.000 sampel pertama.
  - Task 10, `alert` dan `breakdown` (`e64f4bf..023f55d`): tulis alert dan breakdown. `ResolveOpen` dan `ResolveByRef` mengikuti TS (satu tipe, `refId` angka). Tes: 9 + 5 lulus.
  - Task 11, `opsession` (`e64f4bf..6dd60b2`): sesi operator simulasi dan sesi tablet yang kedaluwarsa. Tes: 31 lulus (port `sessions.test.ts`).
  - Task 12, `sitectx` (`e64f4bf..8f024a7`, 1 putaran perbaikan): muat konteks site dengan reload di tempat; `ActiveProfile` env dulu lalu database (brief salah, TS benar); `localeCompare` ICU untuk ASCII ditulis tangan.
  - Task 13, harness `cmd/replay` (`e64f4bf..9d2238a`, 1 putaran perbaikan): jam terkendali (`oldclock.ts`), feeder, capture, snapshot, diff, penjaga host dan port. Smoke: dua kali 1 jam sisi lama = 0 beda atas 19 tabel; kontrol negatif 207.588 beda. Tes: 11 lulus.

  Gelombang 3:
  - Task 14, `kpi` (`4c31932..3488e52`): KPI shift live; `Computer` menggantikan variabel global TS. Tes: 7 lulus.
  - Task 15, `dispatch` (`4c31932..4c65352`, lalu `8f137a3` dan `afd89f0`): pelacakan order dan saran rebalance. Ditambah `dbwriter.Defer` (publish sesudah commit) dan vector `dispatch` yang mengunci byte event saran dari TS. Tes: 13 lulus.
  - Task 16, inti `worker` (`8abffee..d9ba0e1`): processor, telemetri, zona, siklus, overspeed, offline, BBM, `worker:state`. Tes: port `processor`, `processor-materials`, `processor-shift`, `live-delta`, `ops-dedupe` (kecuali kasus yang butuh isi event ops, dipindah ke Task 17).
  - Task 17, event ops (`d9ba0e1..c83d413`): 10 jenis event ops (status, breakdown, BBM, order, sesi, cuaca). Tes: 18 subtes `TestOpsWithBka` plus semua kasus yang ditunda Task 16.

  Gelombang 4 dan gerbang:
  - Task 18, runtime dan `cmd/worker` (`d9ba0e1..9253ebf`, 1 putaran perbaikan; gabung `872adb5`): loop stream (`XREADGROUP`, pending dulu), timer, jam wall dan manual, kunci advisory Postgres, ganti profil site di proses sendiri, `seed.ClearRedis`, config baru (`TELEMETRY_RETENTION_DAYS`, `TELEMETRY_SAVE_INTERVAL_S`, `WORKER_CONSUMER`, `WORKER_LOCK_RETRY`), `make worker`, `make dev` ikut menjalankan worker, `/app/worker` di image. Perbaikan: kunci hilang tidak boleh menulis atau ACK, shutdown aman, KPI sesudah batch live. Smoke 2 menit dengan simulator: 40 unit, 0 error. Tes: `TestLockLostNoWrites`, `TestPendingReplayAfterCrash`, `TestFlushRetryNoAck`, `TestStandbyTakeover`, dan lainnya lulus.
  - Task 19, gerbang replay (`870b82b`, `b2677ac`): perbaikan `worker:state` (`suspect_if`, `loaderUnitId` tiga keadaan: tidak ada, null, id), mode `--crash-after-flush`, job CI `worker-replay`, diff membaca `.gz`, `make replay-golden`. Hasilnya di tabel di atas. Golden (`testdata/replay/golden/bka-2026-11-05-DS`) harus di-commit sebelum push pertama, kalau tidak job `worker-replay` merah.

- 3 Des 2026: **Fase 3 gelombang 1 selesai** (8 tugas, semua lulus review, digabung ke `feat/phase-3`). Paket baru: `jsjson` (JSON sama persis dengan `JSON.stringify`), `realtime` (nama channel dan key Redis), `detect` (overspeed, idle, ritase; vector `detectors`), `dbwriter` (antrean job berurutan; tiap job dalam transaksi dengan `statement_timeout` 25 dtk di bawah batas klien 30 dtk), `statelog`, `rollup` (`unit_state_daily`, `trail_hourly`, retensi). Perekam shift `tools/replay/record.sh`: bka stream (17,6 MB) masuk git, 3 file lain di atas 25 MB di `.gitignore` dengan `.sha256`. Vector sekarang 14 modul (baru: `channels`, `jsjson`, `detectors`). Belum: interpreter, `prepareRoads`, loop worker (gelombang 2 sampai 4). Docs: `CLAUDE.md`, `README.md`, `testdata/replay/README.md`, `docs/TODO.md`, `docs/QUESTIONS.md`.
- 3 Des 2026: **Fase 3 (worker) sedang jalan**, cabang `feat/phase-3`. Sudah selesai, semuanya lulus lewat vector dari kode TypeScript lama:
  - Aturan worker `mining` (`StatusAfterRepair`, `ArrivedAt`, aturan material, kelas unit): 577 vector (`mining-worker`).
  - `siteconfig` (baca `site.json` dan `units.json` untuk bka dan wbn): 258 vector, plus `tools/sitedata/sync.sh` untuk menyalin data site dari repo lama (`--check` hanya membandingkan).
  - Baca pesan realtime (telemetri, event ops, perintah worker, gaya zod): 964 vector (`messages`).
  - `go.mod` tidak berubah, tidak ada pustaka baru.
  - Yang belum saat itu: interpreter, detektor, dan `prepareRoads` (detektor menyusul di gelombang 1, lihat catatan di atas).
  - Catatan: tes database di `make check` sempat tidak stabil selama 8 agen memakai satu Postgres yang sama.
  - Docs: `CLAUDE.md`, `README.md`, `docs/PLAN.md`, `docs/TODO.md` disesuaikan.
- 3 Des 2026: perbaikan review akhir Fase 2 selesai (cabang `feat/phase-2`). Perubahan yang terlihat: `seed.Load` kini membaca header `shift` (`none` tidak menggeser tanggal) dan header fixture wbn diubah ke `shift=days` (satu baris beda, isi lain sama persis; `seeddump.sh` menulis `days` untuk dua profil); `fmsctl seed` menolak host selain `127.0.0.1`, `localhost`, `::1`, `db` tanpa `--yes` dan menolak fixture yang profil headernya beda; `migrate.Up` tidak lagi macet saat `pool_max_conns=1` (pool River minimal 2); `Schedule.StatusAt` dan `Trim` tidak panic di jadwal kosong; `shift.Info` punya `MarshalJSON` gaya JS; `RoadNode` jadi alias `NodeInput`, `AreaFeature.Type` bertipe `GeofenceType`; `make fma-check` (ikut `make check` dan CI) menggantikan cek FMA manual per paket; tes baru memastikan tiap file vector terdaftar. Docs (`CLAUDE.md`, `README.md`, `docs/TODO.md`) disesuaikan. `make check` hijau di MacBook arm64.
- 3 Des 2026: **Fase 2 selesai, menunggu review akhir.** Gerbang (cabang `feat/phase-2`, commit kode terakhir `1f25e93`). Perintah dijalankan di MacBook arm64 dengan `.env` dari `.env.example`:

```text
$ make check
bin/golangci-lint run ./...        -> 0 issues.
go test -race ./...                -> semua paket ok
govulncheck ./...                  -> No vulnerabilities found.
(gen-check dan fmt-check juga hijau)

$ go test -race -count=1 -json ./...   (TEST_* diisi, jadi tes database tidak dilewati)
exit 0, 31.135 tes dan subtes lulus, 0 gagal, 0 dilewati
```

  Jumlah tes lulus per paket (parent dan subtes dihitung): `internal/geo` 16.589, `internal/shift` 12.596, `internal/jsmath` 855, `internal/format` 490, `internal/mining` 425, `internal/platform/httpx` 78, `internal/parity` 34, `internal/migrate` 14, `internal/platform/config` 9, `internal/platform/pgnum` 9, `internal/seed` 8, `internal/testvec` 6, `internal/apperr` 5, `internal/health` 5, `cmd/fmsctl` 4, `cmd/api` 3, `internal/i18n` 2, lalu `internal/dbgen`, `internal/platform/redisx`, `internal/version` masing-masing 1.

  Jumlah case vector per file di `testdata/vectors/` (dihitung dengan `jq '.cases | length'`; totalnya 30.833, semuanya lulus):

| File | Case | Ukuran |
| --- | --- | --- |
| `geo.json` | 13.679 | 5,7 MB |
| `shift-rules.json` | 8.200 | 4,7 MB |
| `shift.json` | 4.367 | 1,9 MB |
| `graph.json` | 1.636 | 3,4 MB |
| `sta-location.json` | 1.226 | 2,6 MB |
| `jsmath.json` | 849 | 150 KB |
| `mining.json` | 397 | 518 KB |
| `format.json` | 479 | 98 KB |

  Gerbang `testvec.Run`: delapan modul `jsmath, format, mining, shift, shift-rules, geo, graph, sta-location` semuanya ada dan `testdata/vectors/` berisi persis delapan file itu. Catatan: `grep 'testvec.Run(t, "'` hanya menangkap lima karena tiga paket memakai konstanta nama modul (`module = "shift"` di `shift_test.go`, `rulesModule = "shift-rules"` di `rules_test.go`, `staModule = "sta-location"` di `location_test.go`). Gerbang dua arsitektur, amd64 lewat Rosetta di MacBook arm64 (CI belum pernah jalan karena repo belum di-push):

```text
$ GOARCH=amd64 go test -count=1 ./internal/jsmath/ ./internal/format/ ./internal/mining/ ./internal/shift/ ./internal/geo/
ok  internal/jsmath   1.049s
ok  internal/format   1.490s
ok  internal/mining   0.814s
ok  internal/shift    3.439s
ok  internal/geo      5.285s
```

  `make seed` dan `make seed PROFILE=wbn` dijalankan di database sementara pada Task 5 (jumlah data sama dengan header fixture), tidak di database `fms` dan tidak diulang di Task 14. Belum dites: CI hijau di PR, review akhir Fase 2, dan rencana Fase 3 belum ditulis.
- 3 Des 2026: Task 13 selesai (STA dan penjelas lokasi). `internal/geo` dapat `turf.go` (port turf 7.4: `distance`, `length`, `nearestPointOnLine`), `sta.go` (`ChainRoad`, `StaPoints`, `ChainOffsetAt`) dan `location.go` (`NewLocator`, `Describe`, `PointAtKm`, `NearestSegment`). `format.Sta` sekarang tetap di float64 seperti JS: `STA NaN+NaN`, `STA Infinity+NaN`, `STA 1e+21+784`. `testdata/vectors/sta-location.json`: 1.226 case, 2,6 MB. Tes: `go test -count=1 -cover ./internal/geo/` ok, cakupan 96,6%. Toleransi: label, id, kode jalan, `m`, `rot` harus sama persis; hasil turf Abs 0,1 m; `startM` dan `lengthM` Rel 1e-12. Di review ketemu kompiler arm64 memakai FMA di `ToXY` dan lebar jalan (`FMSUBD`, `FMADDD`); dibungkus `float64(...)`, lalu `go build -gcflags=-S ./internal/geo/` dan grep `FMSUBD|FMADDD|FNMSUBD|FNMADDD` hasilnya 0 baris. Dites juga di amd64 (Rosetta). Beda sengaja dengan kode lama ada di `docs/TODO.md` (daftar beda yang diizinkan).
- 3 Des 2026: Task 12 selesai (graf jalan). `internal/geo/graph.go` (`RoadGraph`, `ShortestEdges`, `BuildPath`, `RouteVia`, `RouteManeuvers`, `NearestNode`) dan `roadedit.go` (`Snap*`, `SplitLineAt`, `SplitEdgeRefs`, `RepairEdgeRefs`, `CutOffBy`). Urutan Dijkstra dan pemutus seri dijaga persis seperti TS (open set berurutan, `<` ketat). `testdata/vectors/graph.json`: 1.636 case, 3,4 MB; jaringan site dan jaringan WBN (69 node, 69 edge, dibaca dengan `git show dev:`), semua pasangan node. Uji mutasi: mengganti `<` jadi `<=` di empat tempat memunculkan 6, 26, dan 4 case gagal (mutasi keempat: node yang dibuka ulang dipindah ke ujung, gagal di case `re-add keeps place`), jadi vector memang membedakan. Data asli tidak punya seri persis, makanya ditambah graf sintetis. `go test -count=1 ./internal/geo/ -run Graph` ok.
- 3 Des 2026: Task 11 selesai (aturan shift). `internal/shift/plan.go` (`PlanChange`, 9 kode error, `PlanMessages`), `session.go` (sesi tablet: jendela login awal, timeout, cek HM akhir, `WorkWindowEnd`) dan `attendance.go` (`AttendanceOf`, `TagOf`). `testdata/vectors/shift-rules.json`: 8.200 case, 4,7 MB, 0 case yang melempar error. `go test ./internal/shift/` ok; di uji mutasi `nsIsh+w > ds+dayMin` jadi `>=` puluhan case gagal.
- 3 Des 2026: Task 10 selesai (inti geo). `internal/geo`: proyeksi (`NewProjection`, `ToXY`, `ToLonLat`), `Dist`, `HeadingDeg`, titik dalam poligon (port turf 7.4, point-in-polygon-hao 1.2.4, robust-predicates 3.0.3 dengan `big.Float` presisi 106 untuk kasus nyaris sejajar), indeks geofence, `PitAt`, rambu kecepatan. `testdata/vectors/geo.json`: 13.679 case, 5,7 MB (dibuat dari 31 geofence site asli plus geometri sintetis). `go test -count=1 -cover ./internal/geo/` ok, cakupan 98,2%. Perbaikan dari review: titik NaN atau tak hingga dianggap di luar (sebelumnya `panic: NewFloat(NaN)` yang akan mematikan worker). `.gitattributes` menandai `testdata/vectors/*.json` sebagai `-diff linguist-generated=true` supaya review tidak tenggelam di file vector.
- 3 Des 2026: Task 9 selesai (kalender shift). `internal/shift/shift.go`: jadwal berversi (`Calendar.At`, `ByDate`, `ProductionDay`, `ProductionDaysBetween`, `Between`), semua waktu masuk dipotong ke milidetik seperti `Date` JS. `testdata/vectors/shift.json`: 4.367 case (1,9 MB, 36 case melempar). Perbaikan dari review: `"06:30:00"` dibaca sebagai 06:30 (sebelumnya jatuh ke 06:00), `Between` berhenti kalau shift kosong (kode lama berputar selamanya), `NewCalendar` menolak zona waktu nil. `go test -race ./internal/shift/` ok 6,9 dtk.
- 3 Des 2026: Task 8 selesai (mining). `internal/mining`: model waktu, BBM, overspeed, cuaca, match factor, keandalan unit, rumus laporan, saran rebalance. `testdata/vectors/mining.json`: 397 case, 518 KB. Semua angka dibandingkan persis (tidak ada toleransi). Tidak dipindah (tidak ada pemanggil di server): `timeBucket`, `classifyMatchFactor`, `standardDeviationPct`, `burnedLph`, `isTamperSuspect`. `go test -count=1 ./internal/mining/` ok.
- 3 Des 2026: perbaikan pembulatan `jsmath`. Di arm64 kompiler menggabungkan `a*b - floor(...)` jadi satu instruksi FMA, sehingga `Round(5.05*10)` jatuh ke 50 padahal JS menghasilkan 51. Tes lama gagal 11 dari 312 case baru (contoh: `5.05*10` dapat 50 harusnya 51; `2.675*100` dapat 267 harusnya 268; `1.45*10` dapat 14 harusnya 15). `Round` sekarang mulai dengan `x = float64(x)` (penghalang pembulatan, aturan Go: konversi eksplisit mencegah penggabungan), dan vector `roundProduct` ditambah. `jsmath.json` jadi 849 case. Dites `go test -race -count=1 ./internal/jsmath/ ./internal/format/` ok.
- 3 Des 2026: Task 7 selesai (format). `internal/format`: `Number`, `Speed`, `Km`, `Distance`, `Sta`, `HmInput`, `Time`, `Date`, `TZLabel`, `LocalUnit`. `testdata/vectors/format.json`: 479 case, 98 KB (id dan en, empat zona). Temuan: bulan September di `en-GB` dicetak `Sept` oleh ICU 78.3. Aturan baru yang ditulis ke `CLAUDE.md`: setiap perkalian yang dijumlah atau dibulatkan dibungkus `float64(...)` (kegagalan pertama: `fmtKm 5.05` dapat `KM 5,0`, harusnya `KM 5,1`).
- 3 Des 2026: Task 6 selesai (alat vector). `tools/vectors/run.sh <repo-lama> <modul> [ref=dev]` menjalankan `tools/vectors/export.ts` dengan Node v24.22.1 (ICU 78.3) dan `tsx` dari repo lama, menulis `testdata/vectors/<modul>.json`. Penjaga: menolak kalau `packages/domain`, `packages/shared`, `pnpm-lock.yaml`, `data/master` atau `data/site` di repo lama beda dengan `dev` (termasuk file untracked), dan kalau Node bukan v24. `internal/testvec` (`Run`, `Num`, `Exact`, `Rel`, `Abs`, `Throws`, `Decode`) membandingkan hasil; `Rel` dan `Abs` lulus kalau bit sama, kalau tidak keduanya harus terbatas dan dalam toleransi. `internal/jsmath`: `Round`, `ToFixed` (rasional tepat lewat `math/big`), `Hypot` (algoritma V8). `.golangci.yml` ditambah aturan `depguard` `domain-pure`: paket `jsmath, format, mining, shift, geo` tidak boleh impor platform, database, HTTP. Uji mutasi: `math.Hypot` biasa gagal 17 dari 500 pasangan acak (beda 1 ulp). `jsmath.json` saat itu 537 case.
- 3 Des 2026: Task 5 selesai (loader seed). `fmsctl seed [--profile bka|wbn] [--dir db/fixtures] [--now RFC3339] [--if-empty] [--yes]`. Satu transaksi: `TRUNCATE` semua tabel header plus `telemetry`, muat tiap blok `COPY` ke tabel sementara, geser semua timestamp dan tanggal kelipatan hari penuh dari jangkar fixture ke hari ini, lalu isi tabel asli (`session_replication_role = replica`, butuh superuser). Header fixture divalidasi ketat (tabel `spatial_ref_sys`, `schema_migrations`, `telemetry`, `river_*` ditolak). Akun developer dibuat dari `DEVELOPER_PASSWORD` (bcrypt cost 10, sama dengan `bcryptjs` lama di `dev`; rencana sempat menulis 12, tapi parity menang) kalau diisi dan valid, kalau tidak dilewati dengan pesan. Hasil: bka 8,0 dtk, wbn 5,1 dtk; jumlah data yang dimuat sama dengan header (loader gagal kalau beda). `make setup` memanggil `seed --if-empty` (aman diulang, hanya mengisi database kosong); `make seed` dan `make reset` mengisi ulang. Dockerfile menyalin `/app/db/fixtures` dan `WORKDIR /app`. Perbaikan dari review: `make setup` sebelumnya mengisi ulang tiap dijalankan (kritis), sekarang `--if-empty`. Contoh keluaran di database sementara `fms_seedrun_t5`:

```text
$ make seed PROFILE=wbn
Profil site: wbn
Data dimuat: alert=87 ... unit=302 unit_roster=604 unit_state_daily=36695 unit_state_log=55884 weather_log=0
Seed selesai dalam 5.1 dtk
```

- 3 Des 2026: Task 4 selesai (fixture seed). `tools/seeddump/seeddump.sh <repo-lama> <bka|wbn> [ref=dev]` menjalankan seed TypeScript lama di database sementara `fms_seeddump_<profil>` (env bersih, tanpa Redis, tanpa `.env`, menolak kalau terlihat port 5433 atau 6380), lalu `pg_dump` ke `db/fixtures/<profil>.sql.gz` dengan header: `anchor`, `shift`, `source`, `tables`, `rows`. Diambil dari `dev@f185bc0d76ac`. bka 4.596.739 byte (4,4 MB), wbn 4.456.142 byte (4,2 MB), 47 tabel masing-masing, dikomit langsung (di bawah batas 25 MB). SHA-256: bka `7690b4246127f9a9a16dc08f7dc7debcbe54b77b5448f1e3e5ff079b2c7c86a5`, wbn `62f9bb790d4ad04016ea22c2eb4998c29395d527590f86dddda1ed7e71e29cd3` (header `shift=days`, satu baris beda dari dump asli yang `shift=none`; isi lain sama persis). Isi bka: unit_state_log 158.470, cycle 30.467, fuel_hourly 25.620, operator_session 2.318. Isi wbn (Excel klien): unit 302, operator 639, unit_state_log 55.884, cycle 62.967, fuel_hourly 84.507. Dump tidak sama bit tiap dijalankan (garam bcrypt, tanggal relatif). Akun developer tidak ada di fixture (5 `app_user`).
- 3 Des 2026: Task 3 selesai (sqlc). `sqlc.yaml` (sqlc v1.31.1, mesin postgresql, skema `db/migrations`, query `db/queries`, pgx/v5, paket `dbgen` ke `internal/dbgen`) dengan override tipe: numeric ke `float64` (pointer kalau boleh null), float4 ke `pgnum.Real`, `shift_schedule.effective_from` ke `pgtype.Timestamptz` (menampung `-infinity`), date ke `pgnum.Date`, timestamptz ke `time.Time` (pointer kalau boleh null), uuid ke `uuid` stdlib, jsonb ke `json.RawMessage`. `make gen` membuat kode, `make gen-check` (`sqlc diff`, tidak bergantung git) gagal kalau kode belum di-generate, ikut `make check` dan CI. `pgnum.Real` menulis JSON `null` untuk NaN dan tak hingga, `0` untuk `-0` (Go menulis `-0`, JS menulis `0`). sqlc membaca semua 42 migrasi tanpa cadangan. Ukuran `internal/dbgen`: `models.go` 662 baris, sisanya kecil. Tes: 8 tes `pgnum` plus `TestGeneratedTypes` ok. Temuan: sqlc mencocokkan override per nullability (tiap tipe perlu entri `nullable: true`), dan `db_type` numeric harus `pg_catalog.numeric`.
- 3 Des 2026: Task 2 selesai (River). `migrate.Up` menjalankan dbmate lalu migrasi River di database yang sama (tabel `river_job`, `river_leader`, `river_queue`, `river_client`, `river_client_queue`, `river_migration` di skema `public`, versi dicatat River sendiri). Kunci advisory `pg_advisory_lock` (`FMSRIVER`) menjaga supaya empat `migrate up` bersamaan tidak berebut (sebelum itu 3 dari 4 gagal dengan `relation already exists`). `go test -race -count=3 ./internal/migrate/...` 42 lulus. `Status` masih hanya melaporkan dbmate.
- 3 Des 2026: Task 1 selesai (TimescaleDB). Migrasi `db/migrations/20261203000000_fmsbe_timescaledb.sql`: `CREATE EXTENSION timescaledb`, `telemetry` jadi hypertable (chunk 1 hari, `migrate_data => true`, `if_not_exists => true`) dengan kebijakan columnstore 7 hari. Aturan penamaan baru: migrasi fms-be memakai `*_fmsbe_*` dan dilewati `scripts/check-migrations.sh` (yang masih melaporkan `OK: 41 migrations match dev`). Sekarang 42 file migrasi. `down` menghapus kebijakan, mendekompres chunk lalu mematikan columnstore; menjadikan tabel hypertable tidak bisa dibalik. Dites di `timescaledb-ha:pg18.7-ts2.32.2`: tabel jadi hypertable, kebijakan `policy_compression` dengan `compress_after` 7 hari, baris lama tetap, `ON CONFLICT (unit_id, ts) DO NOTHING` tetap jalan di chunk yang sudah columnstore, up-down-up bersih. Belum dites: restore dump telemetri besar dengan `migrate_data => true` (hanya kasus 10 baris), dan kebijakan yang jalan sendiri di latar belakang (dikompres manual). Catatan cutover ada di `docs/TODO.md` Fase 7.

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
