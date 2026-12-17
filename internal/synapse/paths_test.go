package synapse

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Malformed IDs that would change the request if pasted into a path: "#"
// and "?" cut it short (DELETE /entity/syn123#/schema/binding deletes the
// entity itself), "/" and ".." point it at another object.
var malformedEntityIDs = []string{
	"syn123#", "syn123?x", "syn1/../2", "syn1/acl", "../syn1", "syn1%2F..", "syn1 ", " syn1", "syn1\n",
	"", "syn", "123", "SYN123", "syn12a", "syn1.2",
}

var malformedNumericIDs = []string{
	"42#", "42?x", "42/../1", "../42", "42%2F", "", "-1", "4 2", "team42", "4.2",
}

var malformedSchemaURIs = []string{
	"org-Name?-1.0.0", "my.org-Bio-1.0.0#", "my.org-Bio?x", "my.org-Bio/../x-1.0.0", "my.org-Bio-1.0.0/..",
	"my.org-Bio%2F-1.0.0", "../my.org-Bio", "my.org-Bio-1.0", "my.org-Bio-v1.0.0", "2org-Bio-1.0.0", "",
}

// assertNothingSent fails if the client sent any request at all.
func assertNothingSent(t *testing.T, s *testServer) {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.requests {
		t.Errorf("request reached the server: %s %s", r.Method, r.Path)
	}
}

func TestMalformedEntityIDsNeverReachTheServer(t *testing.T) {
	calls := map[string]func(c *Client, id string) error{
		"GetEntity": func(c *Client, id string) error { _, err := c.GetEntity(context.Background(), id); return err },
		"UpdateEntity": func(c *Client, id string) error {
			_, err := c.UpdateEntity(context.Background(), id, func(map[string]interface{}) {})
			return err
		},
		"DeleteEntity":  func(c *Client, id string) error { return c.DeleteEntity(context.Background(), id) },
		"GetEntityPath": func(c *Client, id string) error { _, err := c.GetEntityPath(context.Background(), id); return err },
		"ProjectIDOf":   func(c *Client, id string) error { _, err := c.ProjectIDOf(context.Background(), id); return err },
		"GetUploadDestination": func(c *Client, id string) error {
			_, err := c.GetUploadDestination(context.Background(), id)
			return err
		},
		"GetFolder": func(c *Client, id string) error { _, err := c.GetFolder(context.Background(), id); return err },
		"UpdateFolder": func(c *Client, id string) error {
			_, err := c.UpdateFolder(context.Background(), id, "e", "n", "", "syn1")
			return err
		},
		"DeleteFolder": func(c *Client, id string) error { return c.DeleteFolder(context.Background(), id) },
		"GetProject":   func(c *Client, id string) error { _, err := c.GetProject(context.Background(), id); return err },
		"UpdateProject": func(c *Client, id string) error {
			_, err := c.UpdateProject(context.Background(), id, "e", "n", "")
			return err
		},
		"DeleteProject": func(c *Client, id string) error { return c.DeleteProject(context.Background(), id) },
		"HasLocalACL":   func(c *Client, id string) error { _, err := c.HasLocalACL(context.Background(), id); return err },
		"GetACL":        func(c *Client, id string) error { _, err := c.GetACL(context.Background(), id); return err },
		"UpsertACL":     func(c *Client, id string) error { _, err := c.UpsertACL(context.Background(), id, &ACL{}); return err },
		"DeleteACL":     func(c *Client, id string) error { return c.DeleteACL(context.Background(), id) },
		"ResetACLToCurrentUser": func(c *Client, id string) error {
			return c.ResetACLToCurrentUser(context.Background(), id)
		},
		"RemoveACL": func(c *Client, id string) error { return c.RemoveACL(context.Background(), id) },
		"GetEntityColumnNames": func(c *Client, id string) error {
			_, err := c.GetEntityColumnNames(context.Background(), id)
			return err
		},
		"BindJSONSchema": func(c *Client, id string) error {
			_, err := c.BindJSONSchema(context.Background(), id, "my.org-Bio-1.0.0", false)
			return err
		},
		"GetJSONSchemaBinding": func(c *Client, id string) error {
			_, err := c.GetJSONSchemaBinding(context.Background(), id)
			return err
		},
		"UnbindJSONSchema": func(c *Client, id string) error { return c.UnbindJSONSchema(context.Background(), id) },
		"CreateRecordSet": func(c *Client, id string) error {
			_, err := c.CreateRecordSet(context.Background(), "r", "", id, []string{"a"}, []string{"a"})
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			s := newTestServer(t)
			c := s.client()
			for _, id := range malformedEntityIDs {
				err := call(c, id)
				if err == nil {
					t.Errorf("%s(%q) succeeded", name, id)
				} else if IsNotFound(err) {
					t.Errorf("%s(%q) = a not-found error, which resources treat as already gone: %v", name, id, err)
				}
			}
			assertNothingSent(t, s)
		})
	}
}

func TestMalformedNumericIDsNeverReachTheServer(t *testing.T) {
	calls := map[string]func(c *Client, id string) error{
		"GetTeam": func(c *Client, id string) error { _, err := c.GetTeam(context.Background(), id); return err },
		"UpdateTeam": func(c *Client, id string) error {
			_, err := c.UpdateTeam(context.Background(), id, "n", "", false)
			return err
		},
		"DeleteTeam": func(c *Client, id string) error { return c.DeleteTeam(context.Background(), id) },
		"GetCurationTask": func(c *Client, id string) error {
			_, err := c.GetCurationTask(context.Background(), id)
			return err
		},
		"UpdateCurationTask": func(c *Client, id string) error {
			_, err := c.UpdateCurationTask(context.Background(), id, func(map[string]interface{}) {})
			return err
		},
		"DeleteCurationTask": func(c *Client, id string) error { return c.DeleteCurationTask(context.Background(), id) },
		"DeleteOrganization": func(c *Client, id string) error { return c.DeleteOrganization(context.Background(), id) },
		"GetOrganizationACL": func(c *Client, id string) error {
			_, err := c.GetOrganizationACL(context.Background(), id)
			return err
		},
		"SetOrganizationGrants": func(c *Client, id string) error {
			return c.SetOrganizationGrants(context.Background(), id, nil, nil)
		},
		"GetColumnModel": func(c *Client, id string) error { _, err := c.GetColumnModel(context.Background(), id); return err },
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			s := newTestServer(t)
			c := s.client()
			for _, id := range malformedNumericIDs {
				if err := call(c, id); err == nil {
					t.Errorf("%s(%q) succeeded", name, id)
				}
			}
			assertNothingSent(t, s)
		})
	}
}

func TestMalformedSchemaURIsNeverReachTheServer(t *testing.T) {
	s := newTestServer(t)
	c := s.client()
	ctx := context.Background()
	for _, uri := range malformedSchemaURIs {
		if _, err := c.GetJSONSchemaBody(ctx, uri); err == nil {
			t.Errorf("GetJSONSchemaBody(%q) succeeded", uri)
		}
		if err := c.DeleteJSONSchema(ctx, uri); err == nil {
			t.Errorf("DeleteJSONSchema(%q) succeeded", uri)
		}
	}
	for _, parts := range [][3]string{
		{"org", "Name?", "1.0.0"}, {"my.org", "Bio/..", "1.0.0"}, {"my.org", "Bio", "1.0.0#"}, {"my.org/..", "Bio", "1.0.0"},
	} {
		if _, err := c.RegisterJSONSchema(ctx, parts[0], parts[1], parts[2], []byte(`{}`)); err == nil {
			t.Errorf("RegisterJSONSchema(%q) succeeded", parts)
		}
	}
	assertNothingSent(t, s)
}

// The deletes the security review found: a destroy after importing
// "syn123#" or "org-Name?-1.0.0" must not delete the entity or every version
// of the schema.
func TestTruncatedDeletesAreRefused(t *testing.T) {
	s := newTestServer(t)
	s.handle("/", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, map[string]string{}) })
	c := s.client()
	ctx := context.Background()
	if err := c.UnbindJSONSchema(ctx, "syn123#"); err == nil {
		t.Error("UnbindJSONSchema(syn123#) succeeded")
	}
	if err := c.DeleteEntity(ctx, "syn123?x"); err == nil {
		t.Error("DeleteEntity(syn123?x) succeeded")
	}
	if err := c.DeleteJSONSchema(ctx, "org-Name?-1.0.0"); err == nil {
		t.Error("DeleteJSONSchema(org-Name?-1.0.0) succeeded")
	}
	assertNothingSent(t, s)
}

func TestValidIDsStillReachTheServer(t *testing.T) {
	s := newTestServer(t)
	s.handle("/", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, map[string]string{}) })
	c := s.client()
	ctx := context.Background()
	if err := c.UnbindJSONSchema(ctx, "syn123"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteTeam(ctx, "3412345"); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteJSONSchema(ctx, "my.org-Bio.specimen-1.0.0"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetJSONSchemaBody(ctx, "my.org-Bio"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetDefaultViewColumns(ctx, 9); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"DELETE /repo/v1/entity/syn123/schema/binding",
		"DELETE /repo/v1/team/3412345",
		"DELETE /repo/v1/schema/type/registered/my.org-Bio.specimen-1.0.0",
		"GET /repo/v1/schema/type/registered/my.org-Bio",
		"GET /repo/v1/column/tableview/defaults?viewEntityType=entityview&viewTypeMask=9",
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.requests) != len(want) {
		t.Fatalf("sent %d requests, want %d", len(s.requests), len(want))
	}
	for i, r := range s.requests {
		if got := r.Method + " " + r.Path; got != want[i] {
			t.Errorf("request %d = %s, want %s", i, got, want[i])
		}
	}
}

func TestValidateEntityID(t *testing.T) {
	for _, id := range []string{"syn1", "syn12345678", "syn0"} {
		if err := ValidateEntityID(id); err != nil {
			t.Errorf("ValidateEntityID(%q) = %v", id, err)
		}
	}
	for _, id := range malformedEntityIDs {
		if err := ValidateEntityID(id); err == nil {
			t.Errorf("ValidateEntityID(%q) = nil, want an error", id)
		}
	}
}

func TestValidateNumericID(t *testing.T) {
	for _, id := range []string{"0", "42", "3412345"} {
		if err := ValidateNumericID("team", id); err != nil {
			t.Errorf("ValidateNumericID(%q) = %v", id, err)
		}
	}
	for _, id := range malformedNumericIDs {
		err := ValidateNumericID("team", id)
		if err == nil {
			t.Errorf("ValidateNumericID(%q) = nil, want an error", id)
		} else if !strings.Contains(err.Error(), "team ID") {
			t.Errorf("ValidateNumericID(%q) error does not name the kind: %v", id, err)
		}
	}
}

func TestReqPath(t *testing.T) {
	cases := []struct {
		got  apiPath
		want string
	}{
		{reqPath("/entity"), "/entity"},
		{reqPath("/entity/{id}/acl", asEntityID("syn9")), "/entity/syn9/acl"},
		{reqPath("/file/multipart/{uploadId}/add/{part}", asSegment("9"), asSegment("1")).
			withQuery(url.Values{"partMD5Hex": {"ab"}}), "/file/multipart/9/add/1?partMD5Hex=ab"},
		// Opaque values are escaped into a single segment.
		{reqPath("/x/{token}", asSegment("a/b?c#d e")), "/x/a%2Fb%3Fc%23d%20e"},
		// Query values cannot add parameters.
		{reqPath("/schema/organization").withQuery(url.Values{"name": {"my.org&x=1#y"}}), "/schema/organization?name=my.org%26x%3D1%23y"},
	}
	for _, c := range cases {
		if err := c.got.check(); err != nil {
			t.Errorf("%q: %v", c.want, err)
			continue
		}
		if c.got.String() != c.want {
			t.Errorf("path = %q, want %q", c.got.String(), c.want)
		}
	}

	bad := map[string]apiPath{
		"zero value":                 {},
		"ID pasted into template":    reqPath("/entity/syn123"),
		"truncating ID in template":  reqPath("/entity/" + "syn123#" + "/acl"),
		"query in template":          reqPath("/column/tableview/defaults?viewTypeMask=1"),
		"traversal in template":      reqPath("/entity/../team"),
		"relative template":          reqPath("entity/{id}", asEntityID("syn1")),
		"empty segment":              reqPath("/entity//acl"),
		"too few values":             reqPath("/entity/{id}/acl"),
		"too many values":            reqPath("/entity", asEntityID("syn1")),
		"bad entity ID":              reqPath("/entity/{id}", asEntityID("syn1/../2")),
		"bad numeric ID":             reqPath("/team/{id}", asNumericID("team", "1?x")),
		"bad schema URI":             reqPath("/schema/type/registered/{uri}", asSchemaURI("org-Name?-1.0.0")),
		"dot-dot segment":            reqPath("/x/{token}", asSegment("..")),
		"dot segment":                reqPath("/x/{token}", asSegment(".")),
		"empty segment value":        reqPath("/x/{token}", asSegment("")),
		"error survives withQuery()": reqPath("/entity/{id}", asEntityID("syn1#")).withQuery(url.Values{"a": {"b"}}),
	}
	for name, p := range bad {
		if err := p.check(); err == nil {
			t.Errorf("%s: path %q was accepted", name, p.String())
		}
	}
}
