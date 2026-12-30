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
	if len(actionLabel) != 88 {
		t.Errorf("actionLabel has %d entries, old ACTION_LABEL has 88", len(actionLabel))
	}
}

// activityDetail of a `change` row: role names from the data, and the two settings.
func TestChangeDetail(t *testing.T) {
	str := func(s string) *string { return &s }
	cases := []struct {
		entity, id *string
		data, want string
	}{
		{str("role"), str("c_1"), `{"name":"Pengawas"}`, "Pengawas"},
		{str("role"), str("c_1"), `{"changes":[{"roleId":"admin"},{"roleId":"c_1","roleName":"Pengawas"}]}`, "admin, Pengawas"},
		{str("role"), str("c_1"), `{"changes":[]}`, "c_1"},
		{str("app_setting"), str("fleet_limit"), `{"from":60,"to":80}`, "60 jadi 80"},
		{str("app_setting"), str("quick_login"), `{"to":true}`, "Dinyalakan"},
		{str("app_setting"), str("quick_login"), `{"to":false}`, "Dimatikan"},
		{str("fleet"), str("F2"), `{}`, "F2"},
		{str("fleet"), nil, `{}`, "fleet"},
		{nil, nil, `{}`, ""},
	}
	for _, c := range cases {
		d, err := parseData([]byte(c.data))
		if err != nil {
			t.Fatal(err)
		}
		if got := detailOf(t.Context(), Item{Kind: kindChange, Entity: c.entity, EntityID: c.id, Data: d}); got != c.want {
			t.Errorf("%s: %q, want %q", c.data, got, c.want)
		}
	}
}
