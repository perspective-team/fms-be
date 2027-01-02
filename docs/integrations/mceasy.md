# Arsitektur integrasi McEasy (rencana produksi)

Status: rencana, dibahas 11 Des 2026. Yang sudah ada kodenya: penerima webhook lokasi (GPS) di `cmd/ingest`, port dari app lama `ef80d817`. Cara pasang di `docs/DEPLOY.md` bagian GPS McEasy. Signature belum dicoba dengan kiriman McEasy asli. Sisanya masih rencana. Diagram: `docs/integrations/mceasy.drawio` (buka di app.diagrams.net).

Telemetri demo masih datang dari simulator. Dokumen ini mencatat bentuk sistem saat data datang dari unit asli lewat McEasy.

## Keputusan

| Hal | Keputusan |
| --- | --- |
| Aplikasi tablet | Buatan kita sendiri. |
| Data mesin + GPS | ECU unit, lewat adaptor (kabel/Bluetooth), ke tablet, lalu ke MQTT Broker milik McEasy, lalu BE McEasy push ke BE FMS. |
| Input operator | Status, ritase, breakdown, P2H, dan ack perintah dikirim tablet langsung ke BE FMS lewat API. Tidak lewat McEasy. |
| Perintah Control Room ke tablet | Control Room (API) ke BE FMS, lalu BE FMS ke tablet lewat SSE. Tidak lewat McEasy. |
| Tidak ada sinyal | Tablet simpan dulu di SQLite lokal, kirim ulang saat online. BE FMS menolak data duplikat. |
| MQTT milik kita | Belum dipakai. Jalur FMS ke tablet tetap API + SSE yang sudah ada (`docs/api/tablet-android.md`). Pindah ke MQTT sendiri hanya kalau di lapangan perintah sering telat atau hilang. |
| RabbitMQ | Hanya kalau McEasy mengirim data lewat situ. Antrean internal FMS tetap Redis. |

## Alur perintah

1. Control Room kirim perintah ke BE FMS, disimpan di PostgreSQL dengan status "terkirim".
2. BE FMS dorong perintah ke tablet lewat SSE.
3. Tablet balas "diterima" (ack) lewat API, lalu "selesai" saat operator mengerjakan.
4. Control Room langsung lihat statusnya berubah.
5. Tablet tidak ada sinyal: status tetap "terkirim", tablet tarik semua perintah tertunda saat online.

## Masih perlu dikonfirmasi ke McEasy

1. Data apa saja yang dikirim ke McEasy dan seberapa sering.
2. Cara McEasy kirim data mesin ke BE FMS (webhook, MQTT, RabbitMQ) dan seberapa cepat. Untuk lokasi sudah webhook, sekitar tiap 1 menit.
3. IMEI tiap unit, untuk diisi di Master Data. `cmd/ingest` mencocokkan unit lewat IMEI, lalu nomor lambung, lalu plat nomor.
4. Adaptor baca data mesin: alat apa, siapa yang pasang di tiap unit. Alat berat biasanya pakai J1939, bukan OBD-II.
5. Kenapa data mesin perlu lewat McEasy dulu, padahal aplikasi tablet buatan kita (perantara tambahan: lebih lambat, ada biaya, bergantung vendor).

## Risiko

- Dua jalur data (McEasy dan FMS) bisa beda jam. Pakai waktu dari pesan, simpan UTC.
- Tablet login pakai token per perangkat, bukan akun bersama.
- Kalau McEasy down, data mesin dan GPS berhenti, tapi perintah dan input operator tetap jalan karena lewat FMS langsung.
