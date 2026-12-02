# Progress fms-be

Catat di sini apa yang selesai, bukti (output perintah), pustaka yang ditambah beserta alasannya (aturan 9), dan catatan sesi. Yang terbaru di atas.

## Format laporan tiap task

```markdown
## <Nama task>: selesai | sebagian | gagal

**1. Hasil**
- <apa yang jadi atau berubah, 1 baris per poin>
- Docs: <docs yang diubah, atau 1 kalimat kenapa tidak perlu>

**2. Tes**
| Cek | Hasil |
| --- | --- |
| `<perintah persis>` | lulus: <angka, misal 42 test> |
| `<perintah persis>` | gagal: <inti error> |
| <yang belum dites> | belum dites: <alasan> |

**3. Butuh dari lu**
- [ ] <aksi konkret: tes manual X, setup akun Y, isi secret Z, approve PR #n>
- Kalau tidak ada: tulis "Tidak ada."

**4. Next**
- <maks 3 langkah berikutnya, yang paling penting duluan>
```

Aturan: hasil tes hanya dari perintah yang benar-benar dijalankan. Tidak dijalankan berarti "belum dites" plus alasannya. Pertanyaan yang menunggu Abel masuk ke bagian 3.

## Pustaka tambahan (aturan 9)

- `github.com/caarlos0/env/v11` (v11.4.2, MIT): baca env ke struct, termasuk wajib, default, dan durasi. Dipilih supaya tidak menulis parser env sendiri (Task 3).

## Catatan sesi

- 3 Des 2026: Task 3 selesai. `internal/platform/config` membaca 6 setelan dari env: `DATABASE_URL` dan `REDIS_URL` wajib, sisanya punya default (`HTTP_ADDR=:4000`, `SITE_TZ=Asia/Makassar`, `LOG_LEVEL=info`, `SHUTDOWN_TIMEOUT=15s`). Nilai salah ditolak saat start. `SESSION_SECRET` sengaja tidak ada: session nanti pakai token acak di database. Tes: `go test -race ./internal/platform/config/` lulus 9 tes, `make check` hijau.
- 3 Des 2026: Task 2 selesai. `make check` menjalankan cek format, golangci-lint (0 issue), tes dengan `-race`, dan govulncheck. Alat bantu (sqlc v1.31.1, air v1.67.4, dbmate v2.38.2, govulncheck) dikunci di `tools/go.mod`, golangci-lint v2.15.0 di `bin/`. Linter menjaga folder `internal/platform` supaya tidak mengimpor folder fitur.
- 3 Des 2026: toolchain Go dinaikkan ke go1.27.4 (go.mod dan tools/go.mod). Alasannya govulncheck menemukan 15 celah di stdlib go1.27.1; dengan go1.27.4 hasilnya `No vulnerabilities found.` Cek patch Go terbaru tiap kali `make vuln` merah.
- 2 Des 2026: repo dibuat. Kerangka, aturan, dan file tracking ditulis (Task 1 fase 0).
