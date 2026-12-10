package geo

import "bytes"

// Map file kinds of SniffMapFile (D:site-map.ts).
const (
	MapFilePDF  = "pdf"
	MapFileTIFF = "tiff"
)

// The magic bytes sniffMapFile reads: %PDF-, then TIFF and BigTIFF in both byte orders.
var (
	pdfMagic   = []byte("%PDF-")
	tiffMagics = [][]byte{{0x49, 0x49, 0x2a, 0x00}, {0x49, 0x49, 0x2b, 0x00}, {0x4d, 0x4d, 0x00, 0x2a}, {0x4d, 0x4d, 0x00, 0x2b}}
)

// SniffMapFile is sniffMapFile: the kind of a file from its first bytes, not its name ("pdf", "tiff", or "" for none).
func SniffMapFile(head []byte) string {
	if bytes.HasPrefix(head, pdfMagic) {
		return MapFilePDF
	}
	for _, m := range tiffMagics {
		if bytes.HasPrefix(head, m) {
			return MapFileTIFF
		}
	}
	return ""
}

// TMSRow is tmsRow: the XYZ tile row (y from the top) as a TMS row (y from the bottom), and back. z is at most 20 here
// (the tile route refuses more), so the shift cannot overflow.
func TMSRow(z, y int) int { return 1<<z - 1 - y }
