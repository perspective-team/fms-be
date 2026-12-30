// Package siteprofile serves the map files of the site profile (GET /api/map/layout and /api/map/site/{file}). Port of
// M:site-profile. Every site has its own profile, so there is no switch.
package siteprofile

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/perspective-team/fms-be/internal/siteconfig"
	"github.com/perspective-team/fms-be/internal/sitestate"
)

// siteFiles is SITE_FILES: the map files GET /api/map/site/{file} serves, with their content type.
var siteFiles = map[string]string{
	"site-meta.json":        contentTypeJSON,
	"road-nodes.geojson":    contentTypeGeoJSON,
	"road-network.geojson":  contentTypeGeoJSON,
	"km-markers.geojson":    contentTypeGeoJSON,
	"cameras.geojson":       contentTypeGeoJSON,
	"contours.geojson":      contentTypeGeoJSON,
	"basemap-dark.webp":     contentTypeWebP,
	"basemap-dark@2x.webp":  contentTypeWebP,
	"basemap-light.webp":    contentTypeWebP,
	"basemap-light@2x.webp": contentTypeWebP,
}

// objectKeys are the names every JS object answers to. The old SITE_FILES was a plain object, so asking for one of them
// passed its check and failed on the missing file: 500 instead of 404 (old bug, copied).
var objectKeys = []string{
	"constructor", "toString", "toLocaleString", "valueOf", "hasOwnProperty", "isPrototypeOf", "propertyIsEnumerable",
	"__proto__", "__defineGetter__", "__defineSetter__", "__lookupGetter__", "__lookupSetter__",
}

// Service reads the map files. Safe for concurrent use.
type Service struct {
	mu      sync.Mutex
	layouts map[string][]byte // by profile: the embedded files never change, so one conversion each
}

// NewService returns a Service.
func NewService() *Service {
	return &Service{layouts: map[string][]byte{}}
}

// profileOf is the profile of the request state, bka outside a request.
func profileOf(ctx context.Context) string {
	if p := sitestate.From(ctx).Profile; p != "" {
		return p
	}
	return sitestate.DefaultProfile
}

// SiteFile is siteFile(): a map file of the active profile as it is on disk (the bka one when the profile has none) and
// its content type; ok is false for a name outside the fixed list, so the name never becomes a path.
func (s *Service) SiteFile(ctx context.Context, name string) (body []byte, contentType string, ok bool, err error) {
	contentType, ok = siteFiles[name]
	if !ok {
		if slices.Contains(objectKeys, name) {
			err = fmt.Errorf("siteprofile: no map file %q", name)
		}
		return nil, "", false, err
	}
	body, err = siteconfig.SiteFile(profileOf(ctx), name)
	return body, contentType, err == nil, err
}

// Layout is layout(): the map layer file of the active profile (pit, disposal, label) as the JSON the old route sent.
func (s *Service) Layout(ctx context.Context) ([]byte, error) {
	profile := profileOf(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	if b, ok := s.layouts[profile]; ok {
		return b, nil
	}
	raw, err := siteconfig.Layout(profile)
	if err != nil {
		return nil, err
	}
	b, err := convertLayout(raw)
	if err != nil {
		return nil, fmt.Errorf("siteprofile: layout %s: %w", profile, err)
	}
	s.layouts[profile] = b
	return b, nil
}
