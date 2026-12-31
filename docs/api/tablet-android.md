# Panduan API tablet untuk aplikasi Android

Untuk Bang Kholil. Isinya cara aplikasi Android ngobrol dengan server FMS: login, kirim data, dengar event live, dan
cara menangani error. Daftar lengkap endpoint, isi body, dan bentuk jawaban ada di `docs/api/openapi.json`
(buka di Swagger Editor atau impor ke Postman). Dokumen ini menjelaskan aturan mainnya.

Alamat tablet sekarang per site: `https://SERVER/<site>/api/...` (contoh `/mbma/api/tablet/login`). Alamat tanpa site
(`/api/tablet/...`, `/api/map/...`) hanya jalan kalau server mengisi `LEGACY_TABLET_SITE`, selain itu 404. Token hanya
berlaku di site tempat login.

Semua contoh memakai `https://SERVER` sebagai alamat server. Simpan alamat ini di pengaturan aplikasi, jangan
ditulis mati di kode.

## 1. Ringkasan

| Hal | Aturan |
| --- | --- |
| Format | JSON, UTF-8. Waktu selalu ISO 8601 UTC, contoh `2026-12-05T02:00:00.000Z`. |
| Login | `POST /api/tablet/login` dengan header `X-FMS-Client: android`, simpan `token` dari jawaban. |
| Panggilan lain | Kirim header `Authorization: Bearer <token>`. |
| Bahasa pesan error | Header `Accept-Language: en` untuk Inggris, selain itu Indonesia. Cuma berlaku di request yang membawa Bearer atau header `X-FMS-Client: android` (login), dan tanpa cookie `fms_lang`. |
| Jawaban sukses | `{"data": ...}` |
| Jawaban gagal | `{"error": {"code": "...", "message": "..."}}` dengan status HTTP yang sesuai. |
| Event live | `GET /api/tablet/stream` (Server-Sent Events). |

## 2. Login dan token

Alurnya sama dengan tablet web:

1. Pilih unit: `GET /api/tablet/units` (tanpa login). Simpan kode unit di perangkat, contoh `DT-101`.
2. Daftar operator unit itu: `GET /api/tablet/roster?unit=DT-101` (tanpa login). Foto operator:
   `GET /api/tablet/operators/{id}/photo?unit=DT-101`.
3. Login dengan PIN:

```http
POST /api/tablet/login
Content-Type: application/json
X-FMS-Client: android

{"unitId": "DT-101", "operatorId": "OPR-1001", "pin": "1234"}
```

Jawaban sukses (200):

```json
{"data": {"unitId": "DT-101", "operator": {"id": "OPR-1001", "name": "Budi"}, "sessionId": 42, "token": "q3J...x8"}}
```

Hal penting soal token:

- `token` cuma muncul kalau ada header `X-FMS-Client: android`. Tanpa header itu server cuma memasang cookie
  (cara tablet web), dan Android tidak bisa membaca cookie itu dengan mudah.
- Simpan token di tempat aman (EncryptedSharedPreferences atau Keystore). Jangan tulis token ke log.
- Token berlaku paling lama 13 jam, dan cuma selama sesi operator itu masih terbuka. Sesi tertutup kalau operator
  menekan Shift selesai, kalau ada login baru di unit yang sama atau oleh operator yang sama di unit lain, atau
  kalau sesi habis karena timeout. Setelah itu token ditolak dengan 401.
- Login baru selalu memberi token baru. Token lama otomatis tidak berlaku.

## 3. Panggilan sesudah login

Setiap panggilan ke endpoint tablet sesudah login wajib membawa:

```http
Authorization: Bearer <token>
Accept-Language: id
```

- `Accept-Language`: cuma kode bahasa utama yang dibaca. `en`, `en-US` jadi Inggris; `id` atau yang lain jadi
  Indonesia. Ini cuma mengubah teks `message` di error, bukan `code` dan bukan data. Header ini cuma dibaca di
  request yang membawa Bearer atau header `X-FMS-Client: android`, dan tanpa cookie `fms_lang` (kalau cookie itu
  ada, cookie yang menang). Request web tanpa keduanya selalu Indonesia, apa pun `Accept-Language`-nya.
- Saat login belum ada Bearer, tapi header `X-FMS-Client: android` yang wajib di login sudah cukup: kirim
  `Accept-Language: en` di login untuk pesan error login berbahasa Inggris. Cara lama (`Cookie: fms_lang=en`)
  tetap jalan dan menang atas `Accept-Language`.
- Jangan kirim header `Authorization` saat login, juga yang kosong. Aturan bahasa melihat ada tidaknya skema
  `Bearer`, bukan token yang sah, jadi header itu bisa mengubah bahasa pesan login.
- Error 401 dari `GET /api/tablet/stream` (sebelum stream terbuka) selalu Bahasa Indonesia, apa pun headernya.
- Kalau request membawa Bearer dan cookie sekaligus, Bearer yang dipakai.

Urutan layar sesudah login (ikuti `GET /api/tablet/state`):

1. `p2h.done` masih `false`: tampilkan form P2H dari `p2h.template`, kirim `POST /api/tablet/p2h`.
2. `fitCheck.done` masih `false` dan tidak ada `breakdown`: form bugar selamat, kirim `POST /api/tablet/fit-check`.
3. Layar utama. Mulai kerja lewat `POST /api/tablet/start-work`.
4. Selesai shift: `GET /api/tablet/shift-summary` untuk dialog, lalu `POST /api/tablet/shift-end`.

### HM awal dan HM akhir

- Isian HM diisi dulu dengan HM sistem: `p2h.lastHm` di state untuk HM awal, `hmEnd` di shift-summary untuk HM akhir.
  Operator boleh menggantinya, lalu kirim angkanya di `hm`. Angka di bawah batas ditolak: `p2h.prevHm` untuk HM awal,
  HM awal sesi untuk HM akhir (kalau sesi belum punya HM awal, HM terakhir unit).
- `hm` boleh tidak dikirim, tapi jangan dikirim `null` (jawabannya 400). Tanpa `hm`, server menyimpan HM sistem.
  Shift selesai juga boleh tanpa body.
- `p2h.lastHm` dan `hmEnd` bisa `null` kalau unit belum pernah punya HM. Biarkan isian kosong, P2H dan Shift selesai
  tetap bisa dikirim.

Di `GET /api/tablet/state`, `assignment` untuk truk yang punya fleet juga membawa `dumpOverridden` (true kalau area
dump truk ini diganti dispatcher, beda dari area dump fleet) dan `pending` (null, atau perintah yang menunggu
berlaku: `{id, kind, status, dumpName, loaderUnitId, fleetName}`). Kartu loader, support, atau tanpa penugasan tidak
punya dua key itu.

`fleet.loaderUnitId` di state bisa `null`: sejak fleet dikunci ke front loading (lama `9834d03`), fleet tanpa
excavator tetap sah. Jangan anggap selalu ada kode loader; tampilkan nama front (`fleet.loadName`) kalau kosong.

`ritase` di state adalah jumlah ritase operator di shift ini dari semua unit yang dia pakai, beda dari `rit` di posisi
unit. `shift.timeZone` dan `shift.tzLabel` (juga ada di roster) adalah zona waktu site: tampilkan semua jam di zona itu.

### Peta dasar dan overlay

- `GET /api/tablet/map` (Bearer): `{"data": {"basemap": ..., "overlays": [...]}}`. `basemap` null kalau belum ada
  peta dasar yang aktif, selain itu `{id, version, bounds, minZoom, maxZoom}` (`bounds` = `[barat, selatan, timur,
  utara]`). `overlays`: desain pit yang sedang ditampilkan, `{id, name, data}` dengan `data` GeoJSON
  FeatureCollection.
- Tile: `GET /api/map/tiles/{id}/{z}/{x}/{y}?v=<version>`, gambar `image/webp`. **Sementara tile cuma menerima
  cookie `fms_tablet`, belum Bearer** (sama dengan server lama). Kirim token sebagai `Cookie: fms_tablet=<token>`
  untuk request tile. 204 (tanpa body) kalau tile itu kosong, 404 tanpa body kalau peta atau nomor
  tile salah, 404 dengan JSON error kalau tanpa sesi.
- Ambil ulang `GET /api/tablet/map` kalau datang `site_changed` dengan `kind` `basemap` atau `overlay` (lihat
  bagian 4). Stream tablet meneruskan dua jenis itu (task C2, sudah masuk 10 Des). Ambil ulang peta juga saat
  sambung ulang stream, karena event yang lewat selama putus tidak dikirim ulang.

Logout teknis (bukan Shift selesai, misalnya ganti operator sebelum mulai kerja): `POST /api/tablet/logout` dengan
Bearer. Jawabannya selalu `{"data": {"loggedOut": true}}`, jadi aman diulang. Sesudah itu hapus token dari perangkat.

Token berlaku 13 jam dan diperpanjang sendiri oleh server selama dipakai (nilainya tetap sama). Batas paling lama: 2 jam
sesudah shift berikutnya selesai. Lewat dari itu server menjawab 401 dan operator mengetik PIN lagi.

## 4. Event live (SSE)

`GET /api/tablet/stream` dengan header `Authorization: Bearer <token>` dan `Accept: text/event-stream`. Pakai
library SSE (misalnya OkHttp EventSource) yang bisa memasang header sendiri.

### Bentuk aliran

```text
retry: 3000

data: {"type":"snapshot","data":{"units":[...],"kpi":null}}

data: {"type":"clock","data":{"simTime":"2026-12-05T02:00:00.000Z","speed":1,"paused":false}}

data: {"type":"units","data":[{"id":"DT-101","lat":-0.51,"lon":117.12,"spd":24.5,"hdg":90,"st":"operating","rs":null,"act":"hauling","ld":true,"fl":"F1","rit":3}]}

: ping
```

- Satu event = satu baris `data:` berisi JSON `{"type": ..., "data": ...}`. Tidak ada baris `event:`, jadi
  baca `type` dari JSON.
- `: ping` datang tiap 15 detik. Itu cuma penanda koneksi hidup, abaikan.
- `retry: 3000` artinya server menyarankan tunggu 3 detik sebelum menyambung ulang.
- Selalu yang pertama: `snapshot` (posisi semua unit, kalau data live ada) lalu `clock`. Pakai `snapshot` untuk
  mengisi peta dari nol.

### Jenis event

| `type` | Isi `data` | Yang perlu dilakukan |
| --- | --- | --- |
| `snapshot` | `{units: UnitLive[], kpi: null}` | Isi ulang semua posisi unit. |
| `units` | Array posisi unit yang berubah (unit sendiri dan unit dalam 500 m tiap tick, unit jauh tiap 5 tick) | Perbarui posisi. Field: `id`, `lat`, `lon`, `spd` (km/jam), `hdg`, `st` (status), `rs` (kode alasan), `act`, `ld` (bermuatan), `fl` (fleet), `rit`, kadang `loc`, `lim`, `ovs`. |
| `clock` | `{simTime, speed, paused, weather?}` | Perbarui jam layar. |
| `message` | Pesan baru (`id`, `conversationId`, `senderKind`, `senderName`, `body`, `quickCode`, `createdAt`, `readAt`), atau `{kind: "read", ids, readAt, conversationId, reader}` | Pesan baru: tambahkan ke chat (abaikan kalau `id` sudah ada). `conversationId` diawali `broadcast:` berarti siaran. `kind: "read"`: tandai `ids` sudah dibaca. |
| `order` | Perintah dispatcher | Kalau `unitId` unit ini dan `status` `sent`: tampilkan perintah (perintah baru menggantikan yang lama), lalu ambil ulang state. |
| `order_updated` | Perubahan perintah, atau `{kind: "assignment"}` / `{kind: "fleet"}` | `kind` assignment/fleet: ambil ulang state. Status selain `sent`: hapus perintah itu dari layar. |
| `breakdown_updated` | `{id, unitId, status, ...}` | Ambil ulang state. Status `resolved` untuk unit ini: perbaikan selesai, logout lalu ke layar login. |
| `cycle` | `{unitId, rit, operatorId, operatorRit, status, ...}` | `status` `valid` untuk unit ini: ritase bertambah. Kalau `operatorId` sama dengan operator yang login, pakai `operatorRit` sebagai `ritase` (bisa `null`: jangan diubah). |
| `zone` | `{unitId, geofenceId, kind: "enter" atau "exit", ts}` | Tampilkan banner zona (nama dan tipe dari `/api/tablet/geofences`). |
| `alert`, `alert_updated` | Alert unit ini | Boleh diabaikan di tablet. |
| `site_changed` | `{kind: "road"}`, `{kind: "basemap"}`, `{kind: "overlay", id}`, `{kind: "cutover"}` | `road`: ambil ulang `/api/tablet/roads`. `basemap`, `overlay`: ambil ulang `/api/tablet/map`. `cutover` (ritase dibetulkan control room): ambil ulang state. |
| `heartbeat` | `{at}` (jam server) tiap 5 detik | Penanda koneksi hidup. Kalau 15 detik tidak ada, anggap putus dan sambung ulang. |

Jenis lain yang belum dikenal: abaikan saja, jangan crash. Server bisa menambah jenis baru nanti.

### Menyambung ulang

Koneksi pasti putus sesekali (LTE di tambang). Caranya:

1. Saat koneksi putus, panggil `GET /api/tablet/state` sekali.
2. Kalau jawabannya 401: sesi sudah ditutup. Hapus token, ke layar login. Jangan sambung ulang stream.
3. Kalau sukses atau error jaringan: tunggu lalu sambung ulang stream. Jeda naik bertahap: 2, 4, 8, 15 detik
   (maksimal 15), dikali angka acak 0,5 sampai 1,5 supaya semua tablet tidak menyambung bersamaan setelah server
   restart. Jeda kembali ke awal setelah sambung berhasil.
4. Setelah sambung ulang berhasil, ambil ulang `GET /api/tablet/state` dan `GET /api/tablet/roads`. Server tidak
   mengirim ulang pesan, perintah, atau breakdown yang lewat selama putus.

Kalau stream ditutup server tanpa error (sesi ditutup Shift selesai, login lain, timeout, atau lewat batas umur login),
langkah 1 di atas akan dapat 401. Server memeriksa sesi tiap 1 menit.

## 5. Error

Selalu putuskan dari status HTTP dulu, lalu `error.code` untuk kasus khusus. `error.message` sudah siap
ditampilkan ke operator (dalam bahasa yang diminta, lihat bagian 3), jadi tidak perlu bikin teks sendiri.

| Status | Arti | Yang dilakukan aplikasi |
| --- | --- | --- |
| 400 | Isian salah (`BAD_REQUEST`, `VALIDATION`, `HM_BELOW_START`, `HM_LARGE_GAP`, `NOTE_REQUIRED`) | Tampilkan `message`, biarkan operator memperbaiki. Jangan kirim ulang otomatis. |
| 401 | `TABLET_LOGIN_REQUIRED`: tidak ada sesi (token hilang, kedaluwarsa, atau sesi sudah ditutup). `INVALID_PIN`: PIN salah. | `TABLET_LOGIN_REQUIRED`: hapus token, ke layar login. `INVALID_PIN`: tampilkan `message` (berisi sisa percobaan). |
| 404 | `NOT_FOUND`: unit, operator, foto, atau perintah tidak ada | Tampilkan `message`, ambil ulang data. |
| 409 | Bentrok dengan keadaan sekarang (`CONFLICT`, `P2H_REQUIRED`, `FIT_CHECK_DONE`, `UNIT_BREAKDOWN`, `ALREADY_OPERATING`, `NO_ASSIGNMENT`) | Lihat bagian 6 untuk yang aman dianggap sukses; sisanya tampilkan `message` lalu ambil ulang state. |
| 429 | `PIN_COOLDOWN`: PIN salah 5 kali | Tampilkan `message`, kunci tombol login selama detik yang disebut (30 detik). |
| 503 | `UNAVAILABLE`: server terganggu sebentar | Cuma dari `/api/tablet/sync`: simpan antrean, coba lagi nanti. |
| 500 | `INTERNAL`: server bermasalah | Tampilkan `message`, operator boleh coba lagi. |

Daftar kode per endpoint ada di `openapi.json`, di bagian `responses` tiap operasi.

### Cooldown PIN

- Setiap PIN salah, pesan menyebut sisa percobaan ("PIN salah, sisa 3 kali.").
- PIN salah ke-5 menjawab 429 `PIN_COOLDOWN`. Selama 30 detik berikutnya login operator itu ditolak dengan 429,
  walaupun PIN-nya benar. Pesan menyebut berapa detik lagi.
- Hitungan per operator, bukan per tablet. Login sukses mengembalikan hitungan ke 0.

## 6. Kirim ulang dan ketuk dua kali

Di kabin, layar sering tersentuh dua kali dan jawaban server bisa hilang di jalan. Aturan umum:

- Kunci tombol begitu ditekan, buka lagi setelah ada jawaban (sukses atau error).
- Kalau jawaban hilang (timeout), boleh kirim ulang isi yang sama. Server sudah dirancang tahan dobel:

| Endpoint | Kalau terkirim dua kali |
| --- | --- |
| `POST /api/tablet/p2h` | Kiriman kedua dapat jawaban yang sama dengan yang pertama. Tidak ada efek ganda. |
| `POST /api/tablet/fit-check` | Kiriman kedua dapat 409 `FIT_CHECK_DONE`. Anggap sukses, lanjut ke layar berikutnya. |
| `POST /api/tablet/start-work` | Kiriman kedua dapat 409 `ALREADY_OPERATING`. Anggap sukses. |
| `POST /api/tablet/status` dengan `clientId` | Kiriman kedua dengan `clientId` sama dapat jawaban sukses yang sama, tidak dijalankan lagi. |
| `POST /api/tablet/status` dengan `operating` | Kalau unit sudah Operasi, tidak ada yang berubah dan jawabannya sukses. |
| `POST /api/tablet/shift-end` | Kiriman kedua dapat 401 `TABLET_LOGIN_REQUIRED`: sesi sudah tertutup. Bukan error, beri tahu "Sesi sudah ditutup" lalu ke layar login. |
| `POST /api/tablet/messages` | Wajib kirim `clientId` (lihat di bawah). Kiriman kedua dengan `clientId` sama dapat pesan yang sama, tidak dobel. |
| `POST /api/tablet/orders/{id}/ack` | Setelah perintah diterima, kiriman berikutnya dapat 409 `CONFLICT`. Hapus perintah dari layar, ambil ulang state. |
| `POST /api/tablet/breakdown` | Dengan `clientId` yang sama: jawaban sukses yang sama (`data` null kalau breakdown itu sudah selesai). Tanpa `clientId`: 409 `CONFLICT` (breakdown sudah terbuka), ambil ulang state. |
| `POST /api/tablet/sync` | Aman diulang: tiap `clientId` cuma berlaku sekali (lihat di bawah). |
| `POST /api/tablet/messages/read`, `POST /api/tablet/logout` | Aman diulang. |

### `clientId` untuk pesan, status, dan breakdown

- Buat id acak sekali per pesan atau per ketukan, 8 sampai 64 karakter huruf, angka, `_` atau `-` (contoh: 32 karakter hex dari
  16 byte acak).
- Selama isi pesan sama dan belum sukses terkirim, pakai id yang sama untuk setiap kiriman ulang.
- Setelah sukses, buang id itu. Pesan berikutnya dapat id baru.
- Teks bebas ditolak (409 `CONFLICT`) saat unit sedang jalan. Pesan cepat (`quickCode`) selalu boleh.

### Kiriman yang menunggu sinyal (`POST /api/tablet/sync`)

Status, breakdown, dan pesan cepat yang ditekan saat tidak ada sinyal disimpan di tablet, lalu dikirim sekaligus
(1 sampai 100) begitu tersambung. Mulai kerja yang pertama tidak bisa menunggu.

- Isi tiap item: `clientId` (sama dengan yang dipakai panggilan langsungnya), `sessionId` dan `unitId` saat ditekan, `at`
  (jam ditekan), `kind` (`status`, `breakdown`, `message`), dan `payload` (isi panggilan langsungnya tanpa `clientId`).
- Pakai token dari sesi tempat item itu ditekan. Item dari sesi operator lain ditolak (`SESSION_MISMATCH`), tidak pernah
  dicatat atas nama operator yang sekarang login. Jadi kirim antrean sebelum menghapus token.
- Jawaban `{"data": {"results": [{clientId, outcome, code, message}]}}`. `applied`: berlaku. `recorded`: cuma jadi catatan.
  `rejected`: tidak diterima. Hapus dari antrean setiap item yang punya hasil, dan tampilkan `message` kalau tidak null.
- Item tanpa hasil gagal di server: simpan, kirim lagi nanti. Jawaban 503 `UNAVAILABLE` juga: simpan semuanya.

## 7. Yang berubah nanti

Server sedang dipindah dari aplikasi lama ke server baru. Buat aplikasi Android:

- Isi body, bentuk jawaban, kode error, dan event SSE tetap sama dengan aplikasi lama. Alamatnya per site (`/<site>/api/...`, lihat bagian atas), sama seperti aplikasi lama versi multi-site.
- Yang mungkin berubah cuma alamat server. Karena itu alamat disimpan di pengaturan, bukan ditulis mati.
- Kalau nanti ada endpoint baru atau field baru, `openapi.json` diperbarui. Field baru di jawaban boleh muncul
  kapan saja, jadi parser JSON harus mengabaikan field yang tidak dikenal.
