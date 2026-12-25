// Package brand is the product name and logos of the web: the name in the Excel files and GET /api/brand/{file}. Port of
// the brand part of S:config.ts and M:brand. The folders of data/ are copies of the old data/brands made by
// tools/sitedata/sync.sh and embedded in the binary.
package brand

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/perspective-team/fms-be/internal/jsstr"
	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

//go:embed data
var dataFS embed.FS

const (
	defaultID = "btp" // DEFAULT_BRAND
	brandFile = "brand.json"
)

// idRe is BRAND_ID_RE. It also keeps FMS_BRAND inside the data folder.
var idRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// contentTypes is TYPES of brand.service.ts, by lower case extension.
var contentTypes = map[string]string{"svg": "image/svg+xml", "png": "image/png", "webp": "image/webp"}

type logo struct {
	OnDark  string `json:"on_dark"`
	OnLight string `json:"on_light"`
}

// Brand is brand.json, the part the api reads.
type Brand struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Mark    logo   `json:"mark"`
	Logo    logo   `json:"logo"`
	Full    logo   `json:"full"`
	Favicon string `json:"favicon"`
	AppIcon string `json:"app_icon"`
}

func read(id, name string) ([]byte, error) { return dataFS.ReadFile(path.Join("data", id, name)) }

// activeID is activeBrandId: FMS_BRAND, else `brand.profile` of the active site profile, else btp. A name that is not
// valid or has no folder falls through, so a typo does not stop the web.
func activeID(ctx context.Context) (string, error) {
	st := sitestate.From(ctx)
	profile := st.Profile
	if profile == "" {
		profile = sitestate.DefaultProfile
	}
	cfg, err := siteconfig.Load(profile)
	if err != nil {
		return "", err
	}
	for _, id := range []string{jsstr.Trim(st.Brand), jsstr.Trim(cfg.BrandProfile)} {
		if !idRe.MatchString(id) {
			continue
		}
		if _, err := read(id, brandFile); err == nil {
			return id, nil
		}
	}
	return defaultID, nil
}

// Active is loadBrand(): the brand of this server and site.
func Active(ctx context.Context) (Brand, error) {
	id, err := activeID(ctx)
	if err != nil {
		return Brand{}, err
	}
	return load(id)
}

func load(id string) (Brand, error) {
	raw, err := read(id, brandFile)
	if err != nil {
		return Brand{}, err
	}
	var b Brand
	if err := json.Unmarshal(raw, &b); err != nil {
		return Brand{}, fmt.Errorf("brand: %s %s: %w", id, brandFile, err)
	}
	return b, nil
}

func (b Brand) files() []string {
	return []string{
		b.Mark.OnDark, b.Mark.OnLight, b.Logo.OnDark, b.Logo.OnLight, b.Full.OnDark, b.Full.OnLight, b.Favicon, b.AppIcon,
	}
}

// File is brandFile: a logo or icon of the active brand and its content type. ok is false for a name that brand.json does
// not list (never another file of the folder) or an extension that is not a picture.
func File(ctx context.Context, name string) (body []byte, contentType string, ok bool, err error) {
	b, err := Active(ctx)
	if err != nil {
		return nil, "", false, err
	}
	contentType, known := contentTypes[strings.ToLower(name[strings.LastIndexByte(name, '.')+1:])]
	if !known || !slices.Contains(b.files(), name) {
		return nil, "", false, nil
	}
	body, err = read(b.ID, name)
	return body, contentType, err == nil, err
}
