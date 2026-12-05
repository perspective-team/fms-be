package replay

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/perspective-team/fms-be/internal/realtime"
)

const livePrefix = "live:"

// LiveFixture reads the Redis snapshot of a replay golden folder and returns its live:* keys (snapshot, shift KPI,
// one key per unit) with every instant moved by whole days so that the shift of live:kpi:shift contains now.
// The parity stack loads the result into both Redis servers, where no worker keeps them fresh.
func LiveFixture(goldenDir string, now time.Time) (map[string]string, error) {
	kvs, err := readNDJSON[KV](filepath.Join(goldenDir, redisFile))
	if err != nil {
		return nil, err
	}
	live := map[string]string{}
	for _, kv := range kvs {
		if strings.HasPrefix(kv.Key, livePrefix) {
			live[kv.Key] = kv.Value
		}
	}
	raw, ok := live[realtime.KeyLiveKpiShift]
	if !ok {
		return nil, errors.New("golden tanpa key " + realtime.KeyLiveKpiShift)
	}
	var shift struct{ Start, End string }
	if err := json.Unmarshal([]byte(raw), &shift); err != nil {
		return nil, fmt.Errorf("%s: %w", realtime.KeyLiveKpiShift, err)
	}
	start, err := time.Parse(time.RFC3339Nano, shift.Start)
	if err != nil {
		return nil, fmt.Errorf("%s start: %w", realtime.KeyLiveKpiShift, err)
	}
	diff := now.Sub(start)
	days := int(diff / day)
	if diff%day < 0 { // floor, not truncate toward zero
		days--
	}
	if end, err := time.Parse(time.RFC3339Nano, shift.End); err != nil || !now.Before(end.AddDate(0, 0, days)) {
		return nil, fmt.Errorf("%s tidak punya shift yang memuat %s", realtime.KeyLiveKpiShift, now.Format(time.RFC3339))
	}
	for k, v := range live {
		live[k] = ShiftJSON(v, days)
	}
	return live, nil
}
