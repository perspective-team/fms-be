Closes #

## Apa yang berubah

-

## Kenapa

-

## Tes

| Perintah | Hasil |
| --- | --- |
| `go test -race -p 1 ./internal/...` | lulus / gagal / belum dites (alasan) |

## Cek sebelum minta review

- [ ] Tes dijalankan di laptop, hasilnya dari output perintah (bukan tebakan)
- [ ] Tidak ada tes lama yang dihapus, di-skip, atau dilonggarkan
- [ ] Docs ikut diupdate (CLAUDE.md, `.claude/rules/`, README, `docs/`), atau tidak perlu karena:
- [ ] Ada migration? Aman di data prod (data dobel, NULL, lama lock) dan ditulis di atas
- [ ] Beda dengan backend lama? Parity dicek, dan beda yang disengaja sudah disetujui Abel (link issue)
- [ ] Tidak ada atribusi Claude di commit

## Risiko dan cara rollback

-
