package i18n

import (
	"context"
	_ "embed" // en.json
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// enJSON is the old English dictionary (EN, EN_DATA, EN_PATTERNS of A:lib/i18n/en.ts), dumped by
// tools/i18n/sync.sh. Never edited by hand.
//
//go:embed data/en.json
var enJSON []byte

// Positions in a "patterns" entry of en.json: [source, flags, replacement, function source].
// The replacement is null when the old pattern had a function; the function source is then the 4th
// element, only there so that sync.sh --check notices a change of the old function.
const (
	patSource = iota
	patFlags
	patReplacement
	patMinLen = patReplacement + 1
)

type catalogueFile struct {
	EN        map[string]string `json:"en"`
	Data      map[string]string `json:"data"`
	Patterns  [][]*string       `json:"patterns"`
	P2HLabels []string          `json:"p2hLabels"`
}

// dataPattern is one EN_PATTERNS entry: re plus either a JS-style replacement (tmpl, "$1") or fn.
type dataPattern struct {
	re     *regexp.Regexp
	global bool
	tmpl   string
	fn     func(c *catalogue, m []string) string
}

// catalogue is the decoded en.json. Read-only after load.
type catalogue struct {
	en        map[string]string
	data      map[string]string
	p2hLabels []string
	patterns  []dataPattern
	// problems lists every pattern that did not load (RE2 cannot compile it, or a function pattern has no
	// Go function). TestPatternsCompile fails on any, so a pattern is never skipped without notice.
	problems []string
}

// cat is the catalogue of the process: a lookup table, built once at package load.
var cat = loadCatalogue(enJSON)

func loadCatalogue(raw []byte) *catalogue {
	var f catalogueFile
	if err := json.Unmarshal(raw, &f); err != nil {
		panic(fmt.Sprintf("i18n: data/en.json is not valid: %v", err))
	}
	c := &catalogue{en: f.EN, data: f.Data, p2hLabels: f.P2HLabels}
	for i, p := range f.Patterns {
		dp, err := loadPattern(p)
		if err != nil {
			c.problems = append(c.problems, fmt.Sprintf("pattern #%d: %v", i, err))
			continue
		}
		c.patterns = append(c.patterns, dp)
	}
	return c
}

// loadPattern turns one "patterns" entry of en.json into a dataPattern.
func loadPattern(p []*string) (dataPattern, error) {
	if len(p) < patMinLen || p[patSource] == nil || p[patFlags] == nil {
		return dataPattern{}, errors.New("bad entry")
	}
	source, flags := *p[patSource], *p[patFlags]
	dp := dataPattern{global: strings.Contains(flags, "g")}
	prefix := ""
	for _, fl := range flags {
		switch fl {
		case 'i', 's', 'm':
			prefix += string(fl)
		case 'g': // handled by dp.global
		default:
			return dp, fmt.Errorf("%s: flag %q is not supported", source, fl)
		}
	}
	src := source
	if prefix != "" {
		src = "(?" + prefix + ")" + src
	}
	re, err := regexp.Compile(src)
	if err != nil {
		return dp, fmt.Errorf("%s: RE2 cannot compile it: %w", source, err)
	}
	dp.re = re
	switch {
	case p[patReplacement] != nil:
		dp.tmpl = jsTemplate(*p[patReplacement], re.NumSubexp())
	case patternFuncs[source] != nil:
		dp.fn = patternFuncs[source]
	default:
		return dp, fmt.Errorf("%s: function replacement has no Go function", source)
	}
	return dp, nil
}

// jsTemplate converts a JS replacement string ("$1", "$&", "$$") to a Go regexp template ("${1}", "${0}", "$$").
// A "$" that JS keeps as text (no group number follows, or the group does not exist) becomes "$$".
func jsTemplate(js string, groups int) string {
	var b strings.Builder
	for i := 0; i < len(js); i++ {
		c := js[i]
		if c != '$' || i+1 >= len(js) {
			if c == '$' {
				b.WriteString("$$")
			} else {
				b.WriteByte(c)
			}
			continue
		}
		next := js[i+1]
		switch {
		case next == '$':
			b.WriteString("$$")
			i++
		case next == '&':
			b.WriteString("${0}")
			i++
		case next >= '1' && next <= '9' && int(next-'0') <= groups:
			// shortcut: one digit only; JS reads two digits when that group exists, no old pattern has 10 groups
			b.WriteString("${")
			b.WriteByte(next)
			b.WriteByte('}')
			i++
		default:
			b.WriteString("$$")
		}
	}
	return b.String()
}

func (p dataPattern) apply(c *catalogue, s string) (string, bool) {
	loc := p.re.FindStringSubmatchIndex(s)
	if loc == nil {
		return "", false
	}
	if p.fn != nil {
		m := make([]string, p.re.NumSubexp()+1)
		for i := range m {
			if start, end := loc[2*i], loc[2*i+1]; start >= 0 {
				m[i] = s[start:end]
			}
		}
		return s[:loc[0]] + p.fn(c, m) + s[loc[1]:], true
	}
	if p.global {
		return p.re.ReplaceAllString(s, p.tmpl), true
	}
	out := p.re.ExpandString(nil, p.tmpl, s, loc)
	return s[:loc[0]] + string(out) + s[loc[1]:], true
}

// TranslateData is the old translateData: text that arrives as data (alert titles from the worker, location
// labels, categories, quick messages). It matches whole text against EN_DATA or one of the EN_PATTERNS;
// place names and free text stay as written. It does not look at the locale.
func TranslateData(s string) string {
	if v, ok := cat.data[s]; ok {
		return v
	}
	for _, p := range cat.patterns {
		if out, ok := p.apply(cat, s); ok {
			return out
		}
	}
	return s
}

// TrData is the old trData: TranslateData in English, the text as is in Indonesian.
func TrData(ctx context.Context, s string) string {
	if LocaleFrom(ctx) == LocaleEN {
		return TranslateData(s)
	}
	return s
}

// num is the old num(): "1.234,5" to "1234.5" (all dots removed, the first comma becomes a dot).
func num(s string) string {
	return strings.Replace(strings.ReplaceAll(s, ".", ""), ",", ".", 1)
}

// enOr is the old `EN[x] ?? x`.
func (c *catalogue) enOr(x string) string {
	if v, ok := c.en[x]; ok {
		return v
	}
	return x
}

// dataOr is the old `EN_DATA[x] ?? x`.
func (c *catalogue) dataOr(x string) string {
	if v, ok := c.data[x]; ok {
		return v
	}
	return x
}

// note is the optional note at the end of a sentence; what a person typed is not translated.
func note(s string) string {
	if s == "" {
		return ""
	}
	return " Note: " + s
}

func (c *catalogue) translateList(s, sep string) string {
	parts := strings.Split(s, sep)
	for i, x := range parts {
		parts[i] = c.enOr(x)
	}
	return strings.Join(parts, sep)
}

// patternFuncs are the EN_PATTERNS entries whose replacement is a function in en.ts, keyed by the regexp
// source. m[0] is the whole match, m[i] group i ("" when the group did not take part, like JS `undefined ?? ”`).
// A read-only table.
var patternFuncs = map[string]func(c *catalogue, m []string) string{
	`^(\S+): operator belum fit \((.+)\)$`: func(c *catalogue, m []string) string {
		return m[1] + ": operator not fit (" + c.translateList(m[2], ", ") + ")"
	},
	`^Tingkat (ringan|sedang|berat), (\d+) detik di atas batas\.$`: func(_ *catalogue, m []string) string {
		sev := map[string]string{"ringan": "Minor", "sedang": "Moderate", "berat": "Severe"}[m[1]]
		return sev + " severity, " + m[2] + " seconds above the limit."
	},
	`^Selisih (?:BBM|fuel) (.+): (-?[\d.,]+)%$`: func(_ *catalogue, m []string) string {
		return "Fuel difference " + m[1] + ": " + num(m[2]) + "%"
	},
	`^Pindahkan (.+) dari (.+?) ke (.+?)\. Antr[ie] .+? ([\d.,]+) jadi ([\d.,]+) mnt\/rit, produksi naik ~([\d.,]+) (\S+)\/jam\.$`: func(_ *catalogue, m []string) string {
		return "Move " + m[1] + " from " + m[2] + " to " + m[3] + ". Queue at " + m[2] + " " + num(m[4]) + " to " + num(m[5]) +
			" min/trip, production up about " + num(m[6]) + " " + m[7] + "/h."
	},
	`^Status unit diubah control room menjadi (Operasi|Standby|Delay)(?:, (.+?))?\.(?: Catatan: ([\s\S]+))?$`: func(c *catalogue, m []string) string {
		out := "The control room changed the unit status to " + c.enOr(m[1])
		if m[2] != "" {
			out += ", " + c.dataOr(m[2])
		}
		return out + "." + note(m[3])
	},
	`^(\S+) laporan breakdown telat: (.+)$`: func(c *catalogue, m []string) string {
		return m[1] + " late breakdown report: " + c.dataOr(m[2])
	},
	`^Ditekan operator (.+) saat tablet putus\. Status unit tidak diubah, cek unit lewat radio\.(?: Catatan: ([\s\S]+))?$`: func(_ *catalogue, m []string) string {
		return "Pressed by the operator at " + m[1] +
			" while the tablet was offline. The unit status was not changed, check the unit by radio." + note(m[2])
	},
	`^(\S+) breakdown: (.+)$`: func(c *catalogue, m []string) string {
		return m[1] + " breakdown: " + c.dataOr(m[2])
	},
	`^Ditugaskan ke (.+?)(: .*)?$`: func(_ *catalogue, m []string) string {
		return "Assigned to " + strings.Replace(m[1], "Mekanik", "Mechanic", 1) + m[2]
	},
	`^P2H tidak lolos \((\d+) poin\): (.+)$`: p2hFailed,
	`^(\S+) KM ([\d.,]+)(?: \(dekat (.+)\))?$`: func(_ *catalogue, m []string) string {
		out := m[1] + " KM " + num(m[2])
		if m[3] != "" {
			out += " (near " + m[3] + ")"
		}
		return out
	},
	`^(?:(.+), )?([\d.,]+) (m|km) dari (.+)$`: func(_ *catalogue, m []string) string {
		out := ""
		if m[1] != "" {
			out = m[1] + ", "
		}
		return out + num(m[2]) + " " + m[3] + " from " + m[4]
	},
}

// p2hFailed translates the items of a "P2H tidak lolos" note: a part that starts with a P2H item label
// and " (" is translated, the operator's own reason after it stays; other parts stay as they are.
func p2hFailed(c *catalogue, m []string) string {
	noun := "items"
	if m[1] == "1" {
		noun = "item"
	}
	parts := strings.Split(m[2], "; ")
	for i, part := range parts {
		for _, l := range c.p2hLabels {
			if strings.HasPrefix(part, l+" (") {
				parts[i] = c.enOr(l) + part[len(l):]
				break
			}
		}
	}
	return "P2H failed (" + m[1] + " " + noun + "): " + strings.Join(parts, "; ")
}
