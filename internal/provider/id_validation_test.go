package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// Values that change a request if pasted into its path, in each ID format
// the provider uses.
var malformedIDs = []string{
	"", "syn123#", "syn123?x", "syn1/../2", "syn1/acl", "123#", "123?x", "1/../2", "../1", "org-Name?-1.0.0",
	"my.org-Bio?x", "my.org-Bio/../x-1.0.0", "my.org-Bio-1.0.0#",
}

func allResources(t *testing.T) map[string]resource.Resource {
	t.Helper()
	ctx := context.Background()
	out := map[string]resource.Resource{}
	for _, newResource := range New("test")().Resources(ctx) {
		r := newResource()
		var meta resource.MetadataResponse
		r.Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "synapse"}, &meta)
		out[meta.TypeName] = r
	}
	return out
}

func resourceSchema(t *testing.T, r resource.Resource) schema.Schema {
	t.Helper()
	var resp resource.SchemaResponse
	r.Schema(context.Background(), resource.SchemaRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", resp.Diagnostics)
	}
	return resp.Schema
}

// stringAttributes returns every string attribute of a schema, including
// those nested in attributes and blocks, by dotted path.
func stringAttributes(attrs map[string]schema.Attribute, blocks map[string]schema.Block, prefix string, out map[string]schema.StringAttribute) {
	for name, a := range attrs {
		switch a := a.(type) {
		case schema.StringAttribute:
			out[prefix+name] = a
		case schema.SingleNestedAttribute:
			stringAttributes(a.Attributes, nil, prefix+name+".", out)
		}
	}
	for name, b := range blocks {
		switch b := b.(type) {
		case schema.SetNestedBlock:
			stringAttributes(b.NestedObject.Attributes, b.NestedObject.Blocks, prefix+name+".", out)
		case schema.ListNestedBlock:
			stringAttributes(b.NestedObject.Attributes, b.NestedObject.Blocks, prefix+name+".", out)
		case schema.SingleNestedBlock:
			stringAttributes(b.Attributes, b.Blocks, prefix+name+".", out)
		}
	}
}

func validationErrors(validators []validator.String, value string) bool {
	ctx := context.Background()
	for _, v := range validators {
		var resp validator.StringResponse
		v.ValidateString(ctx, validator.StringRequest{Path: path.Root("x"), ConfigValue: types.StringValue(value)}, &resp)
		if resp.Diagnostics.HasError() {
			return true
		}
	}
	return false
}

// TestIDAttributesRejectMalformedIDs checks that every attribute a user can
// set to an ID or schema URI validates it, so a new attribute cannot be added
// without a validator.
func TestIDAttributesRejectMalformedIDs(t *testing.T) {
	validFor := map[string][]string{
		"entity":       {"syn1", "syn12345678"},
		"numeric":      {"1", "3412345"},
		"principal":    {"3412345", "PUBLIC", "AUTHENTICATED_USERS"},
		"schemaURI":    {"my.org-Bio", "my.org-Bio.specimen-1.0.0"},
		"organization": {"my.org"},
		"schemaName":   {"Biospecimen"},
		"version":      {"1.0.0"},
	}
	// Every settable attribute that holds an ID or a part of a schema URI,
	// and its format. An attribute named *_id or *schema_uri that is missing
	// here fails the test, so the list grows with the schemas.
	want := map[string]string{
		"synapse_acl.entity_id":                             "entity",
		"synapse_acl.resource_access.principal_id":          "principal",
		"synapse_acl_grants.entity_id":                      "entity",
		"synapse_acl_grants.grant.principal_id":             "principal",
		"synapse_curation_task.assignee_principal_id":       "numeric",
		"synapse_curation_task.project_id":                  "entity",
		"synapse_curation_task.file_based.upload_folder_id": "entity",
		"synapse_curation_task.file_based.file_view_id":     "entity",
		"synapse_curation_task.record_based.record_set_id":  "entity",
		"synapse_folder.parent_id":                          "entity",
		"synapse_json_schema.organization":                  "organization",
		"synapse_json_schema.name":                          "schemaName",
		"synapse_json_schema.version":                       "version",
		"synapse_record_set.parent_id":                      "entity",
		"synapse_record_set.schema_uri":                     "schemaURI",
		"synapse_schema_binding.entity_id":                  "entity",
		"synapse_schema_binding.schema_uri":                 "schemaURI",
		"synapse_schema_entity_view.parent_id":              "entity",
		"synapse_schema_entity_view.schema_uri":             "schemaURI",
		"synapse_schema_organization.name":                  "organization",
		"synapse_schema_organization.grant.principal_id":    "principal",
		"synapse_upload_setting.entity_id":                  "entity",
	}

	seen := map[string]bool{}
	for typeName, r := range allResources(t) {
		s := resourceSchema(t, r)
		attrs := map[string]schema.StringAttribute{}
		stringAttributes(s.Attributes, s.Blocks, "", attrs)
		for name, a := range attrs {
			if a.Computed && !a.Optional {
				continue // set by Synapse, not by the user
			}
			key := typeName + "." + name
			kind, listed := want[key]
			if !listed {
				if strings.HasSuffix(name, "_id") || strings.HasSuffix(name, "schema_uri") {
					t.Errorf("%s holds an ID but is not in this test; add it with its format", key)
				}
				continue
			}
			seen[key] = true
			for _, bad := range malformedIDs {
				if !validationErrors(a.Validators, bad) {
					t.Errorf("%s accepts %q", key, bad)
				}
			}
			for _, good := range validFor[kind] {
				if validationErrors(a.Validators, good) {
					t.Errorf("%s rejects valid %s value %q", key, kind, good)
				}
			}
		}
	}
	for key := range want {
		if !seen[key] {
			t.Errorf("%s is not a settable string attribute", key)
		}
	}
}

// TestImportRejectsMalformedIDs checks that every importable resource
// rejects a malformed import ID before using the client. The resources here
// have no client, so one that called Synapse would panic.
func TestImportRejectsMalformedIDs(t *testing.T) {
	ctx := context.Background()
	importable := 0
	for typeName, r := range allResources(t) {
		ri, ok := r.(resource.ResourceWithImportState)
		if !ok {
			continue
		}
		importable++
		s := resourceSchema(t, r)
		for _, id := range malformedIDs {
			resp := &resource.ImportStateResponse{State: tfsdk.State{
				Schema: s,
				Raw:    tftypes.NewValue(s.Type().TerraformType(ctx), nil),
			}}
			ri.ImportState(ctx, resource.ImportStateRequest{ID: id}, resp)
			if !resp.Diagnostics.HasError() {
				t.Errorf("%s: import of %q succeeded", typeName, id)
				continue
			}
			if summary := resp.Diagnostics.Errors()[0].Summary(); summary != "Invalid import ID" {
				t.Errorf("%s: import of %q failed with %q, want Invalid import ID", typeName, id, summary)
			}
		}
	}
	if importable == 0 {
		t.Error("found no importable resources")
	}
}
