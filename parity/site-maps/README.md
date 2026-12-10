# Fixture peta dasar parity

Isi awal folder `SITE_MAPS_DIR` kedua sisi stack parity. `make parity-reset` menyalin folder ini ke `tmp/parity/site-maps` (api baru) dan `tmp/parity/site-maps-old` (web lama, di-mount di path yang sama), setelah mengosongkan keduanya. Susunannya sama dengan folder asli: `tiles/<id>.mbtiles` (tile siap pakai, mis. `tiles/BM-0001.mbtiles`) dan `uploads/` (potongan dan file sumber upload). Baris `site_basemap` yang menunjuk tile di sini dibuat `setup_sql` case, karena reset mengosongkan tabel itu. Jangan taruh file besar: ini ikut di-commit.
