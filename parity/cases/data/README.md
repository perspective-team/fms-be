# Data case parity

File yang dikirim oleh case upload (`body_file` dan `multipart` di `parity/README.md`): Excel impor armada (`.xlsx`), gambar jalan (`.dxf`), foto operator, dan sejenisnya. Path di case relatif ke folder ini.

- Folder ini tidak dibaca sebagai folder case: file `.yaml` di sini diabaikan.
- Satu file boleh dipakai banyak case. Beri nama menurut isinya (`fleet-import-ok.xlsx`, `fleet-import-not-zip.xlsx`, `dxf-too-many.dxf`), bukan menurut case.
- Kedua backend menerima isi file dengan byte yang sama persis, jadi file ini adalah input, bukan hasil. Body `multipart` sendiri tidak identik antar sisi, karena batas (boundary) part dibuat acak per request.
- Jangan taruh data asli klien atau rahasia. File kecil saja (di bawah batas upload route: 2 MiB impor armada, 5 MiB DXF, 200 KiB foto, kecuali case memang menguji batas itu).
- File tidak ada atau namanya salah: `go run ./cmd/parity check` gagal dan menyebut nama filenya.

File yang ada sekarang, per kelompok:

- `alert-*.json`, `corrective-*.json`: body alert dan tindakan korektif tepat di batas panjang (catatan 500 dan 501 huruf, assignee 81, judul, PIC, deskripsi kepanjangan), dipakai `parity/cases/alerts/`.
- `*-not-json.txt`, `json-broken.txt`: body yang bukan JSON (400 `BAD_REQUEST`).
- `photo-*`: foto operator (ok, terlalu besar, tipe salah).
- `mini.dxf` (byte sama dengan fixture tes lama), `dxf-near-site.dxf` (potongan `data/site/sample-import.dxf`), `dxf-no-entities.dxf`, `dxf-too-many.dxf` (501 POINT), `not-a-dxf.dxf`: file impor rambu, dipakai `parity/cases/road-signs/`.
- `dxf-form-*.multipart`: body `multipart/form-data` mentah untuk preview impor DXF dengan field biasa `epsg` (atau tanpa file), karena `multipart:` di case hanya bisa mengirim file. Dikirim lewat `body_file` dengan header `Content-Type: multipart/form-data; boundary=parityb`. Baris dipisah CRLF; `.gitattributes` menandai `*.multipart` sebagai `-text`, jangan disimpan ulang dengan editor yang mengganti akhir baris.
