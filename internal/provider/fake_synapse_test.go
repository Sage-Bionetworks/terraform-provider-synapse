package provider

// An in-memory fake of the parts of the Synapse REST API this provider uses,
// so resources can be exercised end to end with the real Terraform CLI
// without touching Synapse. Endpoints are split by domain:
//
//   - this file: server scaffolding, entities, entity ACLs, teams, users
//   - fake_schema_test.go: schema organizations, JSON schemas, bindings
//   - fake_curation_test.go: columns, file uploads, curation tasks
//   - fake_storage_test.go: storage locations, upload settings
//
// The fake checks etags like Synapse does, so a resource that writes with a
// stale etag fails here too.

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Sage-Bionetworks/terraform-provider-synapse/internal/synapse"
)

const (
	fakeToken     = "fake-token"
	fakeUserID    = "1000"
	fakeRootID    = "syn4489"
	fakeTimestamp = "2026-01-01T00:00:00.000Z"
)

var fakeAdminAccess = []string{"CHANGE_PERMISSIONS", "CHANGE_SETTINGS", "CREATE", "DELETE", "DOWNLOAD", "MODERATE", "READ", "UPDATE"}

type fakeSynapse struct {
	t   *testing.T
	srv *httptest.Server

	mu       sync.Mutex
	next     int64
	entities map[string]map[string]interface{}
	acls     map[string]*synapse.ACL
	teams    map[string]map[string]interface{}
	requests []string // "METHOD /path?query" of every authenticated request, in order

	// forbidACLDelete makes DELETE /entity/{id}/acl answer 403 for these
	// entities, as Synapse does when the caller may not change permissions.
	forbidACLDelete map[string]bool

	// tokenUserID is the user the fake token is of: fakeUserID unless
	// SetTokenUser says otherwise.
	tokenUserID string

	// Owned by fake_schema_test.go, fake_curation_test.go and
	// fake_storage_test.go.
	schema   *fakeSchemaState
	curation *fakeCurationState
	storage  *fakeStorageState
}

// newFakeSynapse starts a fake Synapse and points the provider at it through
// environment variables, so test configurations can use `provider "synapse" {}`.
func newFakeSynapse(t *testing.T) *fakeSynapse {
	t.Helper()
	f := &fakeSynapse{
		t:        t,
		next:     100,
		entities: map[string]map[string]interface{}{},
		acls:     map[string]*synapse.ACL{},
		teams:    map[string]map[string]interface{}{},

		forbidACLDelete: map[string]bool{},
		tokenUserID:     fakeUserID,
	}
	mux := http.NewServeMux()
	f.registerCore(mux)
	f.registerSchema(mux)
	f.registerCuration(mux)
	f.registerStorage(mux)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("fake synapse: unexpected request %s %s", r.Method, r.URL.String())
		writeFakeError(w, http.StatusNotImplemented, "not implemented by the fake")
	})
	f.srv = httptest.NewServer(f.authenticate(mux))
	t.Cleanup(f.srv.Close)

	t.Setenv("SYNAPSE_AUTH_TOKEN", fakeToken)
	t.Setenv("SYNAPSE_REPO_ENDPOINT", f.srv.URL+"/repo/v1")
	t.Setenv("SYNAPSE_FILE_ENDPOINT", f.srv.URL+"/file/v1")
	t.Setenv("SYNAPSE_STAGING", "")
	return f
}

// authenticate rejects requests without the fake token and serializes the
// handlers, which all share the fake's maps. Requests to /storage/ are
// presigned uploads and carry no token.
func (f *fakeSynapse) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/storage/") && r.Header.Get("Authorization") != "Bearer "+fakeToken {
			writeFakeError(w, http.StatusUnauthorized, "missing or wrong token")
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		f.requests = append(f.requests, r.Method+" "+r.URL.RequestURI())
		next.ServeHTTP(w, r)
	})
}

// ── helpers shared by every fake_*_test.go file ─────────────────────────────

func (f *fakeSynapse) newID() int64 {
	f.next++
	return f.next
}

func (f *fakeSynapse) newEtag() string {
	return fmt.Sprintf("etag-%d", f.newID())
}

func writeFakeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeFakeError(w http.ResponseWriter, status int, reason string) {
	writeFakeJSON(w, status, map[string]string{"reason": reason})
}

// decodeFake decodes a JSON request body, answering 400 on failure.
func decodeFake(w http.ResponseWriter, r *http.Request, v interface{}) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeFakeError(w, http.StatusBadRequest, "bad JSON: "+err.Error())
		return false
	}
	return true
}

func fieldString(m map[string]interface{}, key string) string {
	switch v := m[key].(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

func copyFields(m map[string]interface{}) map[string]interface{} {
	b, _ := json.Marshal(m)
	var out map[string]interface{}
	_ = json.Unmarshal(b, &out)
	return out
}

// ── entities ─────────────────────────────────────────────────────────────────

// createEntity stores a new entity, filling in the server-managed fields.
// Projects get a local ACL that makes the caller an administrator.
func (f *fakeSynapse) createEntity(fields map[string]interface{}) (map[string]interface{}, int, string) {
	concrete := fieldString(fields, "concreteType")
	name := fieldString(fields, "name")
	if concrete == "" || name == "" {
		return nil, http.StatusBadRequest, "concreteType and name are required"
	}
	parent := fieldString(fields, "parentId")
	if concrete == synapse.ProjectConcreteType {
		parent = fakeRootID
	} else if _, ok := f.entities[parent]; !ok {
		return nil, http.StatusBadRequest, "parent " + parent + " does not exist"
	}
	if f.siblingNamed(parent, name, "") {
		return nil, http.StatusConflict, fmt.Sprintf("An entity with the name: %s already exists with a parentId: %s", name, parent)
	}
	e := copyFields(fields)
	id := fmt.Sprintf("syn%d", f.newID())
	e["id"] = id
	e["parentId"] = parent
	e["etag"] = f.newEtag()
	e["createdOn"], e["modifiedOn"] = fakeTimestamp, fakeTimestamp
	e["createdBy"], e["modifiedBy"] = fakeUserID, fakeUserID
	if concrete == synapse.RecordSetConcreteType || concrete == synapse.EntityViewConcreteType {
		e["versionNumber"] = 1
	}
	f.entities[id] = e
	if concrete == synapse.ProjectConcreteType {
		uid, _ := strconv.ParseInt(fakeUserID, 10, 64)
		f.acls[id] = &synapse.ACL{ID: id, Etag: f.newEtag(), ResourceAccess: []synapse.ResourceAccess{{PrincipalID: uid, AccessType: fakeAdminAccess}}}
	}
	return e, http.StatusCreated, ""
}

func (f *fakeSynapse) siblingNamed(parent, name, except string) bool {
	for id, e := range f.entities {
		if id != except && fieldString(e, "parentId") == parent && fieldString(e, "name") == name {
			return true
		}
	}
	return false
}

// benefactor returns the entity whose ACL governs id.
func (f *fakeSynapse) benefactor(id string) string {
	for cur := id; cur != "" && cur != fakeRootID; {
		if _, ok := f.acls[cur]; ok {
			return cur
		}
		e, ok := f.entities[cur]
		if !ok {
			break
		}
		cur = fieldString(e, "parentId")
	}
	return fakeRootID
}

// deleteEntity removes an entity and everything under it.
func (f *fakeSynapse) deleteEntity(id string) {
	for child, e := range f.entities {
		if fieldString(e, "parentId") == id {
			f.deleteEntity(child)
		}
	}
	delete(f.entities, id)
	delete(f.acls, id)
	if f.schema != nil {
		f.schema.forgetEntity(id)
	}
	if f.storage != nil {
		delete(f.storage.settings, id)
	}
}

// SetTokenUser makes the fake token another user's, as when a token is stored
// under the wrong account.
func (f *fakeSynapse) SetTokenUser(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tokenUserID = id
}

// Requests returns the requests the fake has received whose path starts
// with prefix, such as "/repo/v1/entity/", as "METHOD /path?query".
func (f *fakeSynapse) Requests(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.requests {
		if _, p, _ := strings.Cut(r, " "); strings.HasPrefix(p, prefix) {
			out = append(out, r)
		}
	}
	return out
}

// Entity returns a copy of a stored entity, for test checks.
func (f *fakeSynapse) Entity(id string) (map[string]interface{}, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e, ok := f.entities[id]
	if !ok {
		return nil, false
	}
	return copyFields(e), true
}

// LocalACL returns a copy of an entity's local ACL, or nil, for test checks.
func (f *fakeSynapse) LocalACL(id string) *synapse.ACL {
	f.mu.Lock()
	defer f.mu.Unlock()
	acl, ok := f.acls[id]
	if !ok {
		return nil
	}
	cp := *acl
	cp.ResourceAccess = append([]synapse.ResourceAccess(nil), acl.ResourceAccess...)
	return &cp
}

// SetLocalACL replaces (or with nil, deletes) an entity's local ACL, to
// simulate changes made outside Terraform.
func (f *fakeSynapse) SetLocalACL(id string, entries []synapse.ResourceAccess) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if entries == nil {
		delete(f.acls, id)
		return
	}
	f.acls[id] = &synapse.ACL{ID: id, Etag: f.newEtag(), ResourceAccess: entries}
}

// ForbidACLDelete makes deleting the entity's local ACL fail with a 403, or
// with false lets it succeed again.
func (f *fakeSynapse) ForbidACLDelete(id string, forbid bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forbidACLDelete[id] = forbid
}

// RequestsTo returns the logged requests with exactly this method and path
// (including any query string), such as RequestsTo("DELETE",
// "/repo/v1/entity/syn1/acl").
func (f *fakeSynapse) RequestsTo(method, path string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, r := range f.requests {
		if r == method+" "+path {
			out = append(out, r)
		}
	}
	return out
}

// EntitiesOfType returns the IDs of stored entities of a concrete type.
func (f *fakeSynapse) EntitiesOfType(concreteType string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ids []string
	for id, e := range f.entities {
		if fieldString(e, "concreteType") == concreteType {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

func (f *fakeSynapse) registerCore(mux *http.ServeMux) {
	mux.HandleFunc("GET /repo/v1/userProfile", func(w http.ResponseWriter, r *http.Request) {
		writeFakeJSON(w, http.StatusOK, map[string]string{"ownerId": f.tokenUserID, "userName": "fake-user"})
	})

	mux.HandleFunc("POST /repo/v1/entity", func(w http.ResponseWriter, r *http.Request) {
		var fields map[string]interface{}
		if !decodeFake(w, r, &fields) {
			return
		}
		e, status, reason := f.createEntity(fields)
		if e == nil {
			writeFakeError(w, status, reason)
			return
		}
		writeFakeJSON(w, status, e)
	})

	mux.HandleFunc("GET /repo/v1/entity/{id}", func(w http.ResponseWriter, r *http.Request) {
		e, ok := f.entities[r.PathValue("id")]
		if !ok {
			writeFakeError(w, http.StatusNotFound, "entity does not exist")
			return
		}
		writeFakeJSON(w, http.StatusOK, e)
	})

	mux.HandleFunc("PUT /repo/v1/entity/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		old, ok := f.entities[id]
		if !ok {
			writeFakeError(w, http.StatusNotFound, "entity does not exist")
			return
		}
		var fields map[string]interface{}
		if !decodeFake(w, r, &fields) {
			return
		}
		if fieldString(fields, "etag") != fieldString(old, "etag") {
			writeFakeError(w, http.StatusPreconditionFailed, "etag mismatch")
			return
		}
		if fieldString(fields, "id") != id || fieldString(fields, "concreteType") != fieldString(old, "concreteType") {
			writeFakeError(w, http.StatusBadRequest, "id and concreteType cannot change")
			return
		}
		parent := fieldString(fields, "parentId")
		if fieldString(old, "concreteType") == synapse.ProjectConcreteType {
			parent = fakeRootID
		} else if _, ok := f.entities[parent]; !ok || parent == id {
			writeFakeError(w, http.StatusBadRequest, "parent "+parent+" does not exist")
			return
		}
		if f.siblingNamed(parent, fieldString(fields, "name"), id) {
			writeFakeError(w, http.StatusConflict, "name already used in the parent")
			return
		}
		e := copyFields(fields)
		e["parentId"] = parent
		e["etag"] = f.newEtag()
		e["createdOn"], e["createdBy"] = old["createdOn"], old["createdBy"]
		e["modifiedOn"], e["modifiedBy"] = fakeTimestamp, fakeUserID
		f.entities[id] = e
		writeFakeJSON(w, http.StatusOK, e)
	})

	mux.HandleFunc("DELETE /repo/v1/entity/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, ok := f.entities[id]; !ok {
			writeFakeError(w, http.StatusNotFound, "entity does not exist")
			return
		}
		f.deleteEntity(id)
		w.WriteHeader(http.StatusOK)
	})

	mux.HandleFunc("GET /repo/v1/entity/{id}/path", func(w http.ResponseWriter, r *http.Request) {
		var path []map[string]string
		for cur := r.PathValue("id"); cur != fakeRootID; {
			e, ok := f.entities[cur]
			if !ok {
				writeFakeError(w, http.StatusNotFound, "entity does not exist")
				return
			}
			path = append([]map[string]string{{"id": cur, "name": fieldString(e, "name"), "type": fieldString(e, "concreteType")}}, path...)
			cur = fieldString(e, "parentId")
		}
		path = append([]map[string]string{{"id": fakeRootID, "name": "root", "type": synapse.FolderConcreteType}}, path...)
		writeFakeJSON(w, http.StatusOK, map[string]interface{}{"path": path})
	})

	mux.HandleFunc("GET /repo/v1/entity/{id}/benefactor", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, ok := f.entities[id]; !ok {
			writeFakeError(w, http.StatusNotFound, "entity does not exist")
			return
		}
		writeFakeJSON(w, http.StatusOK, map[string]string{"id": f.benefactor(id)})
	})

	mux.HandleFunc("GET /repo/v1/entity/{id}/uploadDestination", func(w http.ResponseWriter, r *http.Request) {
		if _, ok := f.entities[r.PathValue("id")]; !ok {
			writeFakeError(w, http.StatusNotFound, "entity does not exist")
			return
		}
		writeFakeJSON(w, http.StatusOK, map[string]interface{}{
			"concreteType":      "org.sagebionetworks.repo.model.file.S3UploadDestination",
			"storageLocationId": 1,
		})
	})

	mux.HandleFunc("GET /repo/v1/entity/{id}/acl", func(w http.ResponseWriter, r *http.Request) {
		acl, ok := f.acls[r.PathValue("id")]
		if !ok {
			writeFakeError(w, http.StatusNotFound, "the entity inherits its ACL from its benefactor")
			return
		}
		writeFakeJSON(w, http.StatusOK, acl)
	})

	mux.HandleFunc("POST /repo/v1/entity/{id}/acl", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, ok := f.entities[id]; !ok {
			writeFakeError(w, http.StatusNotFound, "entity does not exist")
			return
		}
		if _, ok := f.acls[id]; ok {
			writeFakeError(w, http.StatusConflict, "the entity already has an ACL")
			return
		}
		var acl synapse.ACL
		if !decodeFake(w, r, &acl) {
			return
		}
		acl.ID, acl.Etag = id, f.newEtag()
		f.acls[id] = &acl
		writeFakeJSON(w, http.StatusCreated, acl)
	})

	mux.HandleFunc("PUT /repo/v1/entity/{id}/acl", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		old, ok := f.acls[id]
		if !ok {
			writeFakeError(w, http.StatusNotFound, "the entity inherits its ACL from its benefactor")
			return
		}
		var acl synapse.ACL
		if !decodeFake(w, r, &acl) {
			return
		}
		if acl.Etag != old.Etag {
			writeFakeError(w, http.StatusPreconditionFailed, "etag mismatch")
			return
		}
		acl.ID, acl.Etag = id, f.newEtag()
		f.acls[id] = &acl
		writeFakeJSON(w, http.StatusOK, acl)
	})

	mux.HandleFunc("DELETE /repo/v1/entity/{id}/acl", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		e, ok := f.entities[id]
		if !ok {
			writeFakeError(w, http.StatusNotFound, "entity does not exist")
			return
		}
		if fieldString(e, "concreteType") == synapse.ProjectConcreteType {
			writeFakeError(w, http.StatusForbidden, "cannot delete the ACL of a project")
			return
		}
		if f.forbidACLDelete[id] {
			writeFakeError(w, http.StatusForbidden, "you lack CHANGE_PERMISSIONS on "+id)
			return
		}
		if _, ok := f.acls[id]; !ok {
			writeFakeError(w, http.StatusNotFound, "the entity inherits its ACL from its benefactor")
			return
		}
		delete(f.acls, id)
		w.WriteHeader(http.StatusOK)
	})

	mux.HandleFunc("POST /repo/v1/entity/children", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ParentID string `json:"parentId"`
		}
		if !decodeFake(w, r, &req) {
			return
		}
		page := []map[string]string{}
		for id, e := range f.entities {
			if fieldString(e, "parentId") == req.ParentID && fieldString(e, "concreteType") == synapse.FolderConcreteType {
				page = append(page, map[string]string{"id": id, "name": fieldString(e, "name"), "type": synapse.FolderConcreteType})
			}
		}
		writeFakeJSON(w, http.StatusOK, map[string]interface{}{"page": page})
	})

	mux.HandleFunc("POST /repo/v1/team", func(w http.ResponseWriter, r *http.Request) {
		var team map[string]interface{}
		if !decodeFake(w, r, &team) {
			return
		}
		for _, t := range f.teams {
			if fieldString(t, "name") == fieldString(team, "name") {
				writeFakeError(w, http.StatusConflict, "team name already used")
				return
			}
		}
		id := strconv.FormatInt(f.newID(), 10)
		team["id"], team["etag"] = id, f.newEtag()
		team["createdOn"], team["modifiedOn"] = fakeTimestamp, fakeTimestamp
		team["createdBy"], team["modifiedBy"] = fakeUserID, fakeUserID
		if _, ok := team["canPublicJoin"]; !ok {
			team["canPublicJoin"] = false
		}
		f.teams[id] = team
		writeFakeJSON(w, http.StatusCreated, team)
	})

	mux.HandleFunc("GET /repo/v1/team/{id}", func(w http.ResponseWriter, r *http.Request) {
		team, ok := f.teams[r.PathValue("id")]
		if !ok {
			writeFakeError(w, http.StatusNotFound, "team does not exist")
			return
		}
		writeFakeJSON(w, http.StatusOK, team)
	})

	mux.HandleFunc("PUT /repo/v1/team", func(w http.ResponseWriter, r *http.Request) {
		var team map[string]interface{}
		if !decodeFake(w, r, &team) {
			return
		}
		id := fieldString(team, "id")
		old, ok := f.teams[id]
		if !ok {
			writeFakeError(w, http.StatusNotFound, "team does not exist")
			return
		}
		if fieldString(team, "etag") != fieldString(old, "etag") {
			writeFakeError(w, http.StatusPreconditionFailed, "etag mismatch")
			return
		}
		team["etag"], team["modifiedOn"] = f.newEtag(), fakeTimestamp
		f.teams[id] = team
		writeFakeJSON(w, http.StatusOK, team)
	})

	mux.HandleFunc("DELETE /repo/v1/team/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, ok := f.teams[id]; !ok {
			writeFakeError(w, http.StatusNotFound, "team does not exist")
			return
		}
		delete(f.teams, id)
		w.WriteHeader(http.StatusOK)
	})
}
