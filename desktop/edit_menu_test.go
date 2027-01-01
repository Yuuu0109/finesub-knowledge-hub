package main

import (
	"testing"

	"github.com/egoist/mygo"
)

func TestEditMenuItems(t *testing.T) {
	for _, tc := range []struct {
		kind     string
		selected bool
		canPaste bool
		want     []mygo.MenuItem
	}{
		{"text", true, true, []mygo.MenuItem{
			{Role: mygo.RoleCut}, {Role: mygo.RoleCopy}, {Role: mygo.RolePaste}, {Role: mygo.RoleSelectAll},
		}},
		{"text", false, false, []mygo.MenuItem{
			{Role: mygo.RoleCut, Disabled: true}, {Role: mygo.RoleCopy, Disabled: true},
			{Role: mygo.RolePaste, Disabled: true}, {Role: mygo.RoleSelectAll},
		}},
		{"password", true, true, []mygo.MenuItem{{Role: mygo.RolePaste}, {Role: mygo.RoleSelectAll}}},
		{"selection", false, true, []mygo.MenuItem{{Role: mygo.RoleCopy}}},
		{"unknown", true, true, nil},
	} {
		items := editMenuItems(tc.kind, tc.selected, tc.canPaste)
		if len(items) != len(tc.want) {
			t.Fatalf("%s: got %d items, want %d", tc.kind, len(items), len(tc.want))
		}
		for i, item := range items {
			want := tc.want[i]
			if item.Role != want.Role || item.Disabled != want.Disabled {
				t.Errorf("%s item %d: got %q disabled=%t, want %q disabled=%t", tc.kind, i, item.Role, item.Disabled, want.Role, want.Disabled)
			}
		}
	}
}
