// Package realtime holds every Redis stream, channel and key name (the only place they are
// written, rule 2) and the UI event publisher. Names mirror S:channels.ts and S:telemetry.ts;
// testdata/vectors/channels.json proves they match.
package realtime

import "strconv"

// Streams and consumer group (S:channels.ts STREAMS, STREAM_MAXLEN, CONSUMER_GROUPS).
const (
	StreamTelemetryRaw = "tlm:raw"
	StreamOps          = "evt:ops"
	// Producer safety net only: the worker trims to the ACKed id (XTRIM MINID).
	StreamMaxLenTelemetryRaw = 500_000
	StreamMaxLenOps          = 200_000
	GroupWorker              = "worker"
	// StreamMapconvJobs is the base map conversion queue (GeoPDF/GeoTIFF to tiles), read by the mapconv service in
	// group GroupMapconv; an entry is a MapconvJob in StreamDataField.
	StreamMapconvJobs       = "mapconv:jobs"
	StreamMaxLenMapconvJobs = 1000
	GroupMapconv            = "mapconv"
	// StreamDataField is the one stream field that carries the JSON body (S:telemetry.ts STREAM_DATA_FIELD).
	StreamDataField = "d"
)

// MapconvJob is one mapconv:jobs entry (mapconvJobSchema, S:site-map.ts), e.g. {"basemapId":"BM-0001"}.
type MapconvJob struct {
	BasemapID string `json:"basemapId"`
}

// Pub/sub channels (S:channels.ts CHANNELS).
const (
	ChannelSimCommand    = "cmd:sim"
	ChannelWorkerCommand = "cmd:worker"
	ChannelUIEvents      = "ui:events"
)

// ChannelUIUnit is the per-unit UI event channel.
func ChannelUIUnit(unitID string) string { return "ui:unit:" + unitID }

// Keys (S:channels.ts KEYS).
const (
	// KeyLivePattern matches every live:* key (SCAN/DEL); Go-only, not in the TS.
	KeyLivePattern          = "live:*"
	KeyLiveSnapshot         = "live:snapshot"
	KeyLiveKpiShift         = "live:kpi:shift"
	KeySimClock             = "sim:clock"
	KeySimState             = "sim:state"
	KeyWorkerState          = "worker:state"
	KeyAccessVersion        = "access:version"
	KeyShiftSchedule        = "shift:schedule"
	KeyShiftScheduleVersion = "shift:schedule:version"
	KeySiteProfileJob       = "site_profile:job"
)

// KeyLiveUnit is the live state of one unit.
func KeyLiveUnit(unitID string) string { return "live:unit:" + unitID }

// KeyTabletSeen is the last activity of a tablet session.
func KeyTabletSeen(sessionID int64) string { return "tablet:seen:" + strconv.FormatInt(sessionID, 10) }

// KeyLoginRateLimit counts control room login attempts of one username (built inline in the TS, not in KEYS:
// `rl:login:${username}`, A:server/modules/auth/auth.service.ts:72).
func KeyLoginRateLimit(username string) string { return "rl:login:" + username }

// KeyLoginRateLimitIP counts login attempts of one username from one client IP (`rl:login:${username}:${ip}`,
// auth.service.ts:71).
func KeyLoginRateLimitIP(username, ip string) string { return "rl:login:" + username + ":" + ip }

// KeyTabletPinFails counts wrong tablet PINs of one operator.
func KeyTabletPinFails(operatorID string) string { return "tablet:pin_fail:" + operatorID }
