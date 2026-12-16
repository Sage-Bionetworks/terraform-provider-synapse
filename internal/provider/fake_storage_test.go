package provider

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/Sage-Bionetworks/terraform-provider-synapse/internal/synapse"
)

// fakeStorageState holds the fake's storage locations and upload settings.
type fakeStorageState struct {
	// caller is the user ID storage location requests are made as. Tests set
	// it to another user to see how a location's creator is enforced.
	caller    string
	locations map[int64]map[string]interface{}
	settings  map[string]map[string]interface{} // entity ID -> upload setting
	// forbidSettings makes reading these entities' upload settings answer
	// 403 while the entities exist, as when the caller loses access.
	forbidSettings map[string]bool
	// rejectBucket makes creating a location in this bucket fail as Synapse
	// does when owner.txt does not list the caller.
	rejectBucket string
}

// findLocation returns the ID of creator's location with exactly these
// settings, as Synapse matches them when one is created again.
func (s *fakeStorageState) findLocation(creator string, settings map[string]interface{}) (int64, bool) {
	want, _ := json.Marshal(settings)
	for id, l := range s.locations {
		if fieldString(l, "createdBy") != creator {
			continue
		}
		got := copyFields(l)
		for _, k := range []string{"storageLocationId", "createdBy", "createdOn", "etag"} {
			delete(got, k)
		}
		if b, _ := json.Marshal(got); string(b) == string(want) {
			return id, true
		}
	}
	return 0, false
}

// AddStorageLocation stores a location made outside Terraform, as creator,
// and returns its ID.
func (f *fakeSynapse) AddStorageLocation(creator string, settings map[string]interface{}) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.addStorageLocation(creator, settings)
}

func (f *fakeSynapse) addStorageLocation(creator string, settings map[string]interface{}) int64 {
	if id, ok := f.storage.findLocation(creator, settings); ok {
		return id
	}
	l := copyFields(settings)
	id := f.newID()
	l["storageLocationId"] = id
	l["createdBy"], _ = strconv.ParseInt(creator, 10, 64)
	l["createdOn"], l["etag"] = fakeTimestamp, f.newEtag()
	f.storage.locations[id] = copyFields(l) // numbers as JSON decodes them
	return id
}

// StorageLocations returns how many storage locations the fake holds.
func (f *fakeSynapse) StorageLocations() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.storage.locations)
}

// ForgetStorageLocation drops a location, so reading it answers 404.
func (f *fakeSynapse) ForgetStorageLocation(id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.storage.locations, id)
}

// SetStorageCaller makes storage location requests come from another user.
func (f *fakeSynapse) SetStorageCaller(userID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.storage.caller = userID
}

// RejectBucket makes creating a location in bucket fail its owner.txt check.
func (f *fakeSynapse) RejectBucket(bucket string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.storage.rejectBucket = bucket
}

// ForbidUploadSetting makes reading an existing entity's upload setting
// answer 403, or with false lets it be read again.
func (f *fakeSynapse) ForbidUploadSetting(entityID string, forbid bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.storage.forbidSettings[entityID] = forbid
}

// UploadLocations returns the locations of an entity's own upload setting,
// and whether it has one.
func (f *fakeSynapse) UploadLocations(entityID string) ([]int64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.storage.settings[entityID]
	if !ok {
		return nil, false
	}
	return fakeLocations(s), true
}

// UploadSettingID returns the ID of an entity's own upload setting, or "".
func (f *fakeSynapse) UploadSettingID(entityID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fieldString(f.storage.settings[entityID], "id")
}

// SetUploadSetting gives an entity its own upload setting (or with nil
// locations deletes it), as if changed outside Terraform.
func (f *fakeSynapse) SetUploadSetting(entityID string, locations []int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if locations == nil {
		delete(f.storage.settings, entityID)
		return
	}
	f.storage.settings[entityID] = map[string]interface{}{
		"concreteType": synapse.UploadDestinationListSettingConcreteType,
		"id":           strconv.FormatInt(f.newID(), 10),
		"projectId":    entityID,
		"settingsType": "upload",
		"etag":         f.newEtag(),
		"locations":    locations,
	}
}

func fakeLocations(setting map[string]interface{}) []int64 {
	var out []int64
	b, _ := json.Marshal(setting["locations"])
	_ = json.Unmarshal(b, &out)
	return out
}

func (f *fakeSynapse) registerStorage(mux *http.ServeMux) {
	f.storage = &fakeStorageState{
		caller:         fakeUserID,
		locations:      map[int64]map[string]interface{}{},
		settings:       map[string]map[string]interface{}{},
		forbidSettings: map[string]bool{},
	}

	mux.HandleFunc("POST /repo/v1/storageLocation", func(w http.ResponseWriter, r *http.Request) {
		var settings map[string]interface{}
		if !decodeFake(w, r, &settings) {
			return
		}
		if bucket := fieldString(settings, "bucket"); bucket == f.storage.rejectBucket {
			writeFakeError(w, http.StatusBadRequest, "Could not find a valid user identifier under key owner.txt from bucket "+
				bucket+". For security purposes, Synapse needs to establish that the user has permission to write to the bucket.")
			return
		}
		id := f.addStorageLocation(f.storage.caller, settings)
		writeFakeJSON(w, http.StatusCreated, f.storage.locations[id])
	})

	mux.HandleFunc("GET /repo/v1/storageLocation/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		l, ok := f.storage.locations[id]
		if !ok {
			writeFakeError(w, http.StatusNotFound, "storage location does not exist")
			return
		}
		if fieldString(l, "createdBy") != f.storage.caller {
			writeFakeError(w, http.StatusForbidden, "Only the creator can access storage location settings")
			return
		}
		writeFakeJSON(w, http.StatusOK, l)
	})

	// Like Synapse, a missing entity gets a 403 and no setting an empty 200.
	mux.HandleFunc("GET /repo/v1/projectSettings/{id}/type/upload", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if _, ok := f.entities[id]; !ok || f.storage.forbidSettings[id] {
			writeFakeError(w, http.StatusForbidden, "The current user does not have READ access on the project "+id+".")
			return
		}
		s, ok := f.storage.settings[id]
		if !ok {
			w.WriteHeader(http.StatusOK)
			return
		}
		writeFakeJSON(w, http.StatusOK, s)
	})

	mux.HandleFunc("POST /repo/v1/projectSettings", func(w http.ResponseWriter, r *http.Request) {
		var s map[string]interface{}
		if !decodeFake(w, r, &s) {
			return
		}
		id := fieldString(s, "projectId")
		e, ok := f.entities[id]
		if !ok {
			writeFakeError(w, http.StatusNotFound, "entity does not exist")
			return
		}
		if ct := fieldString(e, "concreteType"); ct != synapse.ProjectConcreteType && ct != synapse.FolderConcreteType {
			writeFakeError(w, http.StatusBadRequest, "The id is not the id of a project or folder entity")
			return
		}
		if _, ok := f.storage.settings[id]; ok {
			writeFakeError(w, http.StatusBadRequest, "A project setting of type 'upload' for project "+id+" already exists.")
			return
		}
		if len(fakeLocations(s)) == 0 {
			writeFakeError(w, http.StatusBadRequest, "settings.locations must at least have one entry")
			return
		}
		s["id"], s["etag"] = strconv.FormatInt(f.newID(), 10), f.newEtag()
		f.storage.settings[id] = s
		writeFakeJSON(w, http.StatusCreated, s)
	})

	mux.HandleFunc("PUT /repo/v1/projectSettings", func(w http.ResponseWriter, r *http.Request) {
		var s map[string]interface{}
		if !decodeFake(w, r, &s) {
			return
		}
		id := fieldString(s, "projectId")
		old, ok := f.storage.settings[id]
		if !ok || fieldString(old, "id") != fieldString(s, "id") {
			writeFakeError(w, http.StatusNotFound, "project setting does not exist")
			return
		}
		if fieldString(s, "etag") != fieldString(old, "etag") {
			writeFakeError(w, http.StatusPreconditionFailed, "Project setting was updated since you last fetched it")
			return
		}
		if len(fakeLocations(s)) == 0 {
			writeFakeError(w, http.StatusBadRequest, "settings.locations must at least have one entry")
			return
		}
		s["etag"] = f.newEtag()
		f.storage.settings[id] = s
		w.WriteHeader(http.StatusOK)
	})

	mux.HandleFunc("DELETE /repo/v1/projectSettings/{id}", func(w http.ResponseWriter, r *http.Request) {
		for entityID, s := range f.storage.settings {
			if fieldString(s, "id") == r.PathValue("id") {
				delete(f.storage.settings, entityID)
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		writeFakeError(w, http.StatusNotFound, "project setting does not exist")
	})
}
