# Rencana kerja fms-be

Tiap fase punya gerbang. Fase berikutnya mulai setelah gerbang lulus. Sumber: `docs/DESIGN.md` bagian 10.

| Fase | Isi | Gerbang | Rencana |
| --- | --- | --- | --- |
| 0 | Repo, `make setup`, `make dev`, CI, Docker image, config, logging, apperr, kerangka Huma | Clone baru: `make setup` lalu `make dev` jalan; `make check` hijau | [plans/2026-12-02-phase-0-1-foundation.md](superpowers/plans/2026-12-02-phase-0-1-foundation.md) |
| 1 | Kerangka parity harness yang jalan terhadap backend lama | Harness merekam respons lama untuk 10 handler contoh | [plans/2026-12-02-phase-0-1-foundation.md](superpowers/plans/2026-12-02-phase-0-1-foundation.md) |
| 2 | Migrasi, TimescaleDB, sqlc, seed (bka, wbn), `mining`/`shift`/`geo` | Semua test vector hasil ekspor lulus | [plans/2026-12-03-phase-2-data-domain.md](superpowers/plans/2026-12-03-phase-2-data-domain.md). **Status: selesai, review akhir bersih** (30.833 case di 8 file lulus di arm64 dan amd64; bukti di `docs/PROGRESS.md`) |
| 3 | Pipeline worker dan detektor | Parity replay worker lulus; `sim-check` cocok | [plans/2026-12-03-phase-3-worker.md](superpowers/plans/2026-12-03-phase-3-worker.md). **Status: selesai, gerbang lulus 5 Des** (lokal, belum di-push). Replay bka satu shift penuh 0 beda, wbn 2 jam 0 beda, crash replay hanya beda yang sudah didokumentasikan, golden CI `worker-replay` 0 beda; bukti di `docs/PROGRESS.md`. Sisa kecil di `docs/TODO.md` bagian Fase 3, bug lama yang disalin di `docs/QUESTIONS.md` |
| 4 | Auth, SSE hub, endpoint tablet, `openapi.json` untuk Bang Kholil | Handler tablet 100% parity | [plans/2026-12-05-phase-4-auth-sse-tablet.md](superpowers/plans/2026-12-05-phase-4-auth-sse-tablet.md). **Status: sedang jalan** (cabang `feat/phase-4`, 5 Des): Task 1, 2, 2P, 3, 4, 5, 6, 7a, 7b, 7c, 8 (tablet: units, roster, photo roster, login, logout, photo; belum diparity-kan, itu 13b), 9 (alur kerja tablet: p2h, fit-check, shift-end, status, start-work, breakdown, messages, ack, shift-summary; belum diparity-kan, itu 13b), 10 (`/api/tablet/state` dan `/api/tablet/stream`; belum diparity-kan, itu 13b), 13a selesai (13a: 226 case parity ditulis dan dicek lawan web lama kedua, gerbang penuh menyusul di 13b; 6: `/api/auth/login`, `/api/auth/logout`, `/api/auth/me` dan `/api/stream` sudah jalan). Gerbang: 24 handler (3 auth, 20 tablet, 1 SSE control room) lulus parity |
| 5 | Domain sisanya (dispatch, alerts, breakdowns, chat, fuel, production, safety, reports + Excel, site editor, master, settings, access, activity, demo) | 150 dari 150 handler lulus parity | belum ditulis |
| 6 | `fms-fe`: salin web app, buang API dan modul server, proxy `/api` ke `fms-be`, betulkan 2 halaman yang baca DB langsung | Suite e2e yang ada lulus terhadap `fms-be` | belum ditulis |
| 7 | Load test 300 unit / 350 koneksi, backup dan restore, runbook server | Target tercapai, runbook di-review | belum ditulis |

Target: 14 Desember 2026. Yang belum lulus parity sampai tanggal itu tidak dipakai; `perspective-fms` tetap sistem yang berjalan.
