package synapse

import (
	"context"
	"net/http"
	"reflect"
	"testing"
)

// The request must match the Synapse Python client's
// create_s3_storage_location, which always sends stsEnabled, so that a
// location it made is reused.
func TestCreateStorageLocationSendsStsEnabledAndLeavesOutEmptyBaseKey(t *testing.T) {
	s := newTestServer(t)
	s.handle("POST /repo/v1/storageLocation", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 201, map[string]interface{}{"storageLocationId": 7, "bucket": "b", "createdBy": 1000})
	})
	ctx := context.Background()
	l, err := s.client().CreateExternalS3StorageLocation(ctx, "b", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if l.StorageLocationID != 7 || l.CreatedBy != "1000" {
		t.Errorf("location = %+v", l)
	}
	if _, err := s.client().CreateExternalS3StorageLocation(ctx, "b", "raw", true); err != nil {
		t.Fatal(err)
	}

	posts := s.find("POST", "/repo/v1/storageLocation")
	wants := []map[string]interface{}{
		{"concreteType": ExternalS3StorageLocationConcreteType, "uploadType": "S3", "bucket": "b", "stsEnabled": false},
		{"concreteType": ExternalS3StorageLocationConcreteType, "uploadType": "S3", "bucket": "b", "baseKey": "raw", "stsEnabled": true},
	}
	for i, want := range wants {
		var body map[string]interface{}
		decodeBody(t, posts[i], &body)
		if !reflect.DeepEqual(body, want) {
			t.Errorf("request %d body = %v, want %v", i, body, want)
		}
	}
}

func TestSetUploadLocations(t *testing.T) {
	s := newTestServer(t)
	// A container without its own setting gets an empty 200.
	s.handle("GET /repo/v1/projectSettings/syn1/type/upload", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	s.handle("GET /repo/v1/projectSettings/syn2/type/upload", func(w http.ResponseWriter, r *http.Request) {
		reply(w, 200, map[string]interface{}{"concreteType": UploadDestinationListSettingConcreteType, "id": "55",
			"projectId": "syn2", "settingsType": "upload", "etag": "e1", "locations": []int64{1}})
	})
	s.handle("POST /repo/v1/projectSettings", func(w http.ResponseWriter, r *http.Request) { reply(w, 201, map[string]string{}) })
	s.handle("PUT /repo/v1/projectSettings", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	ctx := context.Background()
	c := s.client()

	if setting, err := c.GetUploadSetting(ctx, "syn1"); err != nil || setting != nil {
		t.Errorf("GetUploadSetting(syn1) = %+v, %v; want nil, nil", setting, err)
	}
	if err := c.SetUploadLocations(ctx, "syn1", []int64{7, 8}); err != nil {
		t.Fatal(err)
	}
	if err := c.SetUploadLocations(ctx, "syn2", []int64{8, 7}); err != nil {
		t.Fatal(err)
	}

	var created, updated map[string]interface{}
	decodeBody(t, s.find("POST", "/repo/v1/projectSettings")[0], &created)
	want := map[string]interface{}{"concreteType": UploadDestinationListSettingConcreteType, "projectId": "syn1",
		"settingsType": "upload", "locations": []interface{}{7.0, 8.0}}
	if !reflect.DeepEqual(created, want) {
		t.Errorf("created %v, want %v", created, want)
	}
	decodeBody(t, s.find("PUT", "/repo/v1/projectSettings")[0], &updated)
	want = map[string]interface{}{"concreteType": UploadDestinationListSettingConcreteType, "id": "55", "projectId": "syn2",
		"settingsType": "upload", "etag": "e1", "locations": []interface{}{8.0, 7.0}}
	if !reflect.DeepEqual(updated, want) {
		t.Errorf("updated %v, want %v", updated, want)
	}
	if n := len(s.find("POST", "/repo/v1/projectSettings")); n != 1 {
		t.Errorf("sent %d POST /projectSettings, want 1", n)
	}
}
