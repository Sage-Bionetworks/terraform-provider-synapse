package synapse

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Well-known Synapse principals that can be granted access by name.
var WellKnownPrincipals = map[string]int64{
	"AUTHENTICATED_USERS": 273948,
	"PUBLIC":              273949,
}

// ParsePrincipalID turns a numeric principal ID or the name of a well-known
// principal (PUBLIC, AUTHENTICATED_USERS) into a numeric principal ID.
func ParsePrincipalID(s string) (int64, error) {
	if id, ok := WellKnownPrincipals[strings.ToUpper(strings.TrimSpace(s))]; ok {
		return id, nil
	}
	id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("principal %q is not a numeric principal ID, PUBLIC or AUTHENTICATED_USERS", s)
	}
	return id, nil
}

// Grant is the set of permissions one principal gets.
type Grant struct {
	PrincipalID int64
	AccessType  []string
}

// NormalizeGrants returns grants sorted by principal with upper-cased, sorted
// and de-duplicated access types. A principal listed twice keeps the last
// entry.
func NormalizeGrants(grants []Grant) []Grant {
	byPrincipal := map[int64][]string{}
	for _, g := range grants {
		seen := map[string]bool{}
		var access []string
		for _, a := range g.AccessType {
			a = strings.ToUpper(a)
			if !seen[a] {
				seen[a] = true
				access = append(access, a)
			}
		}
		sort.Strings(access)
		byPrincipal[g.PrincipalID] = access
	}
	out := make([]Grant, 0, len(byPrincipal))
	for p, a := range byPrincipal {
		out = append(out, Grant{PrincipalID: p, AccessType: a})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PrincipalID < out[j].PrincipalID })
	return out
}

// ApplyGrants sets grants on the ACL entries and drops the principals in
// remove. Entries for any other principal are kept as they are, so the
// creator's administrator access is never lost.
func ApplyGrants(entries []ResourceAccess, grants []Grant, remove map[int64]bool) []ResourceAccess {
	normalized := NormalizeGrants(grants)
	managed := map[int64]bool{}
	for _, g := range normalized {
		managed[g.PrincipalID] = true
	}
	out := make([]ResourceAccess, 0, len(entries)+len(managed))
	for _, e := range entries {
		if managed[e.PrincipalID] || remove[e.PrincipalID] {
			continue
		}
		out = append(out, e)
	}
	for _, g := range normalized {
		if len(g.AccessType) > 0 {
			out = append(out, ResourceAccess(g))
		}
	}
	return out
}

// GrantsFor returns the ACL entries of the given principals as grants. With
// no principals, every entry is returned.
func GrantsFor(entries []ResourceAccess, principals map[int64]bool) []Grant {
	var out []Grant
	for _, e := range entries {
		if len(principals) == 0 || principals[e.PrincipalID] {
			out = append(out, Grant(e))
		}
	}
	return NormalizeGrants(out)
}
