package geo

import "strconv"

// SignDirection is the travel direction a speed sign applies to (forward = from_node to to_node).
type SignDirection string

// Sign directions.
const (
	SignForward SignDirection = "forward"
	SignReverse SignDirection = "reverse"
	SignBoth    SignDirection = "both"
)

// Speed limits a sign text can carry (km/h).
const (
	minSignKmh = 5
	maxSignKmh = 80
)

// SpeedSign is a speed-limit sign on a road segment, offsetM metres from its from_node.
type SpeedSign struct {
	ID, SegmentID string
	OffsetM       float64
	Direction     SignDirection
	Kmh           float64
}

// SignLimit is the sign in force at offsetM on segmentID travelling dir (forward or reverse):
// the last one passed on the same segment, or nil. Signs do not carry over junctions.
func SignLimit(signs []SpeedSign, segmentID string, offsetM float64, dir SignDirection) *SpeedSign {
	var best *SpeedSign
	for i := range signs {
		s := &signs[i]
		if s.SegmentID != segmentID || (s.Direction != dir && s.Direction != SignBoth) {
			continue
		}
		if dir == SignForward {
			if s.OffsetM <= offsetM && (best == nil || s.OffsetM > best.OffsetM) {
				best = s
			}
		} else if s.OffsetM >= offsetM && (best == nil || s.OffsetM < best.OffsetM) {
			best = s
		}
	}
	return best
}

// LimitFromText is the first whole number in a sign text (for example the text next to a CAD
// block) when it is 5 to 80; a number too long to parse is no limit either.
func LimitFromText(text string) (int, bool) {
	start := -1
	end := len(text)
	for i := range len(text) {
		isDigit := text[i] >= '0' && text[i] <= '9'
		if start < 0 && isDigit {
			start = i
		} else if start >= 0 && !isDigit {
			end = i
			break
		}
	}
	if start < 0 {
		return 0, false
	}
	n, err := strconv.Atoi(text[start:end])
	if err != nil || n < minSignKmh || n > maxSignKmh {
		return 0, false
	}
	return n, true
}

// SignsBySegment groups signs per segment, keeping input order inside each group.
func SignsBySegment(signs []SpeedSign) map[string][]SpeedSign {
	m := map[string][]SpeedSign{}
	for _, s := range signs {
		m[s.SegmentID] = append(m[s.SegmentID], s)
	}
	return m
}
