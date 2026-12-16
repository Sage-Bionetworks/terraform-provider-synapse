package synapse

import (
	"context"
	"net/http"
)

// Concrete types of the storage location and project setting this provider
// manages.
const (
	ExternalS3StorageLocationConcreteType    = "org.sagebionetworks.repo.model.project.ExternalS3StorageLocationSetting"
	UploadDestinationListSettingConcreteType = "org.sagebionetworks.repo.model.project.UploadDestinationListSetting"
)

// StorageLocation is a storage location setting: where in an external S3
// bucket uploaded files go. Only its creator can read it or use it in an
// upload setting.
type StorageLocation struct {
	ConcreteType      string     `json:"concreteType"`
	StorageLocationID int64      `json:"storageLocationId,omitempty"`
	UploadType        string     `json:"uploadType,omitempty"`
	Bucket            string     `json:"bucket,omitempty"`
	BaseKey           string     `json:"baseKey,omitempty"`
	StsEnabled        bool       `json:"stsEnabled"`
	CreatedBy         FlexString `json:"createdBy,omitempty"`
}

// CreateExternalS3StorageLocation creates an external S3 storage location.
// Synapse checks that the bucket's owner.txt lists the caller. If the caller
// already has a location with identical settings, Synapse returns that one,
// with its ID. Synapse compares the request's JSON field by field, so the
// request has the fields that the Synapse Python client's
// create_s3_storage_location and the web UI send: stsEnabled always, baseKey
// only when it is set, and no endpointUrl.
func (c *Client) CreateExternalS3StorageLocation(ctx context.Context, bucket, baseKey string, stsEnabled bool) (*StorageLocation, error) {
	body := &StorageLocation{
		ConcreteType: ExternalS3StorageLocationConcreteType,
		UploadType:   "S3",
		Bucket:       bucket,
		BaseKey:      baseKey,
		StsEnabled:   stsEnabled,
	}
	var result StorageLocation
	if err := c.do(ctx, http.MethodPost, reqPath("/storageLocation"), body, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// GetStorageLocation retrieves a storage location by its numeric ID. Synapse
// answers 403 to anyone but its creator.
func (c *Client) GetStorageLocation(ctx context.Context, id string) (*StorageLocation, error) {
	var result StorageLocation
	if err := c.do(ctx, http.MethodGet, reqPath("/storageLocation/{id}", asNumericID("storage location", id)), nil, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// UploadSetting is the upload project setting of a project or folder: the
// storage locations files uploaded into it go to. The first is the default.
type UploadSetting struct {
	ConcreteType string  `json:"concreteType"`
	ID           string  `json:"id,omitempty"`
	ProjectID    string  `json:"projectId"`
	SettingsType string  `json:"settingsType"`
	Etag         string  `json:"etag,omitempty"`
	Locations    []int64 `json:"locations"`
}

// GetUploadSetting returns the upload setting a project or folder has of its
// own, or nil if it has none. A folder without its own setting gets nil, even
// though its uploads go where its parent's do. Synapse answers 200 with an
// empty body when there is no setting, and 403 when the entity does not
// exist or is in the trash.
func (c *Client) GetUploadSetting(ctx context.Context, entityID string) (*UploadSetting, error) {
	var result UploadSetting
	if err := c.do(ctx, http.MethodGet, reqPath("/projectSettings/{id}/type/upload", asEntityID(entityID)), nil, &result); err != nil {
		return nil, err
	}
	if result.ID == "" {
		return nil, nil
	}
	return &result, nil
}

// SetUploadLocations sets the storage locations of a project's or folder's
// own upload setting, the first being the default. An existing setting is
// updated; otherwise one is created.
func (c *Client) SetUploadLocations(ctx context.Context, entityID string, locations []int64) error {
	setting, err := c.GetUploadSetting(ctx, entityID)
	if err != nil {
		return err
	}
	if setting == nil {
		body := &UploadSetting{
			ConcreteType: UploadDestinationListSettingConcreteType,
			ProjectID:    entityID,
			SettingsType: "upload",
			Locations:    locations,
		}
		return c.do(ctx, http.MethodPost, reqPath("/projectSettings"), body, nil)
	}
	setting.Locations = locations
	return c.do(ctx, http.MethodPut, reqPath("/projectSettings"), setting, nil)
}

// DeleteUploadSetting deletes a project's or folder's own upload setting, if
// it has one.
func (c *Client) DeleteUploadSetting(ctx context.Context, entityID string) error {
	setting, err := c.GetUploadSetting(ctx, entityID)
	if err != nil || setting == nil {
		return err
	}
	return c.do(ctx, http.MethodDelete, reqPath("/projectSettings/{id}", asNumericID("project setting", setting.ID)), nil, nil)
}
