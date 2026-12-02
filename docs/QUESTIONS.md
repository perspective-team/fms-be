# Pertanyaan untuk Abel

Sumber: `docs/DESIGN.md` bagian 12. Bug yang ketemu di backend lama juga dicatat di sini: disalin apa adanya, diperbaiki setelah parity, atas keputusan Abel.

## Terbuka

- Q-1: tanggal PoC yang pasti dan modul apa saja yang wajib ada.
- Q-2: merek dan protokol GPS. Dibutuhkan sekitar 15 Desember untuk `cmd/ingest`.
- Q-4: data peta site asli dari klien.
- Q-5: berapa lama data telemetri mentah disimpan. Bawaan: 12 bulan.

## Sudah dijawab

- Q-3 (diputuskan 2 Des): Android memakai `Authorization: Bearer`, web tetap pakai cookie, tabel sesi sama (aturan 14). Bang Kholil perlu diberi tahu.

## Beda yang disengaja dengan backend lama

- B-1 (3 Des, Task 7): path `/api/...` yang tidak ada dan metode yang salah. Backend lama: path yang butuh login dijawab 401 JSON `UNAUTHORIZED` kalau belum login (middleware jalan sebelum routing), 404 halaman HTML Next.js kalau sudah login atau path publik; metode salah dijawab 405 tanpa body. fms-be: 404 JSON `NOT_FOUND` (pesan "Alamat tidak ditemukan. Periksa URL yang dipanggil.") dan 405 JSON dengan header `Allow` (kode `BAD_REQUEST`, karena tujuh kode error tetap). Status sama, body JSON karena Android butuh JSON. Setelah auth dibuat (Tahap 2), path yang tidak ada di luar prefix publik harus dijawab 401 dulu bagi yang belum login, supaya sama dengan lama. Perlu dicatat di harness parity sebagai beda yang diizinkan (hanya body).
