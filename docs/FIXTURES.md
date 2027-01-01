# Fixture seed dan test vector (jarang dipakai)

Kembali ke [README](../README.md). Path di dokumen ini dihitung dari root repo.

Script ini membaca repo lama `perspective-fms` (hanya baca, tidak mengubah). `seeddump.sh` dan `vectors/run.sh` butuh **Node 24** (dan `pnpm install` yang sudah jalan di repo lama); `sitedata/sync.sh` hanya butuh git, tanpa Node. Dijalankan di MacBook, di folder repo ini; repo lama harus bersih dan sama dengan branch `dev` untuk bagian yang dipakai.

```bash
tools/seeddump/seeddump.sh /path/ke/perspective-fms bka
tools/seeddump/seeddump.sh /path/ke/perspective-fms wbn
tools/seeddump/seeddump.sh /path/ke/perspective-fms mbma
```

Membuat ulang `db/fixtures/<profil>.sql.gz` dengan menjalankan seed TypeScript lama di database sementara (`fms_seeddump_<profil>`, dibuang sesudahnya) di Postgres milik fms-be, jadi `make infra` harus sudah jalan. Dipakai kalau seed lama berubah. Argumen ketiga opsional: ref git repo lama (bawaan `dev`).

```bash
tools/vectors/run.sh /path/ke/perspective-fms mining
```

Membuat ulang `testdata/vectors/<modul>.json`, yaitu input dan keluaran fungsi domain lama yang dipakai tes Go sebagai kunci jawaban. Modul yang ada (31): `jsmath`, `format`, `mining`, `mining-worker`, `haul-report`, `user-admin`, `shift`, `shift-rules`, `geo`, `graph`, `sta-location`, `siteconfig`, `messages`, `channels`, `detectors`, `jsjson`, `interpreter`, `dispatch`, `access`, `assignment`, `fit-check`, `live-filter`, `p2h`, `i18n-data`, `period`, `fleet-plan`, `fleet-draft`, `fleet-text`, `unit-period`, `dxf`, `urgent`. Beberapa modul juga membaca kode app lama di luar `packages/` (misal `apps/web/src/lib`, modul `roads` untuk `dxf`), jadi script ikut menjaga folder itu. Script menolak jalan kalau kode domain di repo lama beda dengan `dev` atau Node bukan v24 (angka dan tanggal diformat oleh ICU Node, versinya harus sama). Modul baru: tulis `tools/vectors/cases/<modul>.ts`, jalankan script, lalu panggil `testvec.Run(t, "<modul>", handlers)` di tes Go.

```bash
tools/sitedata/sync.sh /path/ke/perspective-fms
tools/sitedata/sync.sh /path/ke/perspective-fms --check
```

Menyalin data site dan logo yang ikut di dalam binary dari repo lama, untuk bka (`data/master`, `data/site`), `profiles/wbn` dan `profiles/mbma`: total 81 file (termasuk `internal/seed/data/users.json`, akun demo, dan `equipment-models.json` tiap profil untuk `SEED_GPS_UNITS`). File yang tidak dipunyai satu profil tidak disalin, bka yang dipakai. Tujuannya:

- `internal/siteconfig/data`: `site.json`, `units.json`, `commodity-profiles.json`, dan file peta (`site-layout.geojson` untuk `GET /api/map/layout` dan nama pit di papan Dispatch, 10 file lain untuk `GET /api/map/site/{file}`).
- `internal/master/data`: `breakdown-categories.json`, `operators.json`, `delay-codes.json`, `quick-messages.json`.
- `internal/fleet/data`: `fleets.json`. `internal/demo/data`: data Demo Panel.
- `internal/brand/data`: semua merek di `data/brands` (nama dan logo).

Semua lewat `git show <ref>:<path>` (bawaan `dev`). Dengan `--check` tidak ada yang disalin; script keluar dengan kode 1 kalau ada file yang beda. Jalankan kalau data site di repo lama berubah, sebelum membuat ulang vector `siteconfig`.

```bash
tools/i18n/sync.sh /path/ke/perspective-fms
tools/i18n/sync.sh /path/ke/perspective-fms --check
```

Menulis `internal/i18n/data/en.json` (kamus Inggris lama: `EN`, `EN_DATA`, `EN_PATTERNS` dan label P2H) dari `git archive dev` repo lama. Butuh Node 24 dan `node_modules` repo lama. File itu dibuat, tidak ditulis tangan; teks khusus fms-be ada di `internal/i18n/en.go`. Dengan `--check` tidak ada yang ditulis, keluar dengan kode 1 kalau beda. Jalankan kalau kamus di repo lama berubah.

```bash
tools/replay/record.sh /path/ke/perspective-fms bka
tools/replay/record.sh /path/ke/perspective-fms wbn --hours 2
```

Merekam satu shift simulasi dari repo lama (lewat `git archive dev`, repo lama tidak diubah, butuh Node 24) ke `testdata/replay/`. Rekaman ini kunci jawaban tes worker. File di atas 25 MB (sekarang hanya `bka-2026-11-05-DS.interp.ndjson.gz`) tidak masuk git; diunduh dari GitHub release `replay-2026-12-03` (dipublikasikan 11 Des, `make replay-data`), lalu cek dengan `shasum -a 256 -c <file>.sha256` di folder itu. Format: `testdata/replay/README.md`.
