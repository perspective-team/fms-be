package activity

import (
	"context"
	"testing"

	"github.com/perspective-team/fms-be/internal/i18n"
)

// ACTION_LABEL of A:lib/activity.ts on dev, a few rows per group (basemap, overlay, unit assign added on dev).
func TestActionLabel(t *testing.T) {
	en := i18n.WithLocale(context.Background(), i18n.LocaleEN)
	cases := []struct{ action, id, en string }{
		{"access_update", "Ubah hak akses", "Change access"},
		{"basemap.deactivate", "Kembali ke peta bawaan", "Back to the default map"},
		{"overlay.hide", "Sembunyikan desain pit", "Hide pit design"},
		{"unit_assign_cancel", "Batalkan penugasan unit", "Cancel unit assignment"},
		{"no_label_yet", "no_label_yet", "no_label_yet"},
	}
	for _, c := range cases {
		if got := label(context.Background(), actionLabel, c.action); got != c.id {
			t.Errorf("%s id: %q, want %q", c.action, got, c.id)
		}
		if got := label(en, actionLabel, c.action); got != c.en {
			t.Errorf("%s en: %q, want %q", c.action, got, c.en)
		}
	}
	if len(actionLabel) != 65 {
		t.Errorf("actionLabel has %d entries, old ACTION_LABEL has 65", len(actionLabel))
	}
}
