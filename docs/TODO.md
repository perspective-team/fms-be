# TODO

Hal yang sengaja ditunda dari review akhir Fase 0-1 (2 Des 2026) dan dari tiap task Fase 2 (3 Des 2026). Tiap baris: tempat di kode, lalu satu kalimat kenapa dan apa. Yang sudah selesai dihapus dari sini.

## Fase 2 (data dan domain): sisa kecil

Tidak ada yang memblokir gerbang. Kerjakan di putaran hardening akhir Fase 2 atau saat pemakainya dibuat.

- [ ] `internal/mining`: aturan seri `+1e-9` di `SuggestRebalance` belum dikunci vector; pembungkus `float64(...)` defensif di `report.go:87-90` dan `matchfactor.go:66`, `:68`; tepi yang belum dites (batas atas `safetyScore`, NaN, loader null); urutan key map di `StatusSeconds` dan `OverspeedLabel`.
- [ ] `internal/format`: vector belum ada untuk `Distance` negatif, `HmInput` negatif atau NaN, `Time` dan `Date` di zona UTC. `Number` dengan desimal negatif panic (hanya 0 sampai 2 dipakai). `jsmath.ToFixed` panic di luar 0..100.
- [ ] `internal/geo`: tambah penjaga margin ambang di vector `describe` (titik tepat di batas 0,05 km, 5 m, `onRoad`, 450 m, 60 m bisa berbalik karena beda `sin`, `cos`, `atan2` Go lawan V8; belum pernah terlihat). Opsional: checksum `cum` untuk rute WBN di `graph.json` (sekarang hanya 37 rute site yang punya `cum` penuh).
- [ ] `internal/geo`: `GeofenceIndex.Load` tidak aman dipanggil bersamaan dengan pembaca; saat worker memuat ulang geofence, bangun indeks baru lalu tukar lewat `atomic.Pointer`.
- [ ] `internal/shift`: `Plan` memakai `Field ""` untuk "tidak ada field" dan `WorkWindowEnd` memberi alasan sebagai string; jadikan enum bertipe. Konstanta status kehadiran bisa diberi awalan `Attendance*` (opsional).
- [ ] `tools/seeddump/seeddump.sh`: pemeriksaan drift mengabaikan file untracked di `packages/shared` dan `packages/domain`; nama project compose bisa ditimpa `.env` (tambah `-p fms-be`); tambah `trap` untuk `INT` dan `TERM`.
- [ ] `internal/seed`: pesan kegagalan sesudah commit (akun developer, ANALYZE) belum punya tes untuk jalur ANALYZE; tiap blok `COPY` ditampung di memori (terbesar sekitar 20 MB tidak terkompresi, ada komentar `shortcut:`).
- [ ] `testdata/vectors` dan `db/fixtures`: ukuran vector 20 MB lebih (geo 5,7, shift-rules 4,7, graph 3,4, sta-location 2,6, shift 1,9). Kalau repo terasa berat, potong varian `±1e-9` lon di `geo.json` dan sapuan sesi 20 menit di `shift-rules.json`. Tanyakan Abel dulu.
- [ ] Q-P2-4: bit-sama lewat `cos` dan `atan2` (port fdlibm) hanya dikerjakan kalau satu vector membalik keluaran diskret (label, kode, status).
- [ ] Setelah `feat/wbn-adt-exc-only` di-merge ke `dev`, buat ulang fixture dengan `tools/seeddump/seeddump.sh <repo-lama> wbn` (Q-P2-3). Satu perintah, hasil fixture dan `rows` berubah.

- [ ] `internal/migrate/migratetest/migratetest.go:24` (`FreshDB`): jadikan `testenv` bersama, dengan template database yang sudah termigrasi lalu `CREATE DATABASE ... TEMPLATE`, supaya tiap tes cepat dan terisolasi.
- [ ] `internal/platform/testenv/testenv.go:37` (`Redis`): beri prefix key per tes, karena sekarang semua tes berbagi Redis DB 15 dan bisa saling ganggu kalau jalan paralel.
- [ ] `internal/migrate/migrate_test.go`: sapu database sisa `fms_mig_*` yang tertinggal kalau tes mati di tengah.
- [ ] `parity/README.md` dan `cmd/parity`: jalankan parity ke satu instance backend lama khusus tes, bukan ke demo, karena login dan percobaan salah menambah baris di log aktivitas demo.
- [ ] `internal/migrate/migrate_test.go:72`: `t.Cleanup` dipanggil dari goroutine accept; pindahkan supaya cleanup hanya jalan dari goroutine tes.

## Fase 3 (worker dan detektor)

- [ ] `fmsctl seed`: bersihkan state live di Redis (posisi terakhir, antrean, key turunan) sesudah seed. Nama key sudah ada di `internal/realtime/channels.go` (`KeyLivePattern`); tinggal dipanggil dari `fmsctl seed` (Task 18). Sekarang seed hanya menyentuh Postgres, jadi worker bisa memegang state Redis lama yang tidak cocok dengan data baru.
- [ ] Masih terbuka: `cmd/worker` dan loop runtime (Task 18), gerbang replay (Task 19). Sudah: detektor (`detect`), writer (`dbwriter`, `statelog`, `rollup`), interpreter (`interp`, vector `interpreter`), `alert`, `breakdown`, `opsession`, `sitectx`, `kpi`, `dispatch`, inti `worker` (processor, telemetri, event ops), harness `cmd/replay`.
- [ ] Bandingan teks yang hanya tepat untuk ASCII (ada komentar `shortcut:`): `internal/worker/sitectx/sitectx.go` (kode material) dan `internal/dispatch/worker.go` (dua tempat). Ganti ke `x/text/collate` kalau ada kode non-ASCII.
- [ ] `testdata/vectors/interpreter.json` 23,8 MB: masuk hitungan butir ukuran vector di atas.
- [ ] Publikasikan 3 rekaman replay di atas 25 MB sebagai aset GitHub release `replay-2026-12-03` (repo belum di-push, release belum ada). Salinannya ada di `testdata/replay/` checkout utama di laptop Abel; cek lewat `.sha256`.
- [ ] Rekam satu shift penuh wbn (sekarang hanya 2 jam, `wbn-2026-11-05-DS-2h`) sebelum PoC.
- [ ] `tools/replay/record.sh`: folder kerja sementara (sekitar 1 GB per rekaman) tidak dihapus, tambah `trap`. `.sha256` menghitung byte gzip, jadi gzip Apple dan GNU bisa beda hasil; catat di README atau hitung juga hash isi mentah.
- [ ] `internal/dbwriter`: antrean tumbuh tanpa batas saat database mati; loop worker (Task 18) harus berhenti membaca stream selama `Flush` gagal. Satu job berisi beberapa statement masih bisa lewat 30 dtk total, lalu klien membatalkan dan koneksi dibuang (rollback).
- [ ] `internal/rollup`: pemanggil harus mencegah dua rollup jalan bersamaan (flag `rolling` lama). `StateDailyBounds` mengembalikan `interface{}`; tambah cast `::timestamptz` supaya sqlc memberi tipe.
- [ ] `internal/detect`: tipe `worker:state` sudah lewat `jsjson` (NaN dan Inf jadi `null`); pastikan penulis di Task 18 memakai `jsjson.Marshal`. Waktu pecahan ms di `CycleRecord` dipotong `int64(x)` seperti `Date` JS saat ditulis ke DB.
- [ ] Parity replay worker: pakai `--now` yang sama di kedua sisi saat seed, karena seed menggeser semua tanggal ke hari ini (database lama yang di-seed hari lain beda tanggalnya).

### Daftar beda sengaja yang harus masuk allowlist parity

Di kasus ini kode lama melempar error atau berputar selamanya, Go mengembalikan nilai aman supaya worker tidak mati. Semuanya tidak terjangkau dengan data asli (JSON dan PostGIS tidak membawa NaN, LineString PostGIS punya minimal 2 titik). Tiap baris perlu catatan alasan di `parity/allow.yaml` (API) atau `parity/worker-allow.yaml` (replay worker) kalau harness nanti menyentuhnya:

- [ ] `geo.Describe` dengan koordinat NaN: label `Lokasi tidak dikenal` saja (lama: `coordinates must contain numbers`).
- [ ] `geo.StaPoints` dengan `step <= 0` atau NaN: `nil` (lama: tidak menghasilkan apa-apa untuk 0 dan NaN, berputar selamanya untuk negatif).
- [ ] `geo.ChainRoad` dengan id segmen ganda: berhenti (lama: `TypeError`, `left[0]` undefined).
- [ ] `geo.NearestSegment` dengan NaN: segmen pertama dengan jarak `+Inf` (lama: lempar error).
- [ ] `pointAt` dan `probeAlong` dengan geometri kosong (nol titik): titik NaN atau jalur keluar dibuang (lama: `TypeError`).
- [ ] `projectOnto` pada edge kosong: menempel ke titik asal (lama: lempar error).
- [ ] `geo.BooleanPointInPolygon` dan `PitAt` dengan titik tidak terbatas (NaN, Inf): di luar (turf juga false, tapi `big.Float` akan panic kalau tidak dijaga). Anggota `bbox` di level geometri GeoJSON diabaikan (turf menghormatinya), cincin kosong dilewati (hao melempar).
- [ ] `dbwriter.IsTransient`: kode 25006 (read-only saat failover) dan 57014 (dibatalkan `statement_timeout` kita sendiri) dianggap sementara dan dicoba ulang. Kode lama hanya 08, 40001, 40P01, 53, 57P. Hanya terlihat saat database bermasalah (B-2).
- [ ] `geo.ParsePolygonal` menolak tipe selain Polygon dan MultiPolygon dengan error (turf lama diam-diam false untuk Point). Pemanggil harus meneruskan error itu, bukan menelan.

## Fase 4 (auth, SSE, tablet)

Aturan untuk lapisan respons dan loader (dari task 3, 9, 11 Fase 2). Tiap aturan ini sudah dites di sisi domain tapi belum ada pemanggilnya:

- [ ] Lapisan respons: tag `json` pada tipe domain (`geo`, `shift`, `mining`) hanya ada untuk membaca vector tes. Respons API dan UI dibentuk lewat DTO handler dan encoder respons yang cocok dengan JS, bukan dengan meng-encode tipe domain langsung.
- [ ] Lapisan respons: waktu dikirim UTC dengan tepat 3 digit milidetik dan `Z`, seperti `toISOString` JS (`t.UTC().Format("2006-01-02T15:04:05.000Z")`). pgx mengembalikan `timestamptz` di zona lokal proses, dan `time.Time` Go menulis `RFC3339Nano` (`...T10:00:00Z`, tanpa `.000`). `shift.Info` sudah punya `MarshalJSON` yang melakukannya (dites); `shift.VersionWire` sudah berupa string; tipe lain pakai encoder respons.
- [ ] Lapisan respons: normalisasi float `-0` jadi `0` dan `NaN`/`Infinity` jadi `null` di mana-mana (Go menulis `-0` dan gagal meng-encode NaN, JS menulis `0` dan `null`). `pgnum.Real` (kolom `float4`) sudah melakukannya; kolom `numeric` dipetakan ke `float64` biasa oleh sqlc, jadi `numeric` NaN/Infinity harus di-encode sebagai `null` di sini. Float di struct domain (`mining`, `geo`) belum.
- [ ] Lapisan respons: `shift.Plan.Field` kosong (`""`) harus jadi JSON `null`, bukan string kosong.
- [ ] Lapisan respons: `-infinity` dari Postgres (misal `shift_schedule.effective_from`) dipetakan ke nilai yang dikirim endpoint lama (kemungkinan `null`; cek di backend lama). `pgnum.Date` menolak tanggal tak hingga, jadi jangan lewat `pgnum.Date`.
- [ ] Loader jadwal shift (repository): potong waktu versi (`effective_from`, `transition_start`) ke milidetik sebelum membangun `shift.Version` (Postgres punya mikrodetik, `Date` JS hanya milidetik), dan petakan `-infinity` pgx ke `shift.Origin`.
- [ ] Data tanggal di dalam JSON (misal `operator_session.p2h.at`) tidak digeser oleh `fmsctl seed`: hanya kolom `timestamp`, `timestamptz`, dan `date` yang geser. Tidak ada pembaca yang memakainya sekarang; cek lagi kalau endpoint P2H mulai membaca `p2h.at`.
- [ ] Sesudah seed, data terbaru bisa berumur sampai 24 jam (hanya kelipatan hari penuh yang digeser supaya baris tetap di shift yang sama). Kalau layar "hari ini" butuh data jam ini, putuskan: seed ulang tiap hari atau geser per jam.
- [ ] Profil `wbn` memakai tanggal asli, tapi sekarang tanggalnya digeser juga (ruling Q-P2-2); kalau parity membandingkan dengan database lama yang di-seed hari lain, pakai `--now` yang sama di dua sisi.

- Harness parity membandingkan header `Location` apa adanya. Kalau ada case yang kena redirect absolut, buang hanya origin yang sama dengan `--base` target itu dan pertahankan path + query (`internal/parity/compare.go`).

- [ ] `cmd/api/main.go:97` (shutdown): tutup hub SSE lewat `srv.RegisterOnShutdown`, karena `Shutdown` menunggu koneksi SSE yang tidak pernah selesai sampai batas waktu habis.
- [ ] Urutan error validasi: Huma mengurutkan field menurut abjad, Zod lama menurut urutan deklarasi, jadi pesan "field pertama yang salah" bisa beda kalau ada lebih dari satu field salah. Putuskan: ikuti urutan Zod atau izinkan beda lewat allow-list.
- [ ] `internal/platform/httpx/validation.go:178` (`describe`) dan `huma.go:89`: sisa celah teks validasi: jenis error yang belum diterjemahkan, "diterima undefined" untuk field wajib yang hilang, pesan khusus Zod (`.refine` dan sejenisnya), dan hanya error pertama yang dilaporkan.
- [ ] `internal/parity/case.go:49` (`tables`): bandingkan isi tabel sesudah request yang mengubah data, dibutuhkan begitu endpoint tulis diport.
- [ ] `internal/parity/report.go:62` (`WriteReport`): laporan per handler, bukan per case, supaya gerbang "150 dari 150 handler" bisa dihitung langsung.
- [ ] `parity/allow.yaml` dan `internal/parity/compare.go`: aturan allow di level body untuk B-1 (backend lama menjawab 404 HTML, `fms-be` menjawab JSON), karena sekarang aturan hanya bisa menunjuk field JSON.
- [ ] `internal/platform/httpx/middleware.go:39` (`Locale`): pilih cara Android memilih bahasa lewat request Bearer (header `Accept-Language` atau setelan akun); backend lama hanya membaca cookie `fms_lang`.
- [ ] `internal/platform/httpx/fallback.go:42`: jawaban 405 memakai kode `BAD_REQUEST` karena hanya ada 7 kode; Android harus membaca status HTTP, bukan kodenya.
- [ ] Urutan validasi: auth dan cek role sudah ditulis di aturan sebagai middleware operasi Huma (sebelum input dibaca). Pastikan itu benar-benar dipasang di handler pertama yang butuh login.

## Fase 7 (operasi)

- [ ] `internal/platform/config/config.go:22`: `SHUTDOWN_TIMEOUT` 15 detik lebih panjang dari waktu tunggu `docker stop` (10 detik), jadi di compose deploy set `stop_grace_period: 20s`.
- [ ] `Dockerfile`: tambah `HEALTHCHECK`; image distroless tidak punya shell atau curl, jadi tambah subperintah `fmsctl health` yang memanggil `/api/health`.
- [ ] `Makefile:1` dan `.github/workflows/ci.yml:64`: versi golangci-lint ditulis di dua tempat; jadikan satu sumber.
- [ ] `.github/workflows/ci.yml:103`: cek atribusi commit harus gagal kalau `git log` sendiri gagal (sekarang gagal diam-diam dianggap bersih).
- [ ] `.github/workflows/ci.yml` (job `image`): tambah provenance GHCR dan cache build.

Catatan cutover TimescaleDB (dari Task 1 Fase 2). Latih sekali di salinan data server sebelum hari H, karena yang dites baru tabel kosong dan 10 baris:

- [ ] Migrasi `20261203000000_fmsbe_timescaledb.sql` memanggil `create_hypertable(... migrate_data => true)`, yang memegang kunci `ACCESS EXCLUSIVE` di `telemetry` selama menyalin baris ke chunk: tulis dan baca (insert worker) tertahan sampai selesai. Hentikan worker atau pilih jendela waktu; lamanya naik sesuai ukuran tabel (belum diukur).
- [ ] Restore dump lama ke image `timescale/timescaledb-ha:pg18.7-ts2.32.2` (bukan Postgres biasa). Role yang menjalankan migrasi butuh hak `CREATE EXTENSION timescaledb` (superuser, atau hak untuk ekstensi trusted); dengan `IF NOT EXISTS` migrasi tidak berbuat apa-apa kalau ekstensi sudah ada.
- [ ] Begitu kebijakan columnstore aktif, job pertama memadatkan semua chunk yang lebih tua dari 7 hari sekaligus (lonjakan CPU dan disk satu kali). Dengan retensi 3 hari lama belum ada yang setua itu, jadi efeknya baru terasa kalau retensi diubah (Q-5).
- [ ] `down` migrasi hanya mendekompres dan mematikan columnstore; menjadikan tabel hypertable tidak bisa dibalik, dan mendekompres tabel besar butuh disk sementara. Rencana rollback cutover harus pakai restore dump, bukan `down`.
- [ ] Belum dites: restore dump telemetri besar dengan `migrate_data => true`, dan job kebijakan yang jalan sendiri di latar belakang (di tes dipanggil `convert_to_columnstore` manual).
- [ ] `fmsctl seed` memakai `TRUNCATE` (kunci `ACCESS EXCLUSIVE`) dan `session_replication_role = replica` (butuh superuser). Jangan jalankan terhadap database yang api atau worker-nya sedang hidup; pakai hanya di database dev atau demo.
- [ ] Image `fms-be` sudah membawa `/app/db/fixtures` dan `WORKDIR /app`; seed dari image server: `docker run --rm -e DATABASE_URL=... IMAGE /app/fmsctl seed --profile wbn --yes` (data di server hilang; tanpa `--yes` seed menolak host selain `127.0.0.1`, `localhost`, `::1`, `db`). Jadwalkan hanya setelah ada keputusan Abel untuk server.

## Diterima, tidak diubah

- `make doctor` keluar dengan kode 2 kalau alat belum ada.
- `startedWriter` menyembunyikan `Hijacker`; `Unwrap` sudah cukup untuk `http.ResponseController`.
- `scripts/setup-check.sh` memakai database dev.
- Writer output `migrate` setelah return awal (lihat komentar `shortcut:` di `internal/migrate/migrate.go`).
- Pre-commit hook memeriksa working tree, bukan isi yang di-stage.
