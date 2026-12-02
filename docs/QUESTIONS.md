# Pertanyaan untuk Abel

Sumber: `docs/DESIGN.md` bagian 12. Bug yang ketemu di backend lama juga dicatat di sini: disalin apa adanya, diperbaiki setelah parity, atas keputusan Abel.

## Terbuka

- Q-1: tanggal PoC yang pasti dan modul apa saja yang wajib ada.
- Q-2: merek dan protokol GPS. Dibutuhkan sekitar 15 Desember untuk `cmd/ingest`.
- Q-4: data peta site asli dari klien.
- Q-5: berapa lama data telemetri mentah disimpan. Bawaan: 12 bulan.

## Sudah dijawab

- Q-3 (diputuskan 2 Des): Android memakai `Authorization: Bearer`, web tetap pakai cookie, tabel sesi sama (aturan 14). Bang Kholil perlu diberi tahu.

## Keputusan yang gua ambil tanpa nanya (cek, koreksi kalau tidak setuju)

Tahap 0 dan 1 (3 Des):
- Library boleh ditambah kalau dirawat, lisensinya aman, lebih baik dari tulis sendiri, dan lulus tes (sesuai pesan lu 2 Des). Kalau salah: satu library dibuang.
- `SESSION_SECRET` dibuang: login nanti pakai token acak di database, jadi tidak perlu secret. Kalau salah: tambah satu setelan.
- Migrasi disalin dari branch `dev` perspective-fms (yang sudah di-commit), bukan dari branch yang sedang dikerjakan. Kalau ada migrasi baru di sana, tinggal salin lagi (`scripts/check-migrations.sh` memberi tahu).
- Tes "Docker mati" disimulasikan, Docker lu tidak pernah dimatikan.
- Belum ada yang di-push ke GitHub (lokal dulu, sesuai pesan lu). Akibatnya CI belum pernah jalan di GitHub; dicek saat push pertama.
- Alat pembanding merekam jawaban dari demo yang jalan di laptop lu (port 3200). Efek sampingnya: log aktivitas demo bertambah baris login. Mulai Tahap 2 pakai salinan terpisah.
- Pesan validasi diterjemahkan ke kata-kata yang sama dengan Zod lama (Indonesia dan Inggris), karena pengguna lama melihat bahasa Indonesia.
- Bahasa pesan error hanya ikut cookie `fms_lang`, sama dengan backend lama. Android menyusul di Tahap 4.
- Empat header keamanan backend lama ikut dikirim backend baru.

Tahap 2 (3 Des):
- Data GPS tetap dihapus setelah 3 hari seperti worker lama; pemadatan 7 hari baru terasa kalau masa simpan diubah (lihat Q-5).
- Data awal profil wbn: jadwal fleet dan target shift ikut digeser ke hari ini supaya tidak basi.
- Data awal diambil dari branch `dev`; diambil ulang setelah branch `feat/wbn-adt-exc-only` di-merge.
- Hasil trigonometri boleh beda di digit sangat kecil (relatif 1e-12); label, kode, dan angka yang tampil harus sama persis.

## Beda yang disengaja dengan backend lama

- B-1 (3 Des, Task 7): path `/api/...` yang tidak ada dan metode yang salah. Backend lama: path yang butuh login dijawab 401 JSON `UNAUTHORIZED` kalau belum login (middleware jalan sebelum routing), 404 halaman HTML Next.js kalau sudah login atau path publik; metode salah dijawab 405 tanpa body. fms-be: 404 JSON `NOT_FOUND` (pesan "Alamat tidak ditemukan. Periksa URL yang dipanggil.") dan 405 JSON dengan header `Allow` (kode `BAD_REQUEST`, karena tujuh kode error tetap). Status sama, body JSON karena Android butuh JSON. Setelah auth dibuat (Tahap 2), path yang tidak ada di luar prefix publik harus dijawab 401 dulu bagi yang belum login, supaya sama dengan lama. Perlu dicatat di harness parity sebagai beda yang diizinkan (hanya body).
