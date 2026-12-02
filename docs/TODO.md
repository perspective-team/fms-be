# TODO

Hal yang sengaja ditunda dari review akhir Fase 0-1 (2 Des 2026). Tiap baris: tempat di kode, lalu satu kalimat kenapa dan apa. Yang sudah selesai dihapus dari sini.

## Fase 2 (data dan domain)

- [ ] `internal/migrate/migrate_test.go:27` (`freshDB`): jadikan `testenv` bersama, dengan template database yang sudah termigrasi lalu `CREATE DATABASE ... TEMPLATE`, supaya tiap tes cepat dan terisolasi.
- [ ] `internal/platform/testenv/testenv.go:37` (`Redis`): beri prefix key per tes, karena sekarang semua tes berbagi Redis DB 15 dan bisa saling ganggu kalau jalan paralel.
- [ ] `internal/migrate/migrate_test.go`: sapu database sisa `fms_mig_*` yang tertinggal kalau tes mati di tengah.
- [ ] `parity/README.md` dan `cmd/parity`: jalankan parity ke satu instance backend lama khusus tes, bukan ke demo, karena login dan percobaan salah menambah baris di log aktivitas demo.
- [ ] `internal/migrate/migrate_test.go:102`: `t.Cleanup` dipanggil dari goroutine accept; pindahkan supaya cleanup hanya jalan dari goroutine tes.

## Fase 4 (auth, SSE, tablet)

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

## Diterima, tidak diubah

- `make doctor` keluar dengan kode 2 kalau alat belum ada.
- `startedWriter` menyembunyikan `Hijacker`; `Unwrap` sudah cukup untuk `http.ResponseController`.
- `scripts/setup-check.sh` memakai database dev.
- Writer output `migrate` setelah return awal (lihat komentar `shortcut:` di `internal/migrate/migrate.go`).
- Pre-commit hook memeriksa working tree, bukan isi yang di-stage.
