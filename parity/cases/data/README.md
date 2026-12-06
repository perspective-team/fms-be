# Data case parity

File yang dikirim oleh case upload (`body_file` dan `multipart` di `parity/README.md`): Excel impor armada (`.xlsx`), gambar jalan (`.dxf`), foto operator, dan sejenisnya. Path di case relatif ke folder ini.

- Folder ini tidak dibaca sebagai folder case: file `.yaml` di sini diabaikan.
- Satu file boleh dipakai banyak case. Beri nama menurut isinya (`fleet-import-ok.xlsx`, `fleet-import-not-zip.xlsx`, `dxf-too-many.dxf`), bukan menurut case.
- Kedua backend menerima isi file dengan byte yang sama persis, jadi file ini adalah input, bukan hasil. Body `multipart` sendiri tidak identik antar sisi, karena batas (boundary) part dibuat acak per request.
- Jangan taruh data asli klien atau rahasia. File kecil saja (di bawah batas upload route: 2 MiB impor armada, 5 MiB DXF, 200 KiB foto, kecuali case memang menguji batas itu).
- File tidak ada atau namanya salah: `go run ./cmd/parity check` gagal dan menyebut nama filenya.
