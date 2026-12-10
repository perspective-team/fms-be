# TODO

Hal yang sengaja ditunda dari review akhir Fase 0-1 (2 Des 2026) dan dari tiap task Fase 2 (3 Des 2026). Tiap baris: tempat di kode, lalu satu kalimat kenapa dan apa. Yang sudah selesai dihapus dari sini.

## Fase 2 (data dan domain): sisa kecil

Tidak ada yang memblokir gerbang. Kerjakan di putaran hardening akhir Fase 2 atau saat pemakainya dibuat.

- [ ] `internal/mining`: aturan seri `+1e-9` di `SuggestRebalance` belum dikunci vector; pembungkus `float64(...)` defensif di `report.go:87-90` dan `matchfactor.go:66`, `:68`; tepi yang belum dites (batas atas `safetyScore`, NaN, loader null); urutan key map di `StatusSeconds` dan `OverspeedLabel`.
- [ ] `internal/format`: vector belum ada untuk `Distance` negatif, `HmInput` negatif atau NaN, `Time` dan `Date` di zona UTC. `Number` dengan desimal negatif panic (hanya 0 sampai 2 dipakai). `jsmath.ToFixed` panic di luar 0..100.
- [ ] `internal/geo`: tambah penjaga margin ambang di vector `describe` (titik tepat di batas 0,05 km, 5 m, `onRoad`, 450 m, 60 m bisa berbalik karena beda `sin`, `cos`, `atan2` Go lawan V8; belum pernah terlihat). Opsional: checksum `cum` untuk rute WBN di `graph.json` (sekarang hanya 37 rute site yang punya `cum` penuh).
- [x] `internal/geo`: `GeofenceIndex.Load` tidak aman dipanggil bersamaan dengan pembaca. Selesai di Fase 3: worker memproses semua di satu goroutine, jadi tidak ada pembaca bersamaan. Kalau suatu hari ada goroutine lain yang membaca indeks (misal API), bangun indeks baru lalu tukar lewat `atomic.Pointer`.
- [ ] `internal/shift`: `Plan` memakai `Field ""` untuk "tidak ada field" dan `WorkWindowEnd` memberi alasan sebagai string; jadikan enum bertipe. Konstanta status kehadiran bisa diberi awalan `Attendance*` (opsional).
- [ ] `tools/seeddump/seeddump.sh`: pemeriksaan drift mengabaikan file untracked di `packages/shared` dan `packages/domain`; nama project compose bisa ditimpa `.env` (tambah `-p fms-be`); tambah `trap` untuk `INT` dan `TERM`.
- [ ] `internal/seed`: pesan kegagalan sesudah commit (akun developer, ANALYZE) belum punya tes untuk jalur ANALYZE; tiap blok `COPY` ditampung di memori (terbesar sekitar 20 MB tidak terkompresi, ada komentar `shortcut:`).
- [ ] `testdata/vectors` dan `db/fixtures`: ukuran vector 20 MB lebih (geo 5,7, shift-rules 4,7, graph 3,4, sta-location 2,6, shift 1,9), ditambah Fase 3: `interpreter.json` 22,7 MB, `detectors.json` 11,5 MB. Kalau repo terasa berat, potong varian `±1e-9` lon di `geo.json` dan sapuan sesi 20 menit di `shift-rules.json`. Tanyakan Abel dulu.
- [ ] Q-P2-4: bit-sama lewat `cos` dan `atan2` (port fdlibm) hanya dikerjakan kalau satu vector membalik keluaran diskret (label, kode, status).
- [x] Setelah `feat/wbn-adt-exc-only` di-merge ke `dev`, buat ulang fixture dengan `tools/seeddump/seeddump.sh <repo-lama> wbn` (Q-P2-3). Selesai di catch-up C6 (8 Des): fixture bka dan wbn dibuat ulang dari `dev` lama `09a6923` (wbn 122 unit, 424 operator).
- [x] `tools/seeddump/seeddump.sh` melewati tabel `site_basemap` dan `site_overlay` (hitungan dan `pg_dump`), sama seperti `auth_session`, karena seed tidak boleh menyentuh peta upload (10 Des).

- [ ] `internal/migrate/migratetest/migratetest.go:24` (`FreshDB`): jadikan `testenv` bersama, dengan template database yang sudah termigrasi lalu `CREATE DATABASE ... TEMPLATE`, supaya tiap tes cepat dan terisolasi.
- [ ] `internal/platform/testenv/testenv.go:37` (`Redis`): beri prefix key per tes, karena sekarang semua tes berbagi Redis DB 15 dan bisa saling ganggu kalau jalan paralel.
- [ ] `internal/migrate/migrate_test.go`: sapu database sisa `fms_mig_*` yang tertinggal kalau tes mati di tengah.
- [ ] `parity/README.md` dan `cmd/parity`: jalankan parity ke satu instance backend lama khusus tes, bukan ke demo, karena login dan percobaan salah menambah baris di log aktivitas demo.
- [ ] `internal/migrate/migrate_test.go:72`: `t.Cleanup` dipanggil dari goroutine accept; pindahkan supaya cleanup hanya jalan dari goroutine tes.

## Fase 3 (worker dan detektor)

Selesai di Fase 3 (dihapus dari daftar): bersihkan Redis sesudah seed (`seed.ClearRedis`), detektor dan interpreter, `--now` yang sama di dua sisi replay (harness men-seed dengan jam rekaman), loop worker berhenti membaca selama `Flush` gagal, flag `rolling` untuk rollup, `jsjson.Marshal` untuk `worker:state`.

Sebelum PoC:

- [ ] Publikasikan rekaman replay di atas 25 MB sebagai aset GitHub release `replay-2026-12-03` (repo sudah di-push, release belum ada). Sejak C6 (8 Des) tinggal satu file: `bka-2026-11-05-DS.interp.ndjson.gz` (27,9 MB, isinya sama dengan file lama); dua file wbn sekarang di bawah 25 MB dan masuk git. Upload hanya kalau file itu belum ada di release. Cek lewat `.sha256`.
- [ ] Rekam satu shift penuh wbn (sekarang hanya 2 jam, `wbn-2026-11-05-DS-2h`, karena ukuran) lalu jalankan replay penuhnya (Q-P3-5).
- [ ] Ditunda dengan sengaja: rekaman replay di-gitignore, jadi di CI tes replay interpreter selalu dilewati (`replay_test.go:155`). Tambah variabel `FMS_REPLAY_REQUIRED=1` yang membuat rekaman hilang jadi gagal, bukan dilewati, lalu langkah CI `make replay-data` dan `FMS_REPLAY_REQUIRED=1 go test -count=1 -timeout 20m ./internal/interp/`. Sekarang `make check` memakai `-race` dan hanya menjalankan 150.000 sampel pertama bka; `TestReplayWbn` dan `TestSimCheck` hanya jalan di perintah polos.
- [ ] Parity diff dari crash replay terbaca sebagai 26.844 baris posisi. Tambah mode yang membandingkan tabel tanpa kolom `id` dan event sebagai himpunan per jenis.
- [ ] Kalau replay wbn menunjukkan beda di tempat SQL lama tanpa `ORDER BY` (baris standby hujan, jumlah float `sum(s.seconds)`, rentang cuaca dengan `started_at` sama), masukkan ke `parity/worker-allow.yaml` dengan alasan dan persetujuan Abel.

Sisa kecil Fase 3, per paket (tidak memblokir gerbang):

- [ ] `jsstr.LocaleCompare` (dipakai `material` dan `sitectx`) dan `internal/dispatch/worker.go` (dua tempat): bandingan teks hanya tepat untuk ASCII (komentar `shortcut:`); ganti ke `x/text/collate` kalau ada kode non-ASCII (`golang.org/x/text` sudah direct di `go.mod` sejak `internal/attendance`). Di dispatch juga: `passModels` mengabaikan `specs.passes` yang bukan objek, dan perbandingan `unitIds` dengan `.join()` koma (sama seperti TS, lihat QUESTIONS).
- [ ] `internal/sitectx`: `Each` tidak mengunjungi entri yang ditambah saat berjalan (Map JS mengunjunginya); spesifikasi model yang rusak membuat `Load` gagal (TS membawa objek mentah).
- [ ] `internal/jsjson`: `check.go` mengimpor `testing` di file non-test; pindahkan `CheckType` ke subpaket `jsjson/jsjsontest`.
- [ ] `internal/realtime`: `-0` pada id bilangan bulat jadi `0`; tidak ada batas ukuran input (tambah batas byte di pembaca stream kalau perlu); UTF-8 rusak dan surrogate tunggal jadi U+FFFD.
- [ ] `internal/siteconfig`: `tools/sitedata/sync.sh --check` belum masuk `make check` dan CI; file asing di `internal/siteconfig/data` ikut ter-embed; key target ganda; `Rules` hasil gabung berbagi slice dengan dasar; `suspect_if` yang hilang tidak ditolak (zod menolak).
- [ ] `internal/detect`: belum ada tes yang menghubungkan `RulesFrom` dan `cycleSample`; `Restore` hanya untuk tracker baru (komentar dokumen).
- [ ] `internal/interp`: kurangi `raceSampleLimit` (sekitar 20.000) atau lewati bka di bawah `-race` (sekarang sekitar 2 menit di `make check`); catat jumlah toleransi yang terpakai di tes vector; encode diff jalur lambat dengan `jsjson` (NaN).
- [ ] `internal/dbwriter`: satu job berisi beberapa statement masih bisa lewat 30 dtk total, lalu klien membatalkan dan koneksi dibuang (rollback); `Defer` tanpa kolektor (di luar job) jalan langsung tanpa peringatan.
- [ ] `internal/statelog`, `internal/rollup`: `Switch` butuh `DBTX` yang punya `Begin`; `StateDailyBounds` mengembalikan `interface{}` (tambah cast `::timestamptz`); pemanggil wajib mengisi `Entry.HadOpen` dari `hasOpenLog`.
- [ ] `internal/alert`: `Actor ""` jadi `system` (TS menyimpan kosong, tidak terjangkau); timeout 10 dtk per panggilan di dalam job writer.
- [ ] `internal/kpi`: Go memberi timeout 10 dtk pada pembacaan KPI (TS tidak); status unit di luar 6 yang dikenal tidak menambah key; `load_min` yang hilang jadi 0 (TS `null`). Tidak terjangkau dengan data asli.
- [ ] `internal/worker`: `handleOverspeed` pakai `jsNumber`, bukan `FormatFloat`; komentar basi di `processor_test.go` ("sessions_test.go", "handlers are Task 17"); komentar bagian `worker.sql` menempel ke doc `WorkerBreakdownStage`; `alert_updated` di `SessionHMFilled` dan `checkBreakdownResolved` hanya dicek awalannya; job resolve yang belum di-flush di `testOpsBreakdownResolvedStatus` perlu komentar.
- [ ] `internal/worker` runtime: urutan ganti profil site (`running` dan `site_profile_reload` ditulis sesudah batch yang sedang jalan; database mati menahan penggantian); `ReloadSchedule` mengisi kalender hanya setelah SET Redis berhasil (TS sebelumnya); `HandleOps` yang gagal di tengah batch melewati KPI saat ganti profil; guard `isLost` di `commit()` belum punya tes sendiri; tes `TestStandbyTakeover` belum mengecek waktu; timer wall dengan instan sama berurutan acak (mode wall saja); tes runtime berbagi nama stream tetap di Redis DB 14 sehingga dua proses tes bersamaan bertabrakan.
- [ ] `tools/replay`: `record.sh` tidak membersihkan folder kerja sementara (sekitar 1 GB per rekaman; tambah `trap`); `.sha256` menghitung byte gzip, jadi gzip Apple dan GNU bisa beda hasil (catat atau hitung juga hash isi mentah); penjaga lockfile tidak membuktikan `node_modules` terpasang; Ctrl-C pada `replay run --side old` meninggalkan folder ekstrak; sesudah `Quiesce` di sisi lama jalankan satu `LoopPassed` dan `Quiesce` lagi (kelanjutan lebih dari 1 detik bisa menunda job dan memberi beda palsu); di `make replay-golden` file polos menang atas `.gz` tanpa peringatan; worker palsu di tes `cmd/replay` memakai Redis DB 13 padahal `NUMSUB` berlaku se-server; balasan nyasar di `clockctl` memblokir pembaca.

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
- [ ] Fase 3: tiga hal kecil di worker Go yang tidak ada di TS dan tidak terjangkau data asli: `ResolveOpen` dengan actor kosong jadi `system`, status unit tak dikenal tidak menambah key di KPI, `load_min` yang hilang jadi 0 (TS `null`). Masukkan ke `parity/worker-allow.yaml` hanya kalau replay menyentuhnya.
- [ ] `geo.ParsePolygonal` menolak tipe selain Polygon dan MultiPolygon dengan error (turf lama diam-diam false untuk Point). Pemanggil harus meneruskan error itu, bukan menelan.

## Fase 4 (auth, SSE, tablet)

Aturan untuk lapisan respons dan loader (dari task 3, 9, 11 Fase 2). Tiap aturan ini sudah dites di sisi domain tapi belum ada pemanggilnya:

- [ ] Lapisan respons: tag `json` pada tipe domain (`geo`, `shift`, `mining`) hanya ada untuk membaca vector tes. Respons API dan UI dibentuk lewat DTO handler dan encoder respons yang cocok dengan JS, bukan dengan meng-encode tipe domain langsung.
- [ ] Lapisan respons: waktu dikirim UTC dengan tepat 3 digit milidetik dan `Z`, seperti `toISOString` JS (`t.UTC().Format("2006-01-02T15:04:05.000Z")`). pgx mengembalikan `timestamptz` di zona lokal proses, dan `time.Time` Go menulis `RFC3339Nano` (`...T10:00:00Z`, tanpa `.000`). `shift.Info` sudah punya `MarshalJSON` yang melakukannya (dites); `shift.VersionWire` sudah berupa string; tipe lain pakai encoder respons.
- [ ] Lapisan respons: normalisasi float `-0` jadi `0` dan `NaN`/`Infinity` jadi `null` di mana-mana (Go menulis `-0` dan gagal meng-encode NaN, JS menulis `0` dan `null`). `pgnum.Real` (kolom `float4`) sudah melakukannya; kolom `numeric` dipetakan ke `float64` biasa oleh sqlc, jadi `numeric` NaN/Infinity harus di-encode sebagai `null` di sini. Float di struct domain (`mining`, `geo`) belum.
- [x] Lapisan respons: `shift.Plan.Field` kosong (`""`) harus jadi JSON `null`, bukan string kosong. Selesai di Task 11 Fase 5: `internal/shiftplan/handler.go` mengubah `""` jadi `null`.
- [x] Lapisan respons: `-infinity` dari Postgres (misal `shift_schedule.effective_from`) dipetakan ke nilai yang dikirim endpoint lama. Selesai di Task 11 Fase 5: `internal/shiftplan` mengirim `null` untuk versi pertama, seperti SQL lama (`TestOverviewInfinityIsNull`).
- [x] Loader jadwal shift (repository): potong waktu versi (`effective_from`, `transition_start`) ke milidetik sebelum membangun `shift.Version` (Postgres punya mikrodetik, `Date` JS hanya milidetik), dan petakan `-infinity` pgx ke `shift.Origin`. Selesai di Fase 4 Task 3: `sitectx.ShiftSchedule` memotong ke milidetik dan memetakan `-infinity` ke `shift.Origin`; worker dan api memakainya bersama.
- [ ] Data tanggal di dalam JSON (misal `operator_session.p2h.at`) tidak digeser oleh `fmsctl seed`: hanya kolom `timestamp`, `timestamptz`, dan `date` yang geser. Tidak ada pembaca yang memakainya sekarang; cek lagi kalau endpoint P2H mulai membaca `p2h.at`.
- [ ] Sesudah seed, data terbaru bisa berumur sampai 24 jam (hanya kelipatan hari penuh yang digeser supaya baris tetap di shift yang sama). Kalau layar "hari ini" butuh data jam ini, putuskan: seed ulang tiap hari atau geser per jam.
- [ ] Profil `wbn` memakai tanggal asli, tapi sekarang tanggalnya digeser juga (ruling Q-P2-2); kalau parity membandingkan dengan database lama yang di-seed hari lain, pakai `--now` yang sama di dua sisi.

- Harness parity membandingkan header `Location` apa adanya. Kalau ada case yang kena redirect absolut, buang hanya origin yang sama dengan `--base` target itu dan pertahankan path + query (`internal/parity/compare.go`).

- [x] `cmd/api/main.go:97` (shutdown): tutup hub SSE lewat `srv.RegisterOnShutdown`, karena `Shutdown` menunggu koneksi SSE yang tidak pernah selesai sampai batas waktu habis. Selesai di Fase 4 Task 6: `main.go` memanggil `srv.RegisterOnShutdown(hub.Close)` dan `defer hub.Close()`.
- [ ] Urutan error validasi: Huma mengurutkan field menurut abjad, Zod lama menurut urutan deklarasi, jadi pesan "field pertama yang salah" bisa beda kalau ada lebih dari satu field salah (juga body Task 9: p2h, fit-check, status, dst., lihat B-7). Key P2H (`items`, `reasons`) diperiksa urut abjad, Zod urut JSON. Putuskan: ikuti urutan Zod atau izinkan beda lewat allow-list.
- [ ] Task 8: login tablet. Kalau key yang lebih akhir salah tipe JSON (misal `pin` angka), error tipe dari Huma menang atas isu zod yang lebih awal (lama: isu zod pertama). Lihat B-5 di `docs/QUESTIONS.md`.
- [ ] `internal/platform/httpx/validation.go:178` (`describe`) dan `huma.go:89`: sisa celah teks validasi: jenis error yang belum diterjemahkan, pesan khusus Zod (`.refine` dan sejenisnya), hanya error pertama yang dilaporkan, `"items": null` berkata "diterima undefined", `honest` salah tipe memakai teks bawaan Zod. Sudah beres di Task 13b: teks Inggris Zod dan field wajib yang hilang di body tablet.
- [x] `tables`: bandingkan isi tabel sesudah request yang mengubah data, dibutuhkan begitu endpoint tulis diport. Selesai di Fase 4 Task 2 (`internal/parity/sidefx.go`).
- [x] Laporan per handler, bukan per case, supaya gerbang "150 dari 150 handler" bisa dihitung langsung. Selesai di Fase 4 Task 2 (`WriteHandlerReport` dan `Gate`).
- [ ] `parity/allow.yaml` dan `internal/parity/compare.go`: aturan allow di level body untuk B-1 (backend lama menjawab 404 HTML, `fms-be` menjawab JSON), karena sekarang aturan hanya bisa menunjuk field JSON.
- [x] `Locale`: Android memilih bahasa lewat `Accept-Language` pada request Bearer atau dengan header `X-FMS-Client: android` (layar login, Q-P4-4, Task 2 Fase 5) kalau cookie `fms_lang` tidak ada (D-P4-5, `httpx.Locale`). Kalau nanti mau setelan per akun, itu Q-P4-2.
- [ ] `internal/platform/httpx/fallback.go:42`: jawaban 405 memakai kode `BAD_REQUEST` karena backend lama tidak punya kode khusus untuk metode salah dan fms-be tidak menambah kode baru di luar kontrak; Android harus membaca status HTTP, bukan kodenya.
- [x] Urutan validasi: auth dan cek role sebagai middleware operasi Huma (sebelum input dibaca). Selesai di Fase 4: `RequireUser` terpasang di `/api/auth/me`, `RequireTablet` di semua route tablet, dan logout memeriksa sesi di handler. `RequireAccess` sekarang dipakai semua route control room gelombang 2 Fase 5; `RequireRole` (baru, cek role di luar peta akses) dipakai `siteprofile`.
- [ ] `getBreakdown` (`internal/breakdown/api_repository.go`) ditulis pgx tangan. Kalau sqlc nanti bisa mengetik kolomnya (PostGIS, range, nullability sub-select), pindahkan ke `db/queries/breakdown_api.sql`.
- [x] `unitops.HoldUnit` menerima pengecekan breakdown terbuka sebagai fungsi. Pasang `breakdown.OpenForUnit` ke `HoldUnit` di `cmd/api` saat handler tablet masuk (Task 8). Selesai di Fase 4 Task 8: `tablet.Service` memberi `breakdown.OpenForUnit` ke `unitops.HoldUnit` (login yang melepas unit lama, logout).
- [x] `db/queries/road.sql` `RoadSigns`: bentuk SQL beda dari `listSigns` lama (tanpa cast `int` pada `speed_limit_kmh`, `lon` dan `lat` di-cast `float8`, bearing NULL lewat `no_bearing`). Tidak ada nilai yang berubah; parity `tablet-roads-ok` lulus. Diputuskan di Task 14: biarkan bentuk SQL sekarang. Kalau sqlc nanti bisa mengetik CASE dengan NULL, boleh dikembalikan ke bentuk lama.
- [x] `internal/operator`: `GET /api/tablet/operators/{id}/photo` belum terpasang di `cmd/api/routes.go`; dipasang Task 8 (`internal/tablet`). Sampai itu, case `tablet-op-photo-*` hanya jalan di sisi lama. Selesai di Fase 4 Task 8: route dipasang oleh `internal/tablet` (`GET /api/tablet/operators/{id}/photo`, tanpa sesi, hanya operator di daftar login unit).
- [x] Gerbang penuh. Selesai di Task 13b: 226 case, gate `Lulus` dua kali dari `parity-reset` yang segar (24 dari 24 handler). 8 case beda di luar Fase 4 (handler belum diport, Go menjawab 404): `access-list-forbidden`, `alerts-list`, `master-delay-codes-list`, `master-quick-messages-list`, `materials-list`, `units-list`, `unit-detail-found`, `unit-detail-not-found`. Hilang sendiri di Fase 5. Catatan: gelombang 2 Fase 5 sudah mengport master dan materials, jadi tersisa 5 (access, alerts, units).
- [ ] `apperr.MarshalJSON`: U+2028 dan U+2029 tetap di-escape (`JSON.stringify` menulisnya mentah). Tidak ada pesan yang memuatnya; kalau suatu hari ada, ganti encoder.
- [ ] `auth.Service.Login`: `strings.ToLower` beda dari `toLowerCase` JS untuk sedikit huruf non-ASCII (misalnya `İ`); username diasumsikan ASCII.
- [x] db/queries: `tablet.sql`, `tablet_flow.sql` (`internal/tablet`) dan `road_graph.sql` (`internal/road`) terpisah (`tablet_state.sql` dibuang saat merge). Diputuskan di Task 14: biarkan terpisah.
- [ ] `internal/tablet`: `siteconfig.Load` dibaca di tiap request pesan dan state; cache kalau profiling menunjukkan perlu.
- [ ] `internal/tablet` state: nilai jsonb mentah lewat `rawJSON` dipadatkan. Angka tidak kanonik (`1.50`, `0.0000001`) dan key objek mirip bilangan bulat (JS mengurutkan ulang) bisa beda dari `JSON.parse`/`JSON.stringify`. Sama dengan `dispatch.OrderTarget`.
- [ ] `road.GraphCache`: mutex ditahan selama muat dari DB (sama dengan promise bersama lama). Bagian `Reset()` sudah beres di gelombang 3 Fase 5: editor jalan (`EditorService.Announce`) dan rambu (`SignService`) memanggilnya sesudah commit.
- [ ] Sisa `"bka"` yang di-hardcode di `internal/siteconfig` dan `cmd/fmsctl` (`sitestate.DefaultProfile` sudah ada); satukan di review akhir.

Sisa dari Task 11 sampai 14 (belum dikerjakan):

- [x] `make parity` keluar dengan kode 1 selama 5 case contoh handler (access, alerts, units) belum diport (Q-P4-5). Selesai di gelombang 3 Fase 5: handler-nya sudah diport dan kelima case contoh dihapus.
- [x] `fmsctl seed` mengosongkan `auth_session` (6 Des, B-14; tidak boleh ada di fixture).
- [ ] Baris `auth_session` yang kedaluwarsa tidak pernah dihapus: tambah pembersihan (retensi) di timer worker atau saat login.
- [x] `auth.Store.TouchTablet` dengan Redis mati menjawab 500. Dicek di kode lama: `requireTablet` lama menunggu `touchTablet` tanpa `catch`, jadi error Redis juga jadi 500 di sana. Perilaku sama, tidak ada yang perlu diputuskan (dicatat di `docs/QUESTIONS.md`).
- [ ] `cmd/api/apidoc.go`: tabel kode error per endpoint ditulis tangan; tes hanya memeriksa ada entri. Pertimbangkan tes yang membandingkan dengan kode yang bisa dikembalikan service.
- [ ] `internal/i18n/en.go`: baris "Isi horse meter awal dulu" dan "Isi horse meter akhir dulu" kemungkinan tidak terpakai lagi sejak 13b (teks Inggris lewat `httpx`); cek lalu hapus.
- [ ] `internal/tablet/schema.go`, pintasan: `"items": null` berkata "diterima undefined" (zod: null); `honest` salah tipe JSON mendapat teks bawaan zod; key `items` dan `reasons` diperiksa urut abjad, bukan urut JSON. Naikkan ke `json.RawMessage` atau bidang `any` seperti `hm` kalau ada klien yang mengirim bentuk itu.
- [ ] `internal/sse`: `Serve` bisa kembali sebelum cleanup `Once` selesai; `SetWriteDeadline` bisa terlambat setelah `Serve` selesai; `Hub.ensure` menghubungi Redis sambil memegang `h.mu`; `dispatch {"type":5}` memberi `Type ""` (tidak terjangkau).
- [ ] `internal/auth`, kecil: `TabletSession.Token` perlu `slog.LogValue`; `writeErr` (`middleware.go`) duplikat penulis error `httpx`; base64 tidak Strict; sesi `IssueControl` yang dibuat sebelum `Access().Get` meninggalkan baris yatim kalau DB error; Bearer tanpa token ("Bearer" saja) ikut membalik `Locale`; jalur Redis timeout belum ada tes.
- [ ] `realtime.PublishOps`: event tidak valid memberi error biasa (500), bukan 400 VALIDATION; `unitops.PublishOps` sudah menerjemahkannya ke 400 (B-13), jadi hanya pemanggil langsung `realtime.PublishOps` yang kena.
- [ ] Seragamkan sisa kecil tablet dan tes: tes bersamaan ganda untuk kirim pesan, `BeginFunc` tanpa timeout, cabang `closed=false` belum dites, `StaPoints` dihitung lalu dibuang tiap request (`internal/road/service.go`, sama dengan controller lama).
- [ ] Task 1 (stack): `tools/parity/stack.sh` memuat `redis-cli --pipe` tanpa verifikasi hasil; `PARITY_SESSION_SECRET` bisa kosong kalau `openssl` gagal; `jq` wajib (`stack.sh` baris 187) tapi tidak dijaga dan belum ada di daftar yang harus ada di README.
- [ ] Task 13a: `parity-reset` tidak membuang fungsi trigger `setup_sql` (tidak berbahaya); `app_user.created_at` diabaikan untuk semua baris.
- [ ] `.github/workflows/ci.yml` job `check`: `make test` berurutan (`-p 1`) melewati batas 15 menit di PR #2 (dibatalkan di 15m20s, baru sampai `internal/format`). Batas dinaikkan ke 35 menit, lalu 11 Des ke 120 menit plus `GOFLAGS=-timeout=40m` di langkah tes (Fase 5: 73 paket tes, run dibatalkan di 35 menit sesudah 45 paket `ok`). Disk runner juga sempat habis di `fma-check` (langkah "Free disk space"). Perbaikan sebenarnya: tiap paket pakai db Redis tes sendiri supaya `-p 1` bisa dibuang.
- [ ] `.env.example` mengisi `TEST_REDIS_URL` dengan Redis dev `127.0.0.1:6390` (db 15), padahal tes parity di `internal/parity` menolak port itu (`replay.CheckLocalAddr`): `make check` dengan `.env` bawaan gagal di sana. Lebih buruk, `redisSide` di `sidefx_test.go` memanggil `Del evt:ops` dan dua key `parity:t:*` di Redis itu sebelum tes gagal, jadi `evt:ops` di Redis dev ikut terhapus. Pilih satu: arahkan bawaan `.env.example` ke Redis khusus tes (misal slot `make test-env N=1`, 6410), atau buat tes parity `Skip` (dan jangan menyentuh Redis) kalau alamatnya port terlarang.

## Fase 5 (domain control room)

Semua gelombang (T1 sampai T27), catch-up C0 sampai C7 dan gerbang T28/T29 ada di `feat/phase-5` (`7e1fb86`, draft PR #4), `make check` lulus. Sisa:

- [x] Gerbang parity gelombang 2 (Task 14, 7 Des): 621 case, gate `Lulus` untuk 86 handler dua kali dari reset segar, tanpa entri allow baru.
- [x] Catch-up `dev` lama (`f185bc0..09a6923`), task C0 sampai C7 (`docs/QUESTIONS.md` D-P5-10). Gerbang gelombang 3 (Task 23, 8 Des, image lama `09a6923`) sudah jalan: 906 case, 13 beda semuanya milik catch-up C1/C2, gate lulus sesudah handler itu dan `GET /api/tablet/map` dikeluarkan. Semua sudah digabung di `feat/p5-catchup-int` (10 Des): C0 sampai C7 dan T24 sampai T27, 168 dari 168 handler. Gate parity glob penuh sesudah C2 (T28/T29, 10 Des): 1015 case, 0 beda, 168 dari 168 handler.
- [x] Gelombang 4 (T24 sampai T27) dan gerbang T28/T29 (10 Des: 168 dari 168, 1015 case, 0 beda). Docs T30 selesai (10 Des).
- [x] Review akhir seluruh cabang (T31, 10 Des): tidak ada blocker. Dua temuan diperbaiki: `CompleteUpload` basemap dan langkah sesudah commit `fleet.CreateMany` lepas dari batas 30 detik `detachWrites`; preview impor fleet membatasi ukuran xlsx sesudah unzip 64 MiB (zip bomb). Keputusan Abel Q-P5-4 sampai Q-P5-8 (`docs/QUESTIONS.md`) masih terbuka.
- [x] `internal/demo/repository.go` memanggil `road.RebuildRouteGeom` (repository domain lain) langsung: sekarang fungsi itu (dan `road.BuildGraph`) ada di `internal/road/service.go`, dan `demo/service.go` mengoper fungsinya ke `restoreSeedFleets`; tetap di transaksi yang sama (T31).
- [ ] `PutPart` basemap tanpa kunci baris: PUT potongan yang balapan dengan complete bisa membuat ulang folder `uploads/<id>/` sesudah dihapus (sama dengan lama). Folder yatim sampai peta dihapus (T31).
- [x] `sitemap.NoOverlays` sekarang hanya dipakai `sitemap_test.go`: sudah dipindah ke file tes itu (route memakai `cmd/api/overlay_source.go`).
- [ ] Batas body yang dicek lewat `Content-Length` (potongan basemap 8 MiB, preview dan simpan overlay sekitar 20 MiB): body chunked tanpa `Content-Length` di atas batas dapat 413 `BAD_REQUEST` dari Huma, bukan kode lama (`PART_TOO_BIG`, `DXF_TOO_BIG`). Browser selalu mengirim panjang, jadi aman sekarang (komentar `shortcut:` di kode).
- [ ] `internal/sitemap` tiles: batas 8 handle MBTiles terbuka dan 4 koneksi per file belum diukur di data asli; cek kalau banyak basemap aktif bersamaan. Cache sesi tile cold belum pakai singleflight.
- [ ] `make parity-reset` pertama sesudah merge catch-up adalah tes sebenarnya untuk folder peta (mount `tmp/parity/site-maps-old`, salin fixture, kosongkan tabel). Web lama jalan sebagai user `node`: di Mac butuh file sharing Docker Desktop, di Linux folder itu harus milik uid 1000.
- [x] Parity shifts (T11): `tables`/`redis_keys` di 14 case dan komentar `PARITY_NOW` di `shifts-99-restore`. Selesai di Task 14.
- [x] `site-layout.geojson` tersalin dua kali: sisa satu di `internal/siteconfig/data`; dispatch membacanya lewat `siteconfig.Layout`, `tools/sitedata/sync.sh` tidak menyalin ke dispatch lagi.
- [x] Helper zod tersalin di `material`, `master`, `dispatch`, `tablet`, `breakdown`, `report`: pindah ke `internal/zodx` (teks issue, `FirstIssue`, `StringRule`, `QueryValue`, `BodyIssue`, `PositiveID`, `Received`). Salinan `localeCompare` di `material` dan `sitectx` pindah ke `jsstr.LocaleCompare`.
- [ ] Paket lain masih punya salinan helper zod sendiri (struct `zod` dengan `issue`, `bound`, `invalidType`): `road` (editor dan rambu), `overlay`, `fleet`, `route`, `settings`, `unit`, `accessadmin`, `activity`, `shiftplan`, `geofence`, `replacement` (sebagian). Pindahkan ke `zodx` dengan cara yang sama; cek per paket bahwa teksnya sama persis.

### Gelombang 3: beda dan sisa dari review akhir (8 Des)

Belum dikerjakan. Tidak ada yang mengubah jawaban API dengan data asli, kecuali yang ditandai "cek di gerbang".

- [x] `parity/allow.yaml`: tiga entri nama batch impor DXF (jam dinding tiap backend) untuk `road-signs-import-rows` dan `road-signs-zy-block-memory-import` (`$.data.batch`; tabel `road_point` `$[*].props.batch`; tabel `audit_log` `$[*].data.batch`). Disetujui Abel 7 Des, ditulis di gerbang Task 23 (8 Des).
- [x] `redisx.Race` di publisher sesudah commit (settings, route, accessadmin, shiftplan, master, editor jalan, rambu) memakai context request. Bukan bug (T31): semuanya non-GET, jadi `httpx.detachWrites` sudah melepas cancel klien; `WithoutCancel` tambahan malah lepas dari batas 30 detik.
- [x] Dua port JS `Number()`: `zodx.JSNumber` dihapus, semua pemanggil (`zodx.CoerceInt`, `demo`, `sitemap`, dan salinan ketiga `road.signJSNumber`) memakai `jsstr.ToNumber`. Tes `JSNumber` pindah ke `jsstr_test.go`.
- [x] SQL jalan dobel antara editor (T21) dan rambu (T22): kunci, segmen terdekat, titik sama, id berikut, audit, insert STA, announce. Selesai: query dan helper editor dipakai juga oleh rambu (`RoadSign*` dobel dihapus dari `db/queries/road_signs.sql`), `announceRoads` satu untuk dua service. Yang tetap terpisah karena SQL memang beda: `batchNearestSQL` dan `toWGS84SQL` (unnest, pgx tulisan tangan), `RoadSignForUpdate`/`Update`/`Delete`/`DxfBlockMappings` (hanya rambu). Satu beda kecil: jalur kirim `cmd:sim` rambu sekarang lewat `unitops.SendSim` seperti editor (batas 5 dtk di dalam batas 1 dtk `Race`, jadi tidak ada efek).
- [ ] Bentuk SQL beda dari lama (angka sama): `db/queries/trail.sql` (bagian mentah dan rollup jadi dua query, dijumlah di Go; lama satu UNION ALL) dan `db/queries/alert_list.sql` (filter lewat penjaga NULL dan `cardinality`, bukan SQL yang dirangkai).
- [x] `road-signs-zzz-cleanup` menghapus semua rambu. Selesai: cleanup dan setup `lifecycle`, `import-rows`, `import-row-far`, `zy-block-memory-import` kini hanya menghapus `source = 'dxf'` (satu-satunya baris yang ditinggal case; rambu dari API dihapus case-nya sendiri). `go run ./cmd/parity check`: 1015 case ok, 168 dari 168 handler.
- [ ] Batas body Huma beda dari lama: editor jalan 1 MiB (413), rambu dan DXF 8 MiB (413 sebagai `BAD_REQUEST`, lama `DXF_TOO_BIG` di atas 5 MB). Sudah dicatat di `docs/QUESTIONS.md` (beda yang disengaja Tahap 5).
- [ ] `internal/road/dxf.go` melewati HEADER, TABLES dan BLOCKS tanpa parse. File dengan header rusak tapi ENTITIES benar: lama `DXF_INVALID`, Go diterima. Sudah dicatat di `docs/QUESTIONS.md` (beda yang disengaja Tahap 5).
- [x] Cek di gerbang: `createdAt` rute custom `R-C-01` (now()) di `GET /api/site/routes`. Tidak beda di gerbang Task 23 (dua run), tidak perlu entri allow.
- [x] Task 24: case impor fleet tidak boleh meninggalkan fleet (case `fleets-lifecycle` mengandalkan id berikutnya F6). Selesai: `fleet-import-lifecycle` menghapus F6 lagi, folder `fleet-import/` jalan sebelum `fleets/`.
- [x] Dua tes lama `road-signs.test.ts` yang butuh `createRoad` T21 ("rambu ikut pindah saat ruas dipecah", "ruas dipecah: batas speed tetap berlaku") sudah diport di `internal/road/signs_split_test.go` (`TestSignMovesWhenSegmentIsSplit`, `TestSpeedLimitsHoldAfterSplit`). `TestEditorSplitCarriesPointsAndSpeedSigns` tidak menutup keduanya penuh (rambu dibuat lewat SQL, bukan `SignService`, dan batas dibaca dari `geo.SignLimit`).
- [ ] Tes `internal/fleet` (sekitar 1.076 dtk di mesin sibuk) dan `internal/tablet` (sekitar 457 dtk) lewat batas bawaan 10 menit `go test`. Sementara jalankan `make check` dengan `GOFLAGS=-timeout=60m`; perbaikan sebenarnya: template database termigrasi (lihat TODO `migratetest.FreshDB`).
- [x] Keanehan lama yang disalin di gelombang 1 sampai 4 dan catch-up sudah dipindah ke `docs/QUESTIONS.md` (bagian "Bug backend lama yang disalin di Tahap 5", T30, 10 Des).
- [x] Keputusan Abel: entri `parity/allow.yaml` dari T7 (`photoUpdatedAt` iso-time) dan T10 (3 entri), pengecualian `tables.yaml` dari T13 (`unit` created_at/updated_at, `operator` updated_at/pin_hash). Disetujui Abel 7 Des (semua kolom jam atau hash acak; PIN tetap dicek tes unit bcrypt T13).

## Rumah tangga

- [x] Hapus worktree `../fms-be-p5-t5` sampai `-t13`, `../fms-be-p5-int` dan branch `feat/p5-t*`, `feat/p5-wave2-int` (sudah masuk `feat/phase-5`), container `fms-be-test-redis-1..9` (dibuat lagi oleh `make test-env N=...`) dan `fms-be-redis-replay-*`, cache build Docker 4,4 GB. 6 Des malam.
- [x] Hapus 65 branch lokal yang sudah masuk `feat/phase-4` (dihapus Abel 6 Des).
- [x] Hapus worktree `../fms-be-p5-t15` sampai `-t22`, `../fms-be-p5-gate2`, `../fms-be-p5-int3` (10 Des: `git worktree list` tinggal `fms-be` dan `fms-be-p5`). Branch lokal `feat/p5-*` dan stack parity belum dicek.

## Fase 7 (operasi)

- [ ] `internal/platform/config/config.go:22`: `SHUTDOWN_TIMEOUT` 15 detik lebih panjang dari waktu tunggu `docker stop` (10 detik), jadi di compose deploy set `stop_grace_period: 20s`.
- [ ] `Dockerfile`: tambah `HEALTHCHECK`; image distroless tidak punya shell atau curl, jadi tambah subperintah `fmsctl health` yang memanggil `/api/health`.
- [ ] `Makefile:1` dan `.github/workflows/ci.yml` (step `golangci-lint-action`): versi golangci-lint ditulis di dua tempat; jadikan satu sumber.
- [ ] `.github/workflows/ci.yml` (job `commit-messages`): cek atribusi commit harus gagal kalau `git log` sendiri gagal (sekarang gagal diam-diam dianggap bersih).
- [ ] `.github/workflows/ci.yml` (job `image`): tambah provenance GHCR dan cache build.

Catatan cutover TimescaleDB (dari Task 1 Fase 2). Latih sekali di salinan data server sebelum hari H, karena yang dites baru tabel kosong dan 10 baris:

- [ ] Migrasi `20261203000001_fmsbe_timescaledb.sql` memanggil `create_hypertable(... migrate_data => true)`, yang memegang kunci `ACCESS EXCLUSIVE` di `telemetry` selama menyalin baris ke chunk: tulis dan baca (insert worker) tertahan sampai selesai. Hentikan worker atau pilih jendela waktu; lamanya naik sesuai ukuran tabel (belum diukur).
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
