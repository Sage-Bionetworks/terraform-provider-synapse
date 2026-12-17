package synapse

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// testServer is an httptest server whose handlers are registered with Go
// 1.22 method patterns. Every request is recorded.
type testServer struct {
	t   *testing.T
	srv *httptest.Server
	mux *http.ServeMux

	mu       sync.Mutex
	requests []recordedRequest
}

type recordedRequest struct {
	Method string
	Path   string // including the query
	Header http.Header
	Body   []byte
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	s := &testServer{t: t, mux: http.NewServeMux()}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		s.mu.Lock()
		s.requests = append(s.requests, recordedRequest{Method: r.Method, Path: r.URL.RequestURI(), Header: r.Header.Clone(), Body: body})
		s.mu.Unlock()
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		s.mux.ServeHTTP(w, r)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *testServer) handle(pattern string, h http.HandlerFunc) { s.mux.HandleFunc(pattern, h) }

func (s *testServer) client() *Client {
	return NewClientWithOptions(Options{
		AuthToken:      "test-token",
		RepoEndpoint:   s.srv.URL + "/repo/v1",
		FileEndpoint:   s.srv.URL + "/file/v1",
		UserAgent:      "test-agent/1.0",
		RetryBaseDelay: time.Millisecond,
		PollInterval:   time.Millisecond,
	})
}

// find returns the recorded requests with the given method and path prefix.
func (s *testServer) find(method, pathPrefix string) []recordedRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []recordedRequest
	for _, r := range s.requests {
		if r.Method == method && strings.HasPrefix(r.Path, pathPrefix) {
			out = append(out, r)
		}
	}
	return out
}

func (s *testServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.requests)
}

func reply(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeBody(t *testing.T, r recordedRequest, v interface{}) {
	t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		t.Fatalf("decoding body of %s %s: %v\n%s", r.Method, r.Path, err, r.Body)
	}
}

// ── transport ────────────────────────────────────────────────────────────────

func TestRequestSendsHeaders(t *testing.T) {
	s := newTestServer(t)
	s.handle("GET /repo/v1/userProfile", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]string{"ownerId": "77", "userName": "me"})
	})
	profile, err := s.client().GetMyProfile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if profile.OwnerID != "77" || profile.UserName != "me" {
		t.Errorf("profile = %+v", profile)
	}
	req := s.find("GET", "/repo/v1/userProfile")[0]
	if got := req.Header.Get("Authorization"); got != "Bearer test-token" {
		t.Errorf("Authorization = %q", got)
	}
	if got := req.Header.Get("User-Agent"); got != "test-agent/1.0" {
		t.Errorf("User-Agent = %q", got)
	}
	if got := req.Header.Get("Accept"); got != "application/json" {
		t.Errorf("Accept = %q", got)
	}
}

func TestDefaultsToProduction(t *testing.T) {
	c := NewClient("tok")
	if c.RepoEndpoint() != ProductionRepoEndpoint || c.fileURL != ProductionFileEndpoint {
		t.Errorf("endpoints = %s %s", c.RepoEndpoint(), c.fileURL)
	}
	if c.userAgent == "" || c.maxRetries != 5 {
		t.Errorf("defaults = %q %d", c.userAgent, c.maxRetries)
	}
	if got := NewClientWithOptions(Options{RepoEndpoint: "https://x/repo/v1/"}).RepoEndpoint(); got != "https://x/repo/v1" {
		t.Errorf("trailing slash kept: %s", got)
	}
}

func TestRetriesThrottledAndUnavailable(t *testing.T) {
	s := newTestServer(t)
	calls := 0
	s.handle("GET /repo/v1/entity/syn1", func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch calls {
		case 1:
			reply(w, http.StatusServiceUnavailable, map[string]string{"reason": "busy"})
		case 2:
			reply(w, http.StatusTooManyRequests, map[string]string{"reason": "slow down"})
		default:
			reply(w, 200, map[string]string{"id": "syn1", "name": "n", "concreteType": FolderConcreteType})
		}
	})
	e, err := s.client().GetEntity(context.Background(), "syn1")
	if err != nil {
		t.Fatal(err)
	}
	if e.Name != "n" || calls != 3 {
		t.Errorf("entity %+v after %d calls", e, calls)
	}
}

func TestRetriesResendTheBody(t *testing.T) {
	s := newTestServer(t)
	calls := 0
	s.handle("POST /repo/v1/entity", func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			reply(w, http.StatusTooManyRequests, nil)
			return
		}
		reply(w, 201, map[string]string{"id": "syn2"})
	})
	if _, err := s.client().CreateEntity(context.Background(), map[string]string{"name": "x"}); err != nil {
		t.Fatal(err)
	}
	reqs := s.find("POST", "/repo/v1/entity")
	if len(reqs) != 2 || string(reqs[0].Body) != string(reqs[1].Body) || len(reqs[1].Body) == 0 {
		t.Errorf("bodies = %q", reqs)
	}
}

// A gateway error may come after the server created the object, so a POST is
// not retried on one: retrying could create a duplicate.
func TestPostNotRetriedOnGatewayError(t *testing.T) {
	s := newTestServer(t)
	s.handle("POST /repo/v1/entity", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusBadGateway, nil)
	})
	_, err := s.client().CreateEntity(context.Background(), map[string]string{"name": "x"})
	if !IsStatus(err, http.StatusBadGateway) {
		t.Fatalf("err = %v, want a 502 APIError", err)
	}
	if n := len(s.find("POST", "/repo/v1/entity")); n != 1 {
		t.Errorf("POST sent %d times, want 1", n)
	}
}

// dropConnection closes the connection without a response, as a load
// balancer does when it drops a connection mid-request.
func dropConnection(t *testing.T, w http.ResponseWriter) {
	t.Helper()
	hj, ok := w.(http.Hijacker)
	if !ok {
		t.Error("the response writer cannot hijack the connection")
		return
	}
	conn, _, err := hj.Hijack()
	if err != nil {
		t.Error(err)
		return
	}
	_ = conn.Close()
}

func TestRetriesDroppedConnection(t *testing.T) {
	s := newTestServer(t)
	attempts := 0
	s.handle("GET /repo/v1/entity/syn1", func(w http.ResponseWriter, r *http.Request) {
		if attempts++; attempts == 1 {
			dropConnection(t, w)
			return
		}
		reply(w, http.StatusOK, map[string]string{"id": "syn1"})
	})
	e, err := s.client().GetEntity(context.Background(), "syn1")
	if err != nil {
		t.Fatalf("GetEntity: %v", err)
	}
	if e.ID != "syn1" || attempts < 2 {
		t.Errorf("got %q after %d attempts, want syn1 after a retry", e.ID, attempts)
	}
}

func TestPostNotRetriedOnDroppedConnection(t *testing.T) {
	s := newTestServer(t)
	s.handle("POST /repo/v1/entity", func(w http.ResponseWriter, r *http.Request) {
		dropConnection(t, w)
	})
	if _, err := s.client().CreateEntity(context.Background(), map[string]string{"name": "x"}); err == nil {
		t.Fatal("CreateEntity succeeded on a dropped connection")
	}
	if n := len(s.find("POST", "/repo/v1/entity")); n != 1 {
		t.Errorf("POST sent %d times, want 1: it may have been processed", n)
	}
}

func TestRetriesWhenConnectionRefused(t *testing.T) {
	// Nothing listens on the address, so nothing was sent and even a POST is
	// retried, up to MaxRetries.
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	c := NewClientWithOptions(Options{AuthToken: "t", RepoEndpoint: "http://" + addr + "/repo/v1", MaxRetries: 2, RetryBaseDelay: time.Millisecond})
	start := time.Now()
	_, err = c.CreateEntity(context.Background(), map[string]string{"name": "x"})
	var op *net.OpError
	if !errors.As(err, &op) || op.Op != "dial" {
		t.Fatalf("err = %v, want a dial error", err)
	}
	if time.Since(start) < 3*time.Millisecond {
		t.Errorf("gave up after %v, want 2 retries with backoff (1ms + 2ms)", time.Since(start))
	}
}

func TestGivesUpAfterMaxRetries(t *testing.T) {
	s := newTestServer(t)
	s.handle("GET /repo/v1/entity/syn1", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusGatewayTimeout, map[string]string{"reason": "timeout"})
	})
	c := NewClientWithOptions(Options{AuthToken: "t", RepoEndpoint: s.srv.URL + "/repo/v1", MaxRetries: 2, RetryBaseDelay: time.Millisecond})
	_, err := c.GetEntity(context.Background(), "syn1")
	if !IsStatus(err, http.StatusGatewayTimeout) {
		t.Fatalf("err = %v, want a 504 APIError", err)
	}
	if n := s.count(); n != 3 {
		t.Errorf("%d requests, want 3 (1 + 2 retries)", n)
	}

	c = NewClientWithOptions(Options{AuthToken: "t", RepoEndpoint: s.srv.URL + "/repo/v1", MaxRetries: -1})
	before := s.count()
	_, _ = c.GetEntity(context.Background(), "syn1")
	if n := s.count() - before; n != 1 {
		t.Errorf("%d requests with retries disabled, want 1", n)
	}
}

func TestRetryStopsWhenContextIsDone(t *testing.T) {
	s := newTestServer(t)
	s.handle("GET /repo/v1/entity/syn1", func(w http.ResponseWriter, r *http.Request) {
		reply(w, http.StatusServiceUnavailable, nil)
	})
	c := NewClientWithOptions(Options{AuthToken: "t", RepoEndpoint: s.srv.URL + "/repo/v1", RetryBaseDelay: time.Hour})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.GetEntity(ctx, "syn1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want context.DeadlineExceeded", err)
	}
}

func TestErrorMapping(t *testing.T) {
	s := newTestServer(t)
	s.handle("GET /repo/v1/entity/syn404", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 404, map[string]string{"reason": "The resource you are attempting to access cannot be found"})
	})
	s.handle("GET /repo/v1/entity/syn403", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 403, map[string]string{"reason": "no READ"})
	})
	s.handle("GET /repo/v1/entity/syn409", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 409, map[string]string{"reason": "name taken"})
	})
	s.handle("GET /repo/v1/entity/syn200", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte("not json"))
	})
	c := s.client()
	ctx := context.Background()

	_, err := c.GetEntity(ctx, "syn404")
	if !IsNotFound(err) || !strings.Contains(err.Error(), "cannot be found") {
		t.Errorf("404 err = %v", err)
	}
	_, err = c.GetEntity(ctx, "syn403")
	if !IsForbidden(err) || !strings.Contains(err.Error(), "no READ") {
		t.Errorf("403 err = %v", err)
	}
	_, err = c.GetEntity(ctx, "syn409")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 409 || apiErr.Reason != "name taken" || apiErr.Method != "GET" {
		t.Errorf("409 err = %#v", err)
	}
	if IsNotFound(err) || IsForbidden(err) || !IsStatus(err, 409) || IsStatus(err, 400) {
		t.Errorf("409 classified wrong: %v", err)
	}
	if _, err = c.GetEntity(ctx, "syn200"); err == nil || !strings.Contains(err.Error(), "decoding") {
		t.Errorf("bad JSON err = %v", err)
	}
}

func TestFlexString(t *testing.T) {
	var v struct {
		A FlexString `json:"a"`
		B FlexString `json:"b"`
		C FlexString `json:"c"`
	}
	if err := json.Unmarshal([]byte(`{"a": "s", "b": 1234567890123, "c": null}`), &v); err != nil {
		t.Fatal(err)
	}
	if v.A != "s" || v.B.String() != "1234567890123" || v.C != "" {
		t.Errorf("FlexString = %+v", v)
	}
	if err := json.Unmarshal([]byte(`{"a": true}`), &v); err == nil {
		t.Error("FlexString accepted a boolean")
	}
}

// ── async jobs and schemas ───────────────────────────────────────────────────

func TestRegisterJSONSchemaPollsUntilDone(t *testing.T) {
	s := newTestServer(t)
	s.handle("POST /repo/v1/schema/type/create/async/start", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 201, map[string]string{"token": "tok1"})
	})
	polls := 0
	s.handle("GET /repo/v1/schema/type/create/async/get/tok1", func(w http.ResponseWriter, r *http.Request) {
		polls++
		if polls < 3 {
			reply(w, http.StatusAccepted, map[string]string{"jobState": "PROCESSING"})
			return
		}
		reply(w, 200, map[string]interface{}{
			"newVersionInfo": map[string]interface{}{
				"$id": "my.org-Bio-1.0.0", "organizationId": 12, "versionId": "34", "semanticVersion": "1.0.0",
			},
		})
	})
	info, err := s.client().RegisterJSONSchema(context.Background(), "my.org", "Bio", "1.0.0",
		[]byte(`{"$id": "ignored", "type": "object", "properties": {"z": {}, "a": {}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != "my.org-Bio-1.0.0" || info.OrganizationID != "12" || info.VersionID != "34" || polls != 3 {
		t.Errorf("info = %+v after %d polls", info, polls)
	}

	start := s.find("POST", "/repo/v1/schema/type/create/async/start")[0]
	var req struct {
		ConcreteType string          `json:"concreteType"`
		Schema       json.RawMessage `json:"schema"`
		DryRun       bool            `json:"dryRun"`
	}
	decodeBody(t, start, &req)
	if req.ConcreteType != "org.sagebionetworks.repo.model.schema.CreateSchemaRequest" || req.DryRun {
		t.Errorf("request = %+v", req)
	}
	wantSchema := `{"$id":"` + s.srv.URL + `/repo/v1/schema/type/registered/my.org-Bio-1.0.0","type":"object","properties":{"z":{},"a":{}}}`
	if string(req.Schema) != wantSchema {
		t.Errorf("schema sent =\n%s\nwant\n%s", req.Schema, wantSchema)
	}
}

func TestRegisterJSONSchemaFailedJob(t *testing.T) {
	s := newTestServer(t)
	s.handle("POST /repo/v1/schema/type/create/async/start", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 201, map[string]string{"token": "t"})
	})
	s.handle("GET /repo/v1/schema/type/create/async/get/t", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]string{"jobState": "FAILED", "errorMessage": "version exists"})
	})
	_, err := s.client().RegisterJSONSchema(context.Background(), "my.org", "Bio", "1.0.0", []byte(`{}`))
	if err == nil || !strings.Contains(err.Error(), "version exists") {
		t.Errorf("err = %v, want the job's error message", err)
	}
}

func TestRegisterJSONSchemaHTTPErrorWhilePolling(t *testing.T) {
	s := newTestServer(t)
	s.handle("POST /repo/v1/schema/type/create/async/start", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 201, map[string]string{"token": "t"})
	})
	s.handle("GET /repo/v1/schema/type/create/async/get/t", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 400, map[string]string{"reason": "bad schema"})
	})
	_, err := s.client().RegisterJSONSchema(context.Background(), "my.org", "Bio", "1.0.0", []byte(`{}`))
	if err == nil || !strings.Contains(err.Error(), "bad schema") {
		t.Errorf("err = %v", err)
	}
	if _, err := s.client().RegisterJSONSchema(context.Background(), "my.org", "Bio", "1.0.0", []byte(`[]`)); err == nil {
		t.Error("a non-object body was accepted")
	}
}

func TestSchemaBindingRequests(t *testing.T) {
	s := newTestServer(t)
	s.handle("PUT /repo/v1/entity/syn9/schema/binding", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]interface{}{"jsonSchemaVersionInfo": map[string]string{"$id": "my.org-Bio-1.0.0"}, "enableDerivedAnnotations": true})
	})
	b, err := s.client().BindJSONSchema(context.Background(), "syn9", "my.org-Bio-1.0.0", true)
	if err != nil {
		t.Fatal(err)
	}
	if b.JSONSchemaVersionInfo.ID != "my.org-Bio-1.0.0" || !b.EnableDerivedAnnotations {
		t.Errorf("binding = %+v", b)
	}
	var body map[string]interface{}
	decodeBody(t, s.find("PUT", "/repo/v1/entity/syn9/schema/binding")[0], &body)
	want := map[string]interface{}{"entityId": "syn9", "schema$id": "my.org-Bio-1.0.0", "enableDerivedAnnotations": true}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("binding body = %v, want %v", body, want)
	}
}

func TestGetOrganizationEscapesName(t *testing.T) {
	s := newTestServer(t)
	s.handle("GET /repo/v1/schema/organization", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]interface{}{"id": 55, "name": r.URL.Query().Get("name")})
	})
	org, err := s.client().GetOrganization(context.Background(), "my.org&x=1")
	if err != nil {
		t.Fatal(err)
	}
	if org.ID != "55" || org.Name != "my.org&x=1" {
		t.Errorf("org = %+v", org)
	}
}

// ── file upload ──────────────────────────────────────────────────────────────

func TestUploadFile(t *testing.T) {
	s := newTestServer(t)
	data := []byte("specimenID,age\n")
	sum := md5.Sum(data)
	md5Hex := hex.EncodeToString(sum[:])
	var stored []byte

	s.handle("POST /file/v1/file/multipart", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 201, map[string]interface{}{"uploadId": 900, "state": "UPLOADING", "partsState": "0"})
	})
	s.handle("POST /file/v1/file/multipart/900/presigned/url/batch", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 201, map[string]interface{}{"partPresignedUrls": []map[string]interface{}{{
			"partNumber":         1,
			"uploadPresignedUrl": s.srv.URL + "/storage/part1?signature=abc",
			"signedHeaders":      map[string]string{"Content-Type": "text/csv"},
		}}})
	})
	s.handle("PUT /storage/part1", func(w http.ResponseWriter, r *http.Request) {
		stored, _ = io.ReadAll(r.Body)
		w.WriteHeader(200)
	})
	s.handle("PUT /file/v1/file/multipart/900/add/1", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("partMD5Hex") != md5Hex {
			reply(w, 200, map[string]string{"addPartState": "ADD_FAILED", "errorMessage": "bad md5"})
			return
		}
		reply(w, 200, map[string]string{"addPartState": "ADD_SUCCESS"})
	})
	s.handle("PUT /file/v1/file/multipart/900/complete", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]interface{}{"uploadId": "900", "state": "COMPLETED", "resultFileHandleId": 4242})
	})

	id, err := s.client().UploadFile(context.Background(), "records.csv", "text/csv", data, 7)
	if err != nil {
		t.Fatal(err)
	}
	if id != "4242" {
		t.Errorf("file handle = %q, want 4242", id)
	}
	if string(stored) != string(data) {
		t.Errorf("stored = %q, want %q", stored, data)
	}

	var start map[string]interface{}
	startReq := s.find("POST", "/file/v1/file/multipart")[0]
	decodeBody(t, startReq, &start)
	if start["concreteType"] != "org.sagebionetworks.repo.model.file.MultipartUploadRequest" ||
		start["contentMD5Hex"] != md5Hex || start["fileName"] != "records.csv" || start["contentType"] != "text/csv" ||
		start["fileSizeBytes"] != float64(len(data)) || start["storageLocationId"] != float64(7) {
		t.Errorf("start request = %v", start)
	}
	if startReq.Header.Get("Authorization") != "Bearer test-token" {
		t.Error("file service request is not authenticated")
	}

	put := s.find("PUT", "/storage/part1")[0]
	if put.Header.Get("Authorization") != "" {
		t.Errorf("presigned PUT sent Authorization %q", put.Header.Get("Authorization"))
	}
	if put.Header.Get("Content-Type") != "text/csv" {
		t.Errorf("presigned PUT Content-Type = %q, want the signed header", put.Header.Get("Content-Type"))
	}
}

func TestUploadFileDefaultStorageOmitsLocation(t *testing.T) {
	s := newTestServer(t)
	s.handle("POST /file/v1/file/multipart", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 201, map[string]interface{}{"uploadId": "1", "state": "COMPLETED", "resultFileHandleId": "77"})
	})
	id, err := s.client().UploadFile(context.Background(), "f.csv", "text/csv", []byte("a\n"), 0)
	if err != nil || id != "77" {
		t.Fatalf("UploadFile = %q, %v", id, err)
	}
	var start map[string]interface{}
	decodeBody(t, s.find("POST", "/file/v1/file/multipart")[0], &start)
	if _, ok := start["storageLocationId"]; ok {
		t.Errorf("storageLocationId sent for default storage: %v", start)
	}
}

func TestUploadFileStorageFailure(t *testing.T) {
	s := newTestServer(t)
	s.handle("POST /file/v1/file/multipart", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 201, map[string]interface{}{"uploadId": "5", "state": "UPLOADING"})
	})
	s.handle("POST /file/v1/file/multipart/5/presigned/url/batch", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 201, map[string]interface{}{"partPresignedUrls": []map[string]interface{}{{"partNumber": 1, "uploadPresignedUrl": s.srv.URL + "/storage/x"}}})
	})
	s.handle("PUT /storage/x", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte("<Error>SignatureDoesNotMatch</Error>"))
	})
	_, err := s.client().UploadFile(context.Background(), "f.csv", "text/csv", []byte("a\n"), 0)
	if err == nil || !strings.Contains(err.Error(), "SignatureDoesNotMatch") {
		t.Errorf("err = %v", err)
	}
	if _, err := s.client().UploadFile(context.Background(), "big", "text/csv", make([]byte, uploadPartSize+1), 0); err == nil {
		t.Error("a file over one part was accepted")
	}
}

// ── ACLs ─────────────────────────────────────────────────────────────────────

// aclFixture serves the entity, benefactor and ACL endpoints for a small
// tree of entities, so the ACL helpers can be checked request by request.
type aclFixture struct {
	parents  map[string]string           // entity -> parent
	projects map[string]bool             // entities that are projects
	acls     map[string][]ResourceAccess // local ACLs

	// deleteStatus, if set, is the status DELETE /entity/{id}/acl answers.
	deleteStatus int
}

func (f *aclFixture) serve(t *testing.T) *testServer {
	s := newTestServer(t)
	s.handle("GET /repo/v1/userProfile", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]string{"ownerId": "1", "userName": "me"})
	})
	s.handle("GET /repo/v1/entity/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		parent, ok := f.parents[id]
		if !ok {
			reply(w, 404, map[string]string{"reason": "no such entity"})
			return
		}
		concrete := FolderConcreteType
		if f.projects[id] {
			concrete = ProjectConcreteType
		}
		reply(w, 200, Entity{ID: id, Name: id, ParentID: parent, ConcreteType: concrete})
	})
	s.handle("GET /repo/v1/entity/{id}/benefactor", func(w http.ResponseWriter, r *http.Request) {
		cur := r.PathValue("id")
		for {
			if _, ok := f.acls[cur]; ok {
				reply(w, 200, map[string]string{"id": cur})
				return
			}
			parent, ok := f.parents[cur]
			if !ok {
				reply(w, 404, map[string]string{"reason": "no benefactor"})
				return
			}
			cur = parent
		}
	})
	s.handle("GET /repo/v1/entity/{id}/acl", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		entries, ok := f.acls[id]
		if !ok {
			reply(w, 404, map[string]string{"reason": "inherits"})
			return
		}
		reply(w, 200, ACL{ID: id, Etag: "etag-" + id, ResourceAccess: entries})
	})
	s.handle("PUT /repo/v1/entity/{id}/acl", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, map[string]string{}) })
	s.handle("DELETE /repo/v1/entity/{id}/acl", func(w http.ResponseWriter, r *http.Request) {
		if f.deleteStatus != 0 {
			reply(w, f.deleteStatus, map[string]string{"reason": "refused"})
			return
		}
		w.WriteHeader(200)
	})
	return s
}

var (
	testAdmin = ResourceAccess{PrincipalID: 1, AccessType: []string{"CHANGE_PERMISSIONS", "READ"}}
	testTeam  = ResourceAccess{PrincipalID: 50, AccessType: []string{"READ"}}
)

// syn1 is a project and syn2 a folder in it, with a local ACL.
func newACLFixture(project, folder []ResourceAccess) *aclFixture {
	return &aclFixture{
		parents:  map[string]string{"syn1": "syn0", "syn2": "syn1"},
		projects: map[string]bool{"syn1": true},
		acls:     map[string][]ResourceAccess{"syn1": project, "syn2": folder},
	}
}

// RemoveACL decides from the entity's type whether to reset or delete.
func TestRemoveACL(t *testing.T) {
	ctx := context.Background()

	t.Run("project is reset to the caller", func(t *testing.T) {
		f := newACLFixture([]ResourceAccess{testAdmin, testTeam}, nil)
		s := f.serve(t)
		if err := s.client().RemoveACL(ctx, "syn1"); err != nil {
			t.Fatal(err)
		}
		if len(s.find("DELETE", "/repo/v1/entity/")) != 0 {
			t.Error("DELETE sent for a project ACL")
		}
		var acl ACL
		decodeBody(t, s.find("PUT", "/repo/v1/entity/syn1/acl")[0], &acl)
		if len(acl.ResourceAccess) != 1 || acl.ResourceAccess[0].PrincipalID != 1 {
			t.Errorf("project ACL reset to %+v, want only the caller", acl.ResourceAccess)
		}
	})

	t.Run("folder ACL is deleted", func(t *testing.T) {
		f := newACLFixture([]ResourceAccess{testAdmin}, []ResourceAccess{testAdmin, testTeam})
		s := f.serve(t)
		if err := s.client().RemoveACL(ctx, "syn2"); err != nil {
			t.Fatal(err)
		}
		if len(s.find("DELETE", "/repo/v1/entity/syn2/acl")) != 1 || len(s.find("PUT", "/repo/v1/entity/")) != 0 {
			t.Error("want only DELETE of the folder's ACL")
		}
	})

	// A 403 on a folder used to be taken for "this is a project" and reset
	// the folder's ACL to the caller.
	t.Run("folder 403 is an error, not a reset", func(t *testing.T) {
		f := newACLFixture([]ResourceAccess{testAdmin}, []ResourceAccess{testAdmin, testTeam})
		f.deleteStatus = 403
		s := f.serve(t)
		err := s.client().RemoveACL(ctx, "syn2")
		if !IsForbidden(err) || !strings.Contains(err.Error(), "left unchanged") {
			t.Fatalf("err = %v, want a forbidden error saying the ACL was left unchanged", err)
		}
		if len(s.find("PUT", "/repo/v1/entity/"))+len(s.find("GET", "/repo/v1/userProfile")) != 0 {
			t.Error("the folder's ACL was reset after a 403")
		}
	})

	t.Run("missing entity", func(t *testing.T) {
		s := newACLFixture(nil, nil).serve(t)
		if err := s.client().RemoveACL(ctx, "syn404"); !IsNotFound(err) {
			t.Errorf("err = %v, want not found", err)
		}
		if len(s.find("DELETE", "/repo/v1/entity/"))+len(s.find("PUT", "/repo/v1/entity/")) != 0 {
			t.Error("an ACL was changed for a missing entity")
		}
	})
}

func TestSetOrganizationGrants(t *testing.T) {
	s := newTestServer(t)
	s.handle("GET /repo/v1/schema/organization/12/acl", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, ACL{ID: "12", Etag: "oe", ResourceAccess: []ResourceAccess{
			{PrincipalID: 1, AccessType: []string{"CHANGE_PERMISSIONS"}},
			{PrincipalID: 80, AccessType: []string{"READ"}},
		}})
	})
	s.handle("PUT /repo/v1/schema/organization/12/acl", func(w http.ResponseWriter, r *http.Request) { reply(w, 200, map[string]string{}) })
	err := s.client().SetOrganizationGrants(context.Background(), "12", []Grant{{PrincipalID: 90, AccessType: []string{"CREATE"}}}, map[int64]bool{80: true})
	if err != nil {
		t.Fatal(err)
	}
	var acl ACL
	decodeBody(t, s.find("PUT", "/repo/v1/schema/organization/12/acl")[0], &acl)
	want := ACL{ID: "12", Etag: "oe", ResourceAccess: []ResourceAccess{
		{PrincipalID: 1, AccessType: []string{"CHANGE_PERMISSIONS"}},
		{PrincipalID: 90, AccessType: []string{"CREATE"}},
	}}
	if !reflect.DeepEqual(acl, want) {
		t.Errorf("PUT ACL = %+v, want %+v", acl, want)
	}
}

// ── teams, folders, entities ─────────────────────────────────────────────────

func TestUpdateTeamUsesPutTeamAndKeepsFields(t *testing.T) {
	s := newTestServer(t)
	s.handle("GET /repo/v1/team/42", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]interface{}{"id": "42", "name": "old", "description": "d", "icon": "fh-1", "etag": "te", "canPublicJoin": true})
	})
	s.handle("PUT /repo/v1/team", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		reply(w, 200, body)
	})
	team, err := s.client().UpdateTeam(context.Background(), "42", "new", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if team.Name != "new" || team.CanPublicJoin || team.Description != "" {
		t.Errorf("team = %+v", team)
	}
	var body map[string]interface{}
	decodeBody(t, s.find("PUT", "/repo/v1/team")[0], &body)
	want := map[string]interface{}{"id": "42", "name": "new", "icon": "fh-1", "etag": "te", "canPublicJoin": false}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("PUT /team body = %v, want %v", body, want)
	}
	if len(s.find("PUT", "/repo/v1/team/")) != 0 {
		t.Error("PUT /team/{id} was used")
	}
}

func TestCreateTeamSendsCanPublicJoin(t *testing.T) {
	s := newTestServer(t)
	s.handle("POST /repo/v1/team", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 201, map[string]interface{}{"id": "43", "name": "t"})
	})
	if _, err := s.client().CreateTeam(context.Background(), "t", "", false); err != nil {
		t.Fatal(err)
	}
	var body map[string]interface{}
	decodeBody(t, s.find("POST", "/repo/v1/team")[0], &body)
	if v, ok := body["canPublicJoin"]; !ok || v != false {
		t.Errorf("canPublicJoin not sent explicitly: %v", body)
	}
}

func TestUpdateFolderKeepsFields(t *testing.T) {
	s := newTestServer(t)
	s.handle("GET /repo/v1/entity/syn5", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]interface{}{
			"id": "syn5", "name": "old", "description": "old desc", "parentId": "syn1",
			"etag": "server-etag", "concreteType": FolderConcreteType, "alias": "keep-me",
		})
	})
	s.handle("PUT /repo/v1/entity/syn5", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		reply(w, 200, body)
	})
	c := s.client()

	f, err := c.UpdateFolder(context.Background(), "syn5", "state-etag", "new", "new desc", "syn9")
	if err != nil {
		t.Fatal(err)
	}
	if f.Name != "new" || f.Description != "new desc" || f.ParentID != "syn9" {
		t.Errorf("folder = %+v", f)
	}
	var body map[string]interface{}
	decodeBody(t, s.find("PUT", "/repo/v1/entity/syn5")[0], &body)
	want := map[string]interface{}{
		"id": "syn5", "name": "new", "description": "new desc", "parentId": "syn9",
		"etag": "state-etag", "concreteType": FolderConcreteType, "alias": "keep-me",
	}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("PUT body = %v, want %v", body, want)
	}

	// An empty description clears it; an empty etag keeps the server's.
	if _, err := c.UpdateFolder(context.Background(), "syn5", "", "new", "", "syn1"); err != nil {
		t.Fatal(err)
	}
	var second map[string]interface{}
	decodeBody(t, s.find("PUT", "/repo/v1/entity/syn5")[1], &second)
	if _, ok := second["description"]; ok || second["etag"] != "server-etag" {
		t.Errorf("second PUT body = %v", second)
	}
}

func TestUpdateEntityRawFields(t *testing.T) {
	s := newTestServer(t)
	s.handle("GET /repo/v1/entity/syn6", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]interface{}{"id": "syn6", "name": "n", "concreteType": RecordSetConcreteType, "upsertKey": []string{"a"}, "dataFileHandleId": "9"})
	})
	s.handle("PUT /repo/v1/entity/syn6", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		reply(w, 200, body)
	})
	e, err := s.client().UpdateEntity(context.Background(), "syn6", func(f map[string]interface{}) {
		f["upsertKey"] = []string{"a", "b"}
		SetEntityField(f, "description", "d")
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(e.UpsertKey, []string{"a", "b"}) || e.DataFileHandleID != "9" || e.Description != "d" {
		t.Errorf("entity = %+v", e)
	}
}

func TestProjectIDOf(t *testing.T) {
	s := newTestServer(t)
	s.handle("GET /repo/v1/entity/{id}/path", func(w http.ResponseWriter, r *http.Request) {
		path := []map[string]string{{"id": "syn4489", "type": FolderConcreteType}}
		if r.PathValue("id") != "syn404" {
			path = append(path,
				map[string]string{"id": "syn1", "type": ProjectConcreteType},
				map[string]string{"id": "syn2", "type": FolderConcreteType})
		}
		reply(w, 200, map[string]interface{}{"path": path})
	})
	c := s.client()
	if id, err := c.ProjectIDOf(context.Background(), "syn2"); err != nil || id != "syn1" {
		t.Errorf("ProjectIDOf = %q, %v", id, err)
	}
	if _, err := c.ProjectIDOf(context.Background(), "syn404"); err == nil {
		t.Error("ProjectIDOf outside a project succeeded")
	}
}

func TestListCurationTasksPaginates(t *testing.T) {
	s := newTestServer(t)
	s.handle("POST /repo/v1/curation/task/list", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["projectId"] != "syn1" {
			reply(w, 400, map[string]string{"reason": "projectId"})
			return
		}
		if body["nextPageToken"] == "" {
			reply(w, 200, map[string]interface{}{"page": []map[string]interface{}{{"taskId": 1, "dataType": "A"}}, "nextPageToken": "p2"})
			return
		}
		reply(w, 200, map[string]interface{}{"page": []map[string]interface{}{{"taskId": "2", "dataType": "B"}}})
	})
	tasks, err := s.client().ListCurationTasks(context.Background(), "syn1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 2 || tasks[0].TaskID != "1" || tasks[1].DataType != "B" {
		t.Errorf("tasks = %+v", tasks)
	}
}

func TestLockSerializesSameKey(t *testing.T) {
	c := NewClient("t")
	unlock := c.lock("a")
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.lock("a")()
	}()
	select {
	case <-done:
		t.Fatal("second lock on the same key did not wait")
	case <-time.After(20 * time.Millisecond):
	}
	c.lock("b")() // a different key does not wait
	unlock()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("second lock never acquired")
	}
}
