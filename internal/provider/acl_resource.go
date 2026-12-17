package provider

import (
	"context"
	"fmt"
	"strconv"

	"github.com/Sage-Bionetworks/terraform-provider-synapse/internal/synapse"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                   = &ACLResource{}
	_ resource.ResourceWithImportState    = &ACLResource{}
	_ resource.ResourceWithValidateConfig = &ACLResource{}
)

func NewACLResource() resource.Resource {
	return &ACLResource{}
}

// ACLResource manages the Access Control List for a Synapse entity (project or folder).
//
// This resource manages the FULL ACL declaratively — every principal you want to have
// access must be listed. Omitting a principal removes their access.
//
// Always include your own principal ID with admin permissions to avoid locking yourself
// out. Use the synapse_user_profile data source to retrieve your principal ID from the
// current auth token.
type ACLResource struct {
	client *synapse.Client
}

// ACLResourceModel describes the resource data model.
// ResourceAccess is a slice because SetNestedBlock maps to []T in the framework.
type ACLResourceModel struct {
	ID             types.String          `tfsdk:"id"`
	EntityID       types.String          `tfsdk:"entity_id"`
	ResourceAccess []ResourceAccessModel `tfsdk:"resource_access"`
}

// ResourceAccessModel maps to one resource_access block in the ACL.
type ResourceAccessModel struct {
	// PrincipalID is the Synapse user or team numeric ID as a string, so it can
	// reference resource outputs directly (e.g. synapse_team.my_team.id).
	PrincipalID types.String `tfsdk:"principal_id"`
	AccessType  types.Set    `tfsdk:"access_type"`
}

func (r *ACLResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_acl"
}

func (r *ACLResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages the Access Control List (ACL) for a Synapse entity (project or folder). " +
			"This resource fully owns the ACL — every `resource_access` block replaces the entity's entire " +
			"permission set. Always include your own principal ID (via the `synapse_user_profile` data source) " +
			"with full admin permissions to avoid locking yourself out. " +
			"Valid `access_type` values: `READ`, `DOWNLOAD`, `CREATE`, `UPDATE`, `DELETE`, `MODERATE`, " +
			"`CHANGE_PERMISSIONS`, `CHANGE_SETTINGS`.\n\n" +
			"!> **Destroying this resource does not leave the ACL as it was.** " +
			"On a **project**, the ACL is reset so that the account Terraform runs as is its only administrator: " +
			"every other user and team loses access. " +
			"On a **folder** (or any other entity that is not a project), the local ACL is deleted and the folder " +
			"inherits its parent's ACL again, which may grant access to more principals than the folder's own ACL did. " +
			"This applies to ACLs brought under management with `terraform import` too, including ones set up " +
			"by hand long before Terraform. Whether the entity is a project is read from its type; if Synapse " +
			"refuses to delete a folder's ACL, the destroy fails and the ACL is left unchanged.\n\n" +
			"For an imported ACL, add `lifecycle { prevent_destroy = true }` so it cannot be destroyed by " +
			"accident.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Same as `entity_id` — ACLs are identified by their entity.",
				Computed:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"entity_id": schema.StringAttribute{
				MarkdownDescription: "Synapse ID of the entity whose ACL is being managed (project or folder).",
				Required:            true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
				Validators: []validator.String{entityIDValidator()},
			},
		},
		Blocks: map[string]schema.Block{
			"resource_access": schema.SetNestedBlock{
				MarkdownDescription: "One principal's permissions entry. Repeat this block for each user or team.",
				NestedObject: schema.NestedBlockObject{
					Attributes: map[string]schema.Attribute{
						"principal_id": schema.StringAttribute{
							MarkdownDescription: "Synapse principal ID of the user or team (numeric, as a string), " +
								"or `PUBLIC` or `AUTHENTICATED_USERS`.",
							Required:   true,
							Validators: []validator.String{principalIDValidator{}},
						},
						"access_type": schema.SetAttribute{
							MarkdownDescription: "Set of permission strings to grant.",
							Required:            true,
							ElementType:         types.StringType,
						},
					},
				},
			},
		},
	}
}

func (r *ACLResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, &resp.Diagnostics)
}

// ValidateConfig rejects two resource_access blocks for the same principal
// (for example PUBLIC and 273949), which Synapse would merge into one entry.
func (r *ACLResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var set types.Set
	resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root("resource_access"), &set)...)
	if resp.Diagnostics.HasError() || set.IsNull() || set.IsUnknown() {
		return
	}
	var entries []ResourceAccessModel
	resp.Diagnostics.Append(set.ElementsAs(ctx, &entries, false)...)
	if resp.Diagnostics.HasError() {
		return
	}
	seen := map[int64]string{}
	for _, e := range entries {
		if e.PrincipalID.IsNull() || e.PrincipalID.IsUnknown() {
			continue
		}
		id, err := synapse.ParsePrincipalID(e.PrincipalID.ValueString())
		if err != nil {
			continue
		}
		if prev, ok := seen[id]; ok {
			resp.Diagnostics.AddAttributeError(path.Root("resource_access"), "Duplicate principal",
				fmt.Sprintf("Principal %s (also given as %s) has more than one resource_access block. "+
					"Put all of its permissions in one block.", e.PrincipalID.ValueString(), prev))
			return
		}
		seen[id] = e.PrincipalID.ValueString()
	}
}

func (r *ACLResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data ACLResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	acl, diags := modelToACL(ctx, &data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	result, err := r.client.UpsertACL(ctx, data.EntityID.ValueString(), acl)
	if err != nil {
		resp.Diagnostics.AddError("Error creating Synapse ACL", err.Error())
		return
	}

	diags = aclToModel(ctx, result, &data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ACLResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data ACLResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	result, err := r.client.GetACL(ctx, data.EntityID.ValueString())
	if err != nil {
		if synapse.IsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading Synapse ACL", err.Error())
		return
	}

	diags := aclToModel(ctx, result, &data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ACLResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data ACLResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state ACLResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	data.ID = state.ID

	acl, diags := modelToACL(ctx, &data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	result, err := r.client.UpsertACL(ctx, data.EntityID.ValueString(), acl)
	if err != nil {
		resp.Diagnostics.AddError("Error updating Synapse ACL", err.Error())
		return
	}

	diags = aclToModel(ctx, result, &data)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *ACLResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data ACLResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// A project's ACL is reset to just the current user as administrator,
	// since a project must always own its ACL; this removes any team
	// references so dependent resources (e.g. synapse_team) can be destroyed
	// cleanly. Any other entity's local ACL is deleted, restoring inheritance
	// from its parent. RemoveACL tells projects apart by their type, so a
	// folder whose ACL cannot be deleted is an error here, not a reset.
	entityID := data.EntityID.ValueString()
	if err := r.client.RemoveACL(ctx, entityID); err != nil && !synapse.IsNotFound(err) {
		resp.Diagnostics.AddError("Error removing the Synapse ACL of "+entityID, err.Error())
	}
}

// ImportState imports the ACL of an entity by the entity's Synapse ID.
func (r *ACLResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !checkImportID(req.ID, importBySynapseID, synapse.ValidateEntityID, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("entity_id"), req.ID)...)
}

// modelToACL converts the Terraform model into a synapse.ACL for API calls.
func modelToACL(ctx context.Context, m *ACLResourceModel) (*synapse.ACL, diag.Diagnostics) {
	var diags diag.Diagnostics

	acl := &synapse.ACL{}
	for _, entry := range m.ResourceAccess {
		principalID, err := synapse.ParsePrincipalID(entry.PrincipalID.ValueString())
		if err != nil {
			diags.AddError("Invalid principal_id", err.Error())
			return nil, diags
		}

		var accessTypes []string
		diags.Append(entry.AccessType.ElementsAs(ctx, &accessTypes, false)...)
		if diags.HasError() {
			return nil, diags
		}

		acl.ResourceAccess = append(acl.ResourceAccess, synapse.ResourceAccess{
			PrincipalID: principalID,
			AccessType:  accessTypes,
		})
	}
	return acl, diags
}

// aclToModel converts a Synapse ACL API response into the Terraform state model.
// A principal is written the way m already wrote it (for example PUBLIC rather
// than 273949), so reading back does not show a change.
func aclToModel(ctx context.Context, acl *synapse.ACL, m *ACLResourceModel) diag.Diagnostics {
	var diags diag.Diagnostics

	spelling := map[int64]string{}
	for _, entry := range m.ResourceAccess {
		if id, err := synapse.ParsePrincipalID(entry.PrincipalID.ValueString()); err == nil {
			spelling[id] = entry.PrincipalID.ValueString()
		}
	}

	m.ID = types.StringValue(acl.ID)
	m.EntityID = types.StringValue(acl.ID)

	m.ResourceAccess = make([]ResourceAccessModel, 0, len(acl.ResourceAccess))
	for _, ra := range acl.ResourceAccess {
		accessTypeSet, d := types.SetValueFrom(ctx, types.StringType, ra.AccessType)
		diags.Append(d...)
		if diags.HasError() {
			return diags
		}
		principal, ok := spelling[ra.PrincipalID]
		if !ok {
			principal = strconv.FormatInt(ra.PrincipalID, 10)
		}
		m.ResourceAccess = append(m.ResourceAccess, ResourceAccessModel{
			PrincipalID: types.StringValue(principal),
			AccessType:  accessTypeSet,
		})
	}
	return diags
}
