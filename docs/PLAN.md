# Rencana kerja fms-be

Tiap fase punya gerbang. Fase berikutnya mulai setelah gerbang lulus. Sumber: `docs/DESIGN.md` bagian 10.

| Fase | Isi | Gerbang | Rencana |
| --- | --- | --- | --- |
| 0 | Repo, `make setup`, `make dev`, CI, Docker image, config, logging, apperr, kerangka Huma | Clone baru: `make setup` lalu `make dev` jalan; `make check` hijau | [plans/2026-12-02-phase-0-1-foundation.md](superpowers/plans/2026-12-02-phase-0-1-foundation.md) |
| 1 | Kerangka parity harness yang jalan terhadap backend lama | Harness merekam respons lama untuk 10 handler contoh | [plans/2026-12-02-phase-0-1-foundation.md](superpowers/plans/2026-12-02-phase-0-1-foundation.md) |
| 2 | Migrasi, TimescaleDB, sqlc, seed (bka, wbn), `mining`/`shift`/`geo` | Semua test vector hasil ekspor lulus | [plans/2026-12-03-phase-2-data-domain.md](superpowers/plans/2026-12-03-phase-2-data-domain.md). **Status: selesai, review akhir bersih** (30.833 case di 8 file lulus di arm64 dan amd64; bukti di `docs/PROGRESS.md`) |
| 3 | Pipeline worker dan detektor | Parity replay worker lulus; `sim-check` cocok | [plans/2026-12-03-phase-3-worker.md](superpowers/plans/2026-12-03-phase-3-worker.md). **Status: selesai, gerbang lulus 5 Des** (lokal, belum di-push). Replay bka satu shift penuh 0 beda, wbn 2 jam 0 beda, crash replay hanya beda yang sudah didokumentasikan, golden CI `worker-replay` 0 beda; bukti di `docs/PROGRESS.md`. Sisa kecil di `docs/TODO.md` bagian Fase 3, bug lama yang disalin di `docs/QUESTIONS.md` |
| 4 | Auth, SSE hub, endpoint tablet, `openapi.json` untuk Bang Kholil | Handler tablet 100% parity | [plans/2026-12-05-phase-4-auth-sse-tablet.md](superpowers/plans/2026-12-05-phase-4-auth-sse-tablet.md). **Status: kode selesai, gerbang lulus 6 Des** (lokal, belum di-push; cabang `feat/phase-4`): Task 11 dan 12 (`openapi.json`, panduan Android, cek CI) dan 13b (226 case, 24 dari 24 handler, `make parity PARITY_GATE=...` Lulus dua kali dari reset segar). Tinggal review akhir cabang. Push dan PR menunggu Abel. Gerbang: 24 handler (3 auth, 20 tablet, 1 SSE control room) lulus parity; `make parity` polos tetap keluar dengan kode 1 karena 8 case contoh handler Fase 5 belum diport (Q-P4-5) |
| 5 | Domain sisanya (dispatch, alerts, breakdowns, chat, fuel, production, safety, reports + Excel, site editor, master, settings, access, activity, demo) | 150 dari 150 handler lulus parity | belum ditulis |
| 6 | `fms-fe`: salin web app, buang API dan modul server, proxy `/api` ke `fms-be`, betulkan 2 halaman yang baca DB langsung | Suite e2e yang ada lulus terhadap `fms-be` | belum ditulis |
| 7 | Load test 300 unit / 350 koneksi, backup dan restore, runbook server | Target tercapai, runbook di-review | belum ditulis |

Target: 14 Desember 2026. Yang belum lulus parity sampai tanggal itu tidak dipakai; `perspective-fms` tetap sistem yang berjalan. Fase 4 sendiri sekitar 15 task dan Fase 5 sampai 7 masih ada, jadi 14 Des realistis hanya untuk Fase 4 (tablet dan auth bisa dipakai Android); tanggal untuk Fase 5 sampai 7 menunggu keputusan Abel (Q-P4-3 di `docs/QUESTIONS.md`).
