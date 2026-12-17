package synapse

import (
	"reflect"
	"testing"
)

func TestParsePrincipalID(t *testing.T) {
	cases := []struct {
		in      string
		want    int64
		wantErr bool
	}{
		{"3412345", 3412345, false},
		{" 42 ", 42, false},
		{"PUBLIC", 273949, false},
		{"public", 273949, false},
		{"AUTHENTICATED_USERS", 273948, false},
		{"authenticated_users", 273948, false},
		{"", 0, true},
		{"syn123", 0, true},
		{"ANYONE", 0, true},
		{"1.5", 0, true},
	}
	for _, c := range cases {
		got, err := ParsePrincipalID(c.in)
		if (err != nil) != c.wantErr {
			t.Errorf("ParsePrincipalID(%q) error = %v, wantErr %v", c.in, err, c.wantErr)
			continue
		}
		if got != c.want {
			t.Errorf("ParsePrincipalID(%q) = %d, want %d", c.in, got, c.want)
		}
	}
}

func TestNormalizeGrants(t *testing.T) {
	got := NormalizeGrants([]Grant{
		{PrincipalID: 20, AccessType: []string{"read", "DOWNLOAD", "READ"}},
		{PrincipalID: 10, AccessType: []string{"UPDATE"}},
		{PrincipalID: 20, AccessType: []string{"create", "read"}}, // later entry wins
	})
	want := []Grant{
		{PrincipalID: 10, AccessType: []string{"UPDATE"}},
		{PrincipalID: 20, AccessType: []string{"CREATE", "READ"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("NormalizeGrants = %+v, want %+v", got, want)
	}
	if got := NormalizeGrants(nil); len(got) != 0 {
		t.Errorf("NormalizeGrants(nil) = %+v, want empty", got)
	}
}

func TestApplyGrants(t *testing.T) {
	creator := ResourceAccess{PrincipalID: 1, AccessType: []string{"CHANGE_PERMISSIONS", "READ"}}
	other := ResourceAccess{PrincipalID: 2, AccessType: []string{"READ"}}
	stale := ResourceAccess{PrincipalID: 3, AccessType: []string{"READ", "UPDATE"}}
	removed := ResourceAccess{PrincipalID: 4, AccessType: []string{"READ"}}
	entries := []ResourceAccess{creator, other, stale, removed}

	got := ApplyGrants(entries, []Grant{
		{PrincipalID: 3, AccessType: []string{"download", "READ"}}, // replaces the stale entry
		{PrincipalID: 5, AccessType: []string{"READ"}},             // new principal
		{PrincipalID: 6, AccessType: nil},                          // empty access is dropped
	}, map[int64]bool{4: true})

	want := []ResourceAccess{
		creator,
		other,
		{PrincipalID: 3, AccessType: []string{"DOWNLOAD", "READ"}},
		{PrincipalID: 5, AccessType: []string{"READ"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ApplyGrants = %+v, want %+v", got, want)
	}

	// The input entries are not modified.
	if !reflect.DeepEqual(entries, []ResourceAccess{creator, other, stale, removed}) {
		t.Errorf("ApplyGrants modified its input: %+v", entries)
	}
}

func TestApplyGrantsEmptyAccessRemovesExistingEntry(t *testing.T) {
	got := ApplyGrants([]ResourceAccess{{PrincipalID: 7, AccessType: []string{"READ"}}}, []Grant{{PrincipalID: 7}}, nil)
	if len(got) != 0 {
		t.Errorf("ApplyGrants = %+v, want no entries", got)
	}
}

func TestGrantsFor(t *testing.T) {
	entries := []ResourceAccess{
		{PrincipalID: 30, AccessType: []string{"READ", "DOWNLOAD"}},
		{PrincipalID: 10, AccessType: []string{"READ"}},
		{PrincipalID: 20, AccessType: []string{"UPDATE"}},
	}
	got := GrantsFor(entries, map[int64]bool{30: true, 10: true, 99: true})
	want := []Grant{
		{PrincipalID: 10, AccessType: []string{"READ"}},
		{PrincipalID: 30, AccessType: []string{"DOWNLOAD", "READ"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("GrantsFor(managed) = %+v, want %+v", got, want)
	}

	all := GrantsFor(entries, nil)
	if len(all) != 3 || all[0].PrincipalID != 10 || all[1].PrincipalID != 20 || all[2].PrincipalID != 30 {
		t.Errorf("GrantsFor(nil) = %+v, want all three sorted", all)
	}
}
