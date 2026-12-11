# TODO

Pekerjaan yang masih terbuka sekarang ada di GitHub issues, label `todo` (pertanyaan untuk Abel: `question`, bug: `bug`): https://github.com/perspective-team/fms-be/issues

Isi lama file ini dipindah ke issue #9 sampai #29 pada 11 Des 2026; yang sudah selesai ada di git history. File ini tinggal menyimpan catatan rujukan di bawah, karena dipakai untuk allowlist parity.

## Beda sengaja yang harus masuk allowlist parity

Di kasus ini kode lama melempar error atau berputar selamanya, Go mengembalikan nilai aman supaya worker tidak mati. Semuanya tidak terjangkau dengan data asli (JSON dan PostGIS tidak membawa NaN, LineString PostGIS punya minimal 2 titik). Tiap baris perlu catatan alasan di `parity/allow.yaml` (API) atau `parity/worker-allow.yaml` (replay worker) kalau harness nanti menyentuhnya:

- `geo.Describe` dengan koordinat NaN: label `Lokasi tidak dikenal` saja (lama: `coordinates must contain numbers`).
- `geo.StaPoints` dengan `step <= 0` atau NaN: `nil` (lama: tidak menghasilkan apa-apa untuk 0 dan NaN, berputar selamanya untuk negatif).
- `geo.ChainRoad` dengan id segmen ganda: berhenti (lama: `TypeError`, `left[0]` undefined).
- `geo.NearestSegment` dengan NaN: segmen pertama dengan jarak `+Inf` (lama: lempar error).
- `pointAt` dan `probeAlong` dengan geometri kosong (nol titik): titik NaN atau jalur keluar dibuang (lama: `TypeError`).
- `projectOnto` pada edge kosong: menempel ke titik asal (lama: lempar error).
- `geo.BooleanPointInPolygon` dan `PitAt` dengan titik tidak terbatas (NaN, Inf): di luar (turf juga false, tapi `big.Float` akan panic kalau tidak dijaga). Anggota `bbox` di level geometri GeoJSON diabaikan (turf menghormatinya), cincin kosong dilewati (hao melempar).
- `dbwriter.IsTransient`: kode 25006 (read-only saat failover) dan 57014 (dibatalkan `statement_timeout` kita sendiri) dianggap sementara dan dicoba ulang. Kode lama hanya 08, 40001, 40P01, 53, 57P. Hanya terlihat saat database bermasalah (B-2).
- Fase 3: tiga hal kecil di worker Go yang tidak ada di TS dan tidak terjangkau data asli: `ResolveOpen` dengan actor kosong jadi `system`, status unit tak dikenal tidak menambah key di KPI, `load_min` yang hilang jadi 0 (TS `null`). Masukkan ke `parity/worker-allow.yaml` hanya kalau replay menyentuhnya.
- `geo.ParsePolygonal` menolak tipe selain Polygon dan MultiPolygon dengan error (turf lama diam-diam false untuk Point). Pemanggil harus meneruskan error itu, bukan menelan.
- Batas body Huma (B-16) dan pembaca DXF yang melewati HEADER, TABLES, BLOCKS (B-17): lihat `docs/QUESTIONS.md` bagian "Beda yang disengaja".

## Diterima, tidak diubah

- `make doctor` keluar dengan kode 2 kalau alat belum ada.
- `startedWriter` menyembunyikan `Hijacker`; `Unwrap` sudah cukup untuk `http.ResponseController`.
- `scripts/setup-check.sh` memakai database dev.
- Writer output `migrate` setelah return awal (lihat komentar `shortcut:` di `internal/migrate/migrate.go`).
- Pre-commit hook memeriksa working tree, bukan isi yang di-stage.
- `internal/platform/httpx/fallback.go:42`: jawaban 405 memakai kode `BAD_REQUEST` karena backend lama tidak punya kode khusus untuk metode salah. Android harus membaca status HTTP, bukan kodenya.
- `db/queries/road.sql` `RoadSigns` beda bentuk dari `listSigns` lama, nilai sama (Task 14). `tablet.sql`, `tablet_flow.sql`, `road_graph.sql` dibiarkan terpisah (Task 14).
- Bentuk SQL beda dari lama, angka sama: `db/queries/trail.sql` (mentah dan rollup dua query, dijumlah di Go; lama satu UNION ALL) dan `db/queries/alert_list.sql` (penjaga NULL dan `cardinality`, bukan SQL dirangkai).
- `geo.GeofenceIndex.Load` tidak aman dipanggil bersamaan dengan pembaca. Aman sekarang karena worker memproses di satu goroutine. Kalau suatu hari ada goroutine lain yang membaca indeks, bangun indeks baru lalu tukar lewat `atomic.Pointer`.
- Parity sudah jalan ke stack sendiri (web lama :3291, database dan Redis terpisah, Fase 4 Task 1), bukan ke demo, jadi butir lama "parity ke instance khusus tes" ditutup.
