# Parity harness

Alat ini mengirim permintaan yang sama ke backend lama (`perspective-fms`) dan backend baru (`fms-be`), lalu membandingkan jawabannya. Kalau ada beda yang tidak diizinkan, hasilnya gagal.

## Cara jalan

Backend lama harus hidup dan sudah di-seed (demo Docker di `http://localhost:3200`, atau `make dev` di repo lama).

Rekam jawaban backend lama ke `parity/out/old` (folder ini git-ignored):

```bash
go run ./cmd/parity record --base http://localhost:3200
```

Bandingkan lama dengan baru. Laporan ada di `parity/out/report.md`, perintah keluar dengan kode 1 kalau ada beda:

```bash
go run ./cmd/parity compare --old http://localhost:3200 --new http://localhost:4000
```

Cek alat ini sendiri: bandingkan backend lama dengan dirinya sendiri, hasilnya harus 0 beda.

```bash
go run ./cmd/parity compare --old http://localhost:3200 --new http://localhost:3200
```

Yang dibandingkan: kode status, header `Content-Type` (tanpa parameter) dan `Cache-Control`, dan body. Body JSON dibandingkan per field: urutan key tidak berpengaruh, `1` sama dengan `1.0`, urutan array berpengaruh. Header lain (Date, Server, header keamanan) diabaikan.

## Yang perlu diperhatikan

- Login dan percobaan salah ikut tercatat di log aktivitas demo. Case `auth-login-rate-limited` memakai username yang tidak ada (`parity.ratelimit`) supaya akun asli tidak terkunci. Batas lama: 8 percobaan per username dan IP dalam 5 menit, jadi case ini mengirim 9 kali.
- Akun yang dipakai ada di `parity/roles.yaml` (akun demo dari seed lama). Akun `developer` tidak ada di situ karena passwordnya dari env server.
- Beberapa jawaban berubah sendiri saat simulator jalan (daftar alert yang terbuka, angka unit yang aktif). Case yang dipilih sengaja yang stabil. Kalau case baru berubah antar dua panggilan ke server yang sama, jangan langsung diberi allow: pilih permintaan yang stabil (filter, rentang tanggal) dulu.

## Menambah case

Satu file `.yaml` per case di `parity/cases/` (boleh dalam subfolder). Contoh:

```yaml
name: units-list            # unik, tanpa spasi atau garis miring; jadi nama file hasil rekam
role: dispatcher            # nama di parity/roles.yaml, atau none (tanpa login)
method: GET
path: /api/units            # boleh ada spasi, mis. /api/units/ADT 108
query:                      # opsional
  hours: "24"
body:                       # opsional, dikirim sebagai JSON
  username: dispatcher
repeat: 1                   # opsional, kirim N kali dan pakai jawaban terakhir (uji rate limit)
expect_status: 200          # wajib; kalau salah satu backend menjawab status lain, itu dihitung beda
```

Field `tables` (cek isi tabel sesudah panggilan) belum didukung. Case yang mengisinya ditolak supaya tidak diam-diam dilewati.

## Allow list

Beda yang memang wajar (waktu server, id acak) ditulis di `parity/allow.yaml`, satu entri per field:

```yaml
- case_glob: health           # nama case, boleh pakai * (tidak melewati garis miring)
  json_path: $.data.ts        # $.a.b, array pakai [*], contoh $.data[*].createdAt
  rule: iso-time
  reason: jam server saat dipanggil, tidak pernah sama
```

| Rule | Artinya |
| --- | --- |
| `ignore-value` | nilai boleh beda, tapi key harus ada di kedua sisi (null dihitung ada) |
| `iso-time` | kedua nilai harus string waktu ISO 8601 yang sah |
| `uuid` | kedua nilai harus UUID yang sah |
| `prefix-until-colon` | teks sebelum `:` pertama harus sama (untuk pesan `VALIDATION`: `Data yang dikirim tidak valid (name): ...`) |

Path tanpa `[*]` yang tidak ada di kedua sisi dihitung beda, supaya aturan basi tidak lolos diam-diam. Key yang mengandung titik belum didukung di `json_path`.

## Persetujuan allow

Setiap entri baru di `allow.yaml` wajib punya `reason` dan **direview Abel** sebelum merge. Aturannya: allow itu per field, bukan per case, dan bukan jalan pintas supaya hijau. Kalau beda itu sebenarnya bug di backend baru, perbaiki backend barunya. Kalau bug ada di backend lama, tulis di `docs/QUESTIONS.md` dan tiru dulu (aturan di `CLAUDE.md`).
