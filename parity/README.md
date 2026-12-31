# Parity harness

Alat ini mengirim permintaan yang sama ke backend lama (`perspective-fms`) dan backend baru (`fms-be`), lalu membandingkan jawabannya. Kalau ada beda yang tidak diizinkan, hasilnya gagal.

## Stack parity (Phase 4)

Untuk membandingkan dua backend yang kondisinya sama persis, pakai stack terpisah: `make parity-build-old parity-up`, lalu `make parity` (reset data, lalu compare lama `:3291` lawan baru `:3292`). Cara lengkap, port, dan penjaganya ada di `tools/parity/README.md`. File `parity/live-fixture.json` dibuat oleh `tools/parity/live-fixture.sh`, jangan diedit tangan.

## Cara jalan (backend lama sendiri)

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

Yang dibandingkan: kode status, header `Content-Type` (tanpa parameter), `Content-Disposition` (nama file unduhan), `Cache-Control`, `Location`, dan empat header keamanan (`X-Content-Type-Options`, `Referrer-Policy`, `X-Frame-Options`, `Permissions-Policy`), cookie yang di-set (nama, HttpOnly, Secure, SameSite, Path, dan masa hidupnya: tidak ada, dihapus, atau di-set; angkanya tidak, karena bergerak mengikuti jam; nilai cookie juga tidak, karena memang beda), dan body. Body JSON dibandingkan per field: urutan key tidak berpengaruh, `1` sama dengan `1.0`, urutan array berpengaruh. Redirect (301/302/307/308) tidak diikuti: status dan `Location`-nya yang dibandingkan. Header lain (Date, Server) diabaikan. `--base`, `--old` dan `--new` boleh memakai prefix path (mis. `http://host/v1`).

## Yang perlu diperhatikan

- Login dan percobaan salah ikut tercatat di log aktivitas demo. Case `auth-login-rate-limited` memakai username acak yang tidak ada (`parity-{{rand}}`, baru tiap run dan tiap backend) supaya akun asli tidak terkunci dan sisa hitungan dari run sebelumnya tidak berpengaruh. Batas lama: 8 percobaan per username dan IP dalam 5 menit, jadi case ini mengirim 9 kali: 8 pertama harus 401, yang ke-9 harus 429.
- Akun yang dipakai ada di `parity/roles.yaml` (akun demo dari seed lama). Akun `developer` tidak ada di situ karena passwordnya dari env server; role `developer-p` memakai user `parity-dev`. User `parity-*` dibuat `parity/accounts.sql`, dimuat `make parity-reset` ke dua database. File itu juga menyalakan login cepat: site baru mulai dengan login cepat mati, dan selama mati akun demo tidak bisa login.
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
repeat: 1                   # opsional, kirim N kali; semua jawaban disimpan dan dibandingkan satu per satu
expect_before: 401          # wajib kalau repeat lebih dari 1: status semua jawaban sebelum yang terakhir
expect_status: 200          # wajib; status jawaban terakhir. Kalau salah satu backend menjawab lain, itu dihitung beda
expect_cookie: fms_session  # opsional: cookie ini harus di-set di jawaban terakhir kedua backend
```

`{{rand}}` di dalam string body diganti token acak baru tiap kali case dikirim ke satu backend. Key yang salah ketik di file case, `roles.yaml` atau `allow.yaml` membuat load gagal (nama file dan key disebut). File `.yml` ditolak, pakai `.yaml`. Folder case yang kosong juga error.

## Role, steps, dan efek samping (harness v2)

**Role.** `parity/roles.yaml` punya dua jenis. `kind: control` (default) memakai `username` dan `password`, login sekali lewat `POST /api/auth/login` lalu cookie dipakai ulang. `kind: tablet` memakai `unit`, `operator` dan `pin` (dari `data/master/units.json` dan `operators.json` repo lama, `pin_demo`). Role tablet login lewat `POST /api/tablet/login` di awal setiap case dengan cookie jar baru, jadi tiap case mulai dari sesi tablet yang segar. Satu role tablet per kelompok case: `tablet-a` sampai `tablet-m` (tiap role unit dan operatornya sendiri, supaya satu kelompok tidak mengubah jawaban kelompok lain). `tablet-closed` dipakai satu case yang membuat trigger lewat `setup_sql` supaya sesi langsung tertutup (untuk 401 sesi tertutup). Operator OPR-1011 sampai OPR-1014 sengaja tidak dipakai role mana pun: itu jatah case PIN (cooldown), OPR-1030 dan OPR-1031 jatah case foto. Role control `deactivated` dan `role-changed` (user `parity-off2` dan `parity-role2`) dibuat oleh `setup_sql` satu case masing-masing (`auth-session-*-stream`): trigger di `audit_log` mengubah user begitu role login, jadi cookie sah tapi baris `app_user` tidak. `parity-reset` mengisi ulang `app_user` dan menghapus keduanya. Dua role control lain dibuat dengan cara yang sama untuk case Fase 5: `no-access` (user `parity-noacc`, role di luar enam role bawaan, jadi peta akses tidak punya key untuknya dan setiap cek akses menjawab 403) dan `developer-p` (user `parity-dev`; stack parity tidak punya akun developer karena `DEVELOPER_PASSWORD` kosong, jadi tiap case yang memakainya membuat user itu lewat `setup_sql`). `parity-reset` menghapus keduanya juga. Tambah role baru kalau perlu. Role `none` tetap tanpa sesi, tapi langkah-langkah dalam satu case berbagi satu cookie jar sementara.

**Satu request, banyak langkah, atau SSE.** Satu case berisi tepat salah satu dari: `method` + `path` (bentuk lama, boleh `repeat`), `steps`, atau `sse`.

```yaml
name: p2h-twice
role: tablet-a
steps:                      # satu sesi (cookie) untuk semua langkah, status tiap langkah wajib
  - method: POST
    path: /api/tablet/p2h
    body: { items: {}, hm: 15800 }
    expect_status: 200
  - method: POST
    path: /api/tablet/p2h
    headers: { X-FMS-Client: android }   # opsional
    body: { items: {}, hm: 15800 }
    expect_status: 409
tables: [p2h_report]        # isi tabel dibandingkan setelah case (lihat bawah)
setup_sql:                  # jalan di kedua database sebelum case (juga sebelum login role tablet)
  - "DELETE FROM p2h_report"
redis_setup:                # jalan di kedua Redis sebelum case; parity-reset berikutnya mengembalikan jam
  - [HSET, "sim:clock", simTime, "2026-11-05T22:30:00.000Z"]
redis_keys: ["tablet:seen:*"]   # nilai key yang cocok dibandingkan
```

**Efek samping.** Kalau `--old-db/--new-db` dan `--old-redis/--new-redis` diberikan (lihat Cara jalan), tiap case juga membandingkan apa yang diubahnya, mulai dari sesudah login role:

- Stream `evt:ops` dan `mapconv:jobs`: entri baru sesudah id terakhir sebelum case, per stream, dibandingkan sebagai JSON dari field `d` (konstanta `StreamDataField` di `internal/realtime/channels.go`). `mapconv:jobs` diisi `POST /api/site/basemaps/{id}/complete` (`{"basemapId":"BM-0001"}`); tidak ada mapconv di stack parity, jadi job tidak diproses. Path beda: `redis:evt:ops $[0].type`, `redis:mapconv:jobs $[0].basemapId`.
- Pesan di `<site>:ui:events`, `<site>:ui:unit:*` dan `<site>:cmd:sim`: satu PSUBSCRIBE per sisi (pola `*ui:events` dan seterusnya, jadi awalan site ikut), dibuka sebelum case pertama, dibandingkan per channel sesuai urutan sebagai JSON. Nama channel di `allow.yaml` memakai awalan site (`bka:ui:events`).
- Nilai key di `redis_keys` (string, hash, list, set; TTL tidak dibandingkan).
- `tables: [nama]`: isi tabel (semua kolom kecuali yang tertulis untuk tabel itu di `parity/tables.yaml` beserta alasannya, urut primary key, waktu dalam UTC) dibandingkan lama lawan baru. Tabel yang tidak ada adalah error, bukan "kosong sama kosong". Kolom yang berisi `now()` dan tidak bisa sama dicatat per tabel di `parity/tables.yaml` dengan alasan. Sekarang: `audit_log.ts`, `app_user.created_at` (user yang dimasukkan `setup_sql` case `auth-session-*`), `dispatch_order.created_at`, `site_setting.updated_at`, `unit.created_at`, `unit.updated_at`, `operator.updated_at`, `operator.photo_updated_at`, `operator.pin_hash` (bcrypt dengan salt acak, jadi dua hash dari PIN yang sama tidak pernah sama), lalu dari gelombang 3 Fase 5: `route.created_at`, `role.updated_at`, serta `created_at` dan `updated_at` di `road_segment`, `road_node` dan `road_point` (baris seed dibuat di detik yang beda di dua database). Semuanya disetujui Abel 7 Des. Tambahan catch-up yang belum disetujui Abel (`docs/QUESTIONS.md`): `geofence.created_at` dan `geofence.updated_at` (T25 editor geofence, T27 Demo Panel), `site_overlay.created_at` (C4b), `site_basemap.created_at` dan `site_basemap.updated_at` (C4a).
- Bagian yang kosong di kedua sisi tidak dibandingkan.

Hanya host lokal dan bukan port dev (5433, 6380, 6390) yang diterima untuk flag database dan Redis, karena `setup_sql` dan `redis_setup` menjalankan perintah apa adanya. Case yang memakai `setup_sql`, `tables`, `redis_setup`, `redis_keys` atau `sse.publish` ditolak sebelum request pertama kalau flag-nya tidak ada, dan `record` menolaknya (record hanya kirim request).

**SSE.**

```yaml
name: stream-clock
role: dispatcher
expect_status: 200          # status respons stream (401 kalau tanpa sesi: dibandingkan seperti biasa)
sse:
  path: /api/stream
  read_events: 3            # berapa event data yang dibaca (wajib, minimal 1)
  timeout_ms: 5000          # default 5000, maksimal 15000; kurang dari read_events dalam waktu itu adalah error
  read_events_before_publish: 1   # 0 (default): publish 100 ms setelah stream terbuka; N: sesudah event data ke-N (maksimal read_events)
  publish:
    - channel: ui:events
      message: '{"type":"clock","data":{"simTime":"2026-11-05T01:00:00.000Z","speed":1,"paused":true}}'
```

Stream dibuka di kedua sisi, lalu baris-barisnya dibandingkan: baris `retry:` dan komentar selain `: ping` apa adanya, isi `data:` sebagai JSON. `: ping` dibuang karena jumlahnya bergantung waktu. Hasilnya satu array (`$[0]` retry, dst.) yang bisa diberi allow seperti body.

**Handler dan gate.** `parity/handlers.yaml` adalah daftar 201 handler repo lama `6c092b5` (30 Des; sebelumnya 172 dari `2258cc9e` pada 25 Des: plus `GET /api/brand/{file}` dan `GET /api/map/site/{file}`; sebelumnya 170 dari `cb54d43` pada 12 Des, dengan `POST /api/site/road-nodes` dan `PATCH /api/site/road-nodes/{id}`; sebelumnya 168 handler dari `09a6923` pada 7 Des; rencana Fase 5 masih menghitung 150, selisih 18 adalah handler baru di `dev` lama, lihat `docs/QUESTIONS.md` D-P5-10) (`METHOD /api/path/{param}`) dengan tanda `session` (butuh login), `body` dan `query` (baca body atau punya query wajib). File ini dibuat, bukan ditulis tangan:

```bash
tools/parity/handlers.sh ../perspective-fms > parity/handlers.yaml
```

Skrip membaca route `apps/web/src/app/api` di ref `dev` lewat `git archive` (butuh Node 24) dan menebak tanda dari kode route dan controller (dua tingkat). Tebakan untuk daftar gate Phase 4 sudah dicek; untuk handler lain, cek dulu sebelum jadi syarat. Tanda `session` juga true untuk path di luar daftar publik (`PROXY_PUBLIC` di `tools/parity/handlers.mjs`), karena proxy menjawab 401 sebelum controller jalan. `POST /api/auth/logout` dan `GET /api/map/tiles/{id}/{z}/{x}/{y}` memang `session: false`: tanpa sesi logout menjawab 200 dan tile 404. Tiap request dalam setiap case harus cocok tepat satu handler (segmen literal menang atas `{param}`), kalau tidak load gagal.

`--gate '<glob>[,<glob>]'` (`*` cocok apa saja termasuk `/`, mis. `* /api/tablet/*,POST /api/auth/*`): exit 1 kecuali setiap handler yang cocok punya case lulus berstatus 2xx; case 401 yang lulus kalau butuh sesi; case 400 yang lulus kalau baca body atau punya query wajib; dan tidak ada case handler itu yang beda atau error. `--gate` ditolak kalau `--old-db`/`--new-db` atau `--old-redis`/`--new-redis` tidak diberikan, karena gate tanpa efek samping lulus tanpa memeriksa tabel, `evt:ops` dan pub/sub; tanpa flag itu `report.md` menulis "Efek samping: tidak dibandingkan". Efek yang masuk di antara dua case atau sesudah case terakhir dilaporkan sebagai beda ("arrived after case `<nama case>` finished"; case terakhir: hasil `after-last-case`). Glob yang tidak cocok handler apa pun juga gagal. `POST /api/settings/site-profile` tidak bisa lulus gate (lama selalu 409, D-P5-6; di fms-be sudah dihapus), jadi jangan masukkan ke glob. `report.md` punya tabel per handler (jumlah case, status yang tercakup oleh case lulus, lulus, gagal, atau belum tercakup) dan alasan gate gagal.

## File, Excel dan cek offline (harness v3)

**Body selain `body`.** Satu request (atau satu langkah di `steps`) boleh memakai paling banyak satu dari `body`, `body_file` dan `multipart`. Dua sekaligus membuat load gagal.

```yaml
name: fleet-import-ok
role: admin
method: POST
path: /api/fleets/import
multipart:                  # satu part file per field; nama file part = nama dasar file
  file: fleet-import-ok.xlsx    # path relatif ke parity/cases/data/
expect_status: 200
```

- `body_file: <path>`: isi file dikirim apa adanya sebagai body (juga biner, lihat bagian peta dasar). `Content-Type` hanya dari `headers` (tidak ditebak), mis. `headers: { Content-Type: application/dxf }`.
- `multipart: {<field>: <path>}`: body `multipart/form-data`, urutan part menurut nama field. `Content-Type` part dari ekstensi: `.xlsx` tipe spreadsheet (`application/vnd.openxmlformats-officedocument.spreadsheetml.sheet`), `.dxf` `application/dxf`, selain itu `application/octet-stream`. `Content-Type` request (dengan boundary) dibuat otomatis.
- Semua path relatif ke `parity/cases/data/` (lihat `parity/cases/data/README.md`). Path yang keluar dari folder itu (`..`, path absolut) atau file yang tidak ada membuat load gagal, nama filenya disebut. Folder `data/` tidak dibaca sebagai folder case.

**Excel.** Kalau `Content-Type` jawaban di kedua sisi adalah tipe spreadsheet di atas, body tidak dibandingkan byte per byte (isi zip memuat waktu pembuatan) tapi lewat `CompareXLSX` (keputusan D-P5-3): nama dan urutan sheet (path `xlsx.sheets`) dan per sel nilai mentah beserta tipenya (string, number, bool, date, error; path `xlsx.<sheet>!<sel>`, contoh `xlsx.Sheet1!B5` dengan `12 (number)` lawan `12 (string)`). Gaya, lebar kolom, font, merge, freeze pane dan metadata tidak dibandingkan. Sel dengan nilai kosong dianggap kosong apa pun tipenya. Angka dibandingkan sebagai angka dengan toleransi relatif 1e-9 (`1` sama dengan `1.0`; serial tanggal dari dua penulis bisa beda di digit terakhir). Merge dilepas sebelum dibaca, jadi sel yang tertutup merge dibaca apa adanya, bukan sebagai isi sel kiri atas. Allow list belum berlaku untuk body Excel. Satu sisi saja yang Excel: `Content-Type` beda dan body dibandingkan sebagai teks biasa.

**Header unduhan.** `Content-Disposition` ikut dibandingkan (nama file Excel).

**Cek offline.** `go run ./cmd/parity check [--cases dir]` memuat roles, handlers, tables, allow list dan semua case beserta file datanya tanpa jaringan dan tanpa stack. Gagal kalau ada case yang tidak cocok handler mana pun, role tidak dikenal, file data hilang, atau dua jenis body. Hasilnya satu baris per handler yang punya case: jumlah case dan mana dari `2xx`, `401`, `403`, `400` yang diharapkan case-case itu (`y` ada, `-` tidak), lalu ringkasan `N case(s) ok, M of 201 handler(s) have a case` (31 Des, `6c092b5`: 1087 case, 201 dari 201; 26 Des, catch-up `2258cc9e`: 1025 case, 172 dari 172). Pakai ini sebelum menyerahkan case baru; yang menjalankan `make parity` tetap controller.

## Peta dasar: upload biner, tile, body kosong (C5)

**Upload potongan biner.** `body_file` mengirim byte file apa adanya (boleh bukan UTF-8), `Content-Type` dari `headers`. Satu upload penuh adalah satu case `steps`; id (`BM-0001`, ...) sama di kedua sisi karena reset mengosongkan `site_basemap` dan mengulang sequence-nya.

```yaml
name: site-basemaps-upload-ok
role: admin
steps:
  - method: POST
    path: /api/site/basemaps
    body: { name: Pit utara, sourceName: pit.tif, sourceBytes: 1234 }
    expect_status: 200
  - method: PUT
    path: /api/site/basemaps/BM-0001/parts/1
    body_file: site-maps/pit.tif          # parity/cases/data/site-maps/pit.tif
    headers: { Content-Type: application/octet-stream }
    expect_status: 200
  - method: POST
    path: /api/site/basemaps/BM-0001/complete
    expect_status: 200                    # XADD mapconv:jobs ikut dibandingkan (efek samping)
tables: [site_basemap, audit_log]
```

Body di atas hanya contoh bentuk; field dan status asli ikut kode lama. Potongan lebih dari 8 MiB untuk `PART_TOO_BIG` adalah file data juga (jangan di-commit kalau besar; pertimbangkan cek `Content-Length` lewat `headers`).

**Jawaban biner.** Body dianggap biner kalau `Content-Type` `image/*` (tile `image/webp`) atau `application/octet-stream`, atau byte-nya bukan UTF-8 di salah satu sisi. Body biner dibandingkan lewat SHA-256: beda ditulis di path `body` sebagai `sha256:<hex> (<n> bytes)`, byte-nya tidak pernah dicetak, dan `record` menyimpan teks yang sama. `Content-Type` tetap dibandingkan sebagai header sendiri (`header.Content-Type`). Allow list tidak berlaku untuk body biner. Tile satu sisi, JSON error sisi lain: beda `header.Content-Type` dan `body` (JSON ditulis sebagai teks).

**Body kosong.** 204, dan 401/404 tile tanpa body, sama kalau kedua sisi kosong (spasi saja dihitung kosong). Kosong di satu sisi saja: beda `body` dengan `<empty>` dan alasan `body empty on one side only`.

**Folder peta.** Tile fixture ditaruh di `parity/site-maps/tiles/<id>.mbtiles` (lihat `parity/site-maps/README.md`), baris `site_basemap`-nya dibuat `setup_sql` case. Tiap sisi punya salinan sendiri dengan `SITE_MAPS_DIR` yang sama (`tools/parity/README.md`).

## Menjalankan dengan efek samping

```bash
go run ./cmd/parity compare --site bka \
  --old http://localhost:3291 --new http://localhost:3292 \
  --old-db "postgres://fms:fms_dev_pw@127.0.0.1:5442/fms_parity_ms_old?sslmode=disable&search_path=bka,public" \
  --new-db "postgres://fms:fms_dev_pw@127.0.0.1:5442/fms_parity_ms_new?sslmode=disable&search_path=bka,public" \
  --old-redis redis://127.0.0.1:6393/1 --new-redis redis://127.0.0.1:6394/1 \
  --gate '* /api/tablet/*,POST /api/auth/*,GET /api/auth/me,GET /api/stream'
```

Lewat make, gate diberikan dengan variabel `PARITY_GATE` (diteruskan sebagai `--gate`): `make parity PARITY_GATE='POST /api/auth/*,GET /api/auth/*,GET /api/stream,* /api/tablet/*'`. Hasil Task 13b (6 Des): 226 case, bagian "Gate" di `report.md` tertulis "Lulus" untuk 24 dari 24 handler, dua kali dari `make parity-reset` yang segar. Perintah tetap keluar dengan kode 1 karena 8 case contoh dari handler yang belum diport (units, alerts, materials, master, access; Go menjawab 404) beda: `access-list-forbidden`, `alerts-list`, `master-delay-codes-list`, `master-quick-messages-list`, `materials-list`, `units-list`, `unit-detail-found`, `unit-detail-not-found`. Itu catatan Task 13b. Sesudah gelombang 2 Fase 5 tinggal 5 case yang beda (access, alerts, units): `access-list-forbidden`, `alerts-list`, `units-list`, `unit-detail-found`, `unit-detail-not-found`. Hasil gerbang gelombang 2 (Task 14, 7 Des, image lama dari `f185bc0`): 621 case, gate "Lulus" untuk 86 handler (62 gelombang 2 plus 24 Fase 4) dua kali dari reset segar, dengan 5 beda di case contoh itu. Gelombang 3 mengport handler units, alerts dan access, dan kelima case contoh itu dihapus (diganti case di `units/`, `alerts/`, `access/`); di `parity/cases/sample/` tinggal 4 case auth. Jadi `make parity` sesudah gelombang 3 tidak lagi punya beda bawaan dari case contoh (keputusan kode keluar: Q-P4-5). Hasil gerbang gelombang 3 (Task 23, 8 Des, image lama `09a6923`): 906 case, lama lawan lama kedua 0 beda; lama lawan Go 13 beda, semuanya milik catch-up C1/C2 (`dispatch-order-create-bad-kind*`: kind baru; 11 case tablet: `assignment.dumpOverridden`/`pending` di `GET /api/tablet/state`). Dengan glob penuh gate gagal di 11 handler itu plus `GET /api/tablet/map` (belum diport, C4a); dengan 12 handler itu dikeluarkan gate "Lulus" untuk 123 handler. Sesudah itu C1 dan C4a sudah digabung (`feat/p5-catchup-int`), dan C2 juga sudah digabung. Gerbang akhir (T28/T29, 10 Des, sesudah merge C2): `make parity PARITY_GATE='* /api/*'` menghasilkan "1015 case(s), 0 with diffs", gate "Lulus" untuk 168 dari 168 handler. Catch-up ke lama `2258cc9e` (26 Des, image `fms-parity-old-web:2258cc9e`, isi sama dengan `dev` lama `f32ebee`): "1025 case(s), 0 with diffs"; gate cuma menulis `POST /api/settings/site-profile: no 2xx case` (handler itu selalu 409, jadi baris ini diterima, lihat di atas). Catch-up ke lama `6c092b5` (31 Des): 1087 case, 0 beda, gate `Lulus` untuk 201 dari 201 handler.

**Site.** Path di case ditulis tanpa site (`/api/units`). `--site bka` menaruh `/bka` di depannya, kecuali path yang memang tanpa site (`/api/auth/*`, `/api/sites`, `/api/users`, ...), dan membuat `publish` memakai channel `bka:...`. Tabel tanpa nama schema = schema site; tabel pusat ditulis lengkap (`core.audit_log`, `core.role_access`). `redis_keys` dibaca di nomor Redis site dan juga di nomor 0 (key-nya muncul sebagai `0/<key>`).

Flag lain: `--handlers` dan `--tables` (default `parity/handlers.yaml` dan `parity/tables.yaml`). Pasangan `--old-db`/`--new-db` dan `--old-redis`/`--new-redis` harus lengkap berdua. Satu pasangan saja boleh (tanpa `--gate`); `report.md` lalu menulis bagian mana yang tidak dibandingkan. `make parity` sudah memakai keempat flag itu (database dan Redis stack parity).

Case di `parity/cases/{auth,tablet,stream}/` (226 case) membuat sesi tablet dan control: jalankan hanya di stack parity dengan jam yang di-pin, bukan di demo. Status yang diharapkan (misal login 200 lewat operator crew A, atau jendela login awal shift) bergantung pada jam itu, jadi cek dulu di stack. Case `zz-*` dan `zzz-clock-restore` memajukan `sim:clock` lewat `redis_setup`. Case diurutkan menurut nama (`LoadCases`), jadi nama berawalan `zz` jalan paling akhir; `zzz-clock-restore` mengembalikan jamnya, jangan ganti namanya. Satu run penuh `make parity` lama, sekitar 5 sampai 7 menit. Case gelombang 2 Fase 5 ada di `parity/cases/{dispatch,reports-read,operators,breakdowns,chat,settings,shifts,materials,master}/`. Folder itu juga memakai `setup_sql`, `tables` dan role `no-access` serta `developer-p`, jadi jalankan hanya di stack parity juga. Case gelombang 3 ada di `parity/cases/{fleets,routes,units,alerts,reports-excel,access,roads,road-signs}/` (290 case). Banyak yang menulis data (fleet, rute, alert, tindakan korektif, hak akses, jalan, rambu, impor DXF), jadi sama: hanya di stack parity, tidak pernah di demo. Yang perlu diingat:

- Urutan folder penting. `access/` jalan pertama; `access-07-save` dan `access-08-restore` mengembalikan hak akses. Case yang butuh versi tertentu memasukkan baris audit penanda dengan id tetap (`990001` sampai `990004`), supaya dua database sama walau counter identitasnya beda.
- `alerts-99-cleanup` menghapus baris alert dari id 910000 dan semua tindakan korektif, `road-signs-zzz-cleanup` menghapus titik `source='dxf'` (rambu dan STA hasil impor DXF) dan baris audit; rambu buatan API dihapus case-nya sendiri. Jangan ganti namanya: dua-duanya harus jalan terakhir di foldernya.
- Nama batch impor DXF memakai jam dinding tiap backend, jadi `road-signs-import-rows` dan `road-signs-zy-block-memory-import` butuh tiga entri allow (`$.data.batch`, `road_point` `$[*].props.batch`, `audit_log` `$[*].data.batch`). Disetujui Abel 7 Des, ditulis di `parity/allow.yaml` saat gerbang Task 23 (8 Des).
- Field biasa di form multipart (misal `epsg`) tidak bisa dikirim lewat `multipart:` (hanya file). Case DXF memakai `body_file` dengan body multipart mentah `dxf-form-*.multipart` (CRLF, boundary `parityb`) plus header `Content-Type` sendiri; `.gitattributes` menandai file itu `-text` supaya CRLF tidak diubah git.
- Case catch-up (C1, C2, C4a, C4b, T24, T25, T27), sama: hanya di stack parity.
  - `dispatch-assign/`: assign unit dan batal order (C1). Order 990001 dan 990002 dibuat `setup_sql`, geofence tambahan `GF-DZ-PARITY`; `zz-cleanup` (jalan terakhir di folder) membatalkan order Assign yang masih terbuka dan menghapus geofence itu.
  - `fleet-import/`: impor fleet Excel (T24). Tidak ada fleet yang tertinggal: `fleet-import-lifecycle` menghapus fleet yang dibuatnya. Folder ini urut sebelum `fleets/`, jadi `fleets-lifecycle` tetap dapat id F6.
  - `geofences/`: editor geofence (T25). `geofences-front-1` sampai `-4` dan `geofences-zone-1` sampai `-4` adalah rantai: jalan menurut urutan path di satu database, case berikutnya butuh area dari case sebelumnya, dan `-4` menghapusnya lagi. Kalau case dijalankan sendiri atau diacak, rantainya putus.
  - `site-map/`: basemap, tile dan peta site (C4a), 8 file. Tile fixture dari `parity/site-maps/tiles/BM-9001.mbtiles`.
  - `site-overlays/`: overlay desain pit (C4b). `site-overlays-lifecycle-b` bergantung pada `-a-create` (urutan nama); setup mengulang `site_overlay_seq` supaya id mulai `OV-0001`.
  - `tablet-assign/`: override dump di `GET /api/tablet/state`, ack, dan event `site_changed` basemap/overlay di stream tablet (C2), 5 file. `zz-cleanup` jalan terakhir di folder.
  - `zz-demo/`: Demo Panel (T27), jalan paling akhir karena reset demo mengubah banyak tabel. Termasuk `demo-i2-run-fleet-in-use` dan `demo-zz-restore`; `demo-h` mengatur kecepatan sim 0.0002.
- Beberapa perilaku hanya dites di Go, tidak di parity, karena cache graf jalan (cek ulang tiap 5 detik per proses) membuat case yang mengubah jaringan jalan tidak stabil: rute `NO_ROUTE` dan `ROUTE_ROAD_INACTIVE`, jalan yang memecah ruas seed, `ROAD_USED`.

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
| `ignore-value` | nilai boleh beda, tapi key harus ada di kedua sisi dan jenisnya sama (string, angka, bool, null). Ditolak (jadi beda) kalau menunjuk object atau array: tunjuk field di dalamnya |
| `iso-time` | kedua nilai harus string waktu ISO 8601 yang sah dengan bentuk sama (angka boleh beda, tapi `.683Z` lawan `Z` gagal, dan zona `+08:00` lawan `+07:00` juga gagal) |
| `uuid` | kedua nilai harus UUID yang sah dengan huruf besar atau kecil yang sama |
| `prefix-until-colon` | teks sebelum `:` pertama harus sama (untuk pesan `VALIDATION`: `Data yang dikirim tidak valid (name): ...`) |
| `number-close` | dua angka yang bedanya cuma pembulatan (relatif 1e-9), misalnya jumlah detik yang dijumlahkan dengan urutan lain |

Entri punya field `source` (`body` default, `redis` untuk stream `evt:ops` dan `mapconv:jobs`, pesan pub/sub dan key, `table` untuk isi tabel) dan `channel` (wajib kalau source `redis` atau `table`, supaya satu entri tidak diam-diam berlaku untuk semuanya; untuk `redis`: nama stream, channel, atau key, mis. `evt:ops`, `ui:events`; untuk `table`: nama tabel). Path `redis` dan `table` dihitung dari array untuk `evt:ops`, pesan pub/sub dan tabel: `$[0].n` untuk pesan pertama, `$[*].ts` untuk kolom `ts` semua baris. Untuk key dari `redis_keys`, `channel` adalah nama key dan path dihitung dari nilai key itu sendiri (hash: `$.field`, list: `$[0]`). Item SSE ikut `body`.

Path tanpa `[*]` yang tidak ada di kedua sisi dihitung beda, supaya aturan basi tidak lolos diam-diam. Key yang mengandung titik belum didukung di `json_path`. Kalau ada entri yang `case_glob`-nya tidak cocok dengan case mana pun di run itu, harness menulis peringatan.

## Persetujuan allow

Setiap entri baru di `allow.yaml` wajib punya `reason` dan **direview Abel** sebelum merge. Aturannya: allow itu per field, bukan per case, dan bukan jalan pintas supaya hijau. Kalau beda itu sebenarnya bug di backend baru, perbaiki backend barunya. Kalau bug ada di backend lama, tulis sebagai issue berlabel `question` (skill `catat`) dan tiru dulu (aturan di `CLAUDE.md`, Definition of done).
