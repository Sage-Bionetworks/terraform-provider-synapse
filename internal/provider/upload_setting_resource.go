package provider

import (
	"context"
	"strconv"

	"github.com/Sage-Bionetworks/terraform-provider-synapse/internal/synapse"
	"github.com/hashicorp/terraform-plugin-framework-validators/listvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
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
	_ resource.Resource                = &UploadSettingResource{}
	_ resource.ResourceWithImportState = &UploadSettingResource{}
)

func NewUploadSettingResource() resource.Resource {
	return &UploadSettingResource{}
}

// UploadSettingResource manages the upload setting a project or folder has
// of its own: the storage locations files uploaded into it go to.
type UploadSettingResource struct {
	client *synapse.Client
}

type UploadSettingResourceModel struct {
	ID        types.String `tfsdk:"id"`
	EntityID  types.String `tfsdk:"entity_id"`
	Locations types.List   `tfsdk:"locations"`
}

func (r *UploadSettingResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_upload_setting"
}

func (r *UploadSettingResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Sets the storage locations that files uploaded into a project or folder go to, " +
			"through the container's own upload setting. A container has at most one, so use one " +
			"`synapse_upload_setting` per project or folder. If the container already has an upload " +
			"setting, creating the resource takes it over and sets its locations.\n\n" +
			"Only the container's own setting is read. A folder without one uploads where its parent does, " +
			"but its `locations` read as empty, so Terraform plans to set them again.\n\n" +
			"Destroying the resource deletes the container's upload setting: a project then uploads to " +
			"Synapse's default storage, and a folder to its parent's upload destination. This applies to a " +
			"setting the container had before Terraform took it over or imported it, too. Replacing the " +
			"resource, such as after an `entity_id` change, deletes the old container's setting the same way. " +
			"To keep a setting that predates Terraform, add `lifecycle { prevent_destroy = true }`.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Same as `entity_id`.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"entity_id": schema.StringAttribute{
				MarkdownDescription: "Synapse ID of the project or folder.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators:          []validator.String{entityIDValidator()},
			},
			"locations": schema.ListAttribute{
				MarkdownDescription: "Numeric IDs of the storage locations to upload to, such as " +
					"`synapse_storage_location.x.id`. The first is the default. Each external S3 " +
					"location must have been created by the caller. Changing the list updates the setting in place, " +
					"so uploads never go to Synapse's default storage in between.",
				Required:    true,
				ElementType: types.StringType,
				Validators: []validator.List{
					listvalidator.SizeAtLeast(1),
					listvalidator.ValueStringsAre(numericIDValidator("storage location")),
				},
			},
		},
	}
}

func (r *UploadSettingResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, &resp.Diagnostics)
}

// setLocations writes the planned locations to the container's upload
// setting, creating the setting if the container has none.
func (r *UploadSettingResource) setLocations(ctx context.Context, data *UploadSettingResourceModel, diags *diag.Diagnostics) {
	var ids []string
	diags.Append(data.Locations.ElementsAs(ctx, &ids, false)...)
	if diags.HasError() {
		return
	}
	locations := make([]int64, len(ids))
	for i, id := range ids {
		locations[i], _ = strconv.ParseInt(id, 10, 64) // checked by numericIDValidator
	}
	entityID := data.EntityID.ValueString()
	if err := r.client.SetUploadLocations(ctx, entityID, locations); err != nil {
		diags.AddError("Error writing the upload setting of "+entityID, err.Error())
		return
	}
	data.ID = data.EntityID
}

func (r *UploadSettingResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data UploadSettingResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.setLocations(ctx, &data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *UploadSettingResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var data UploadSettingResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	r.setLocations(ctx, &data, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// entityGone reports whether err, from a request about the container's
// upload setting, means the container no longer exists. Synapse answers such
// a request with 403 when the entity is deleted or in the trash, so a 403 is
// checked against the entity itself.
func (r *UploadSettingResource) entityGone(ctx context.Context, entityID string, err error) bool {
	if synapse.IsNotFound(err) {
		return true
	}
	if !synapse.IsForbidden(err) {
		return false
	}
	_, getErr := r.client.GetEntity(ctx, entityID)
	return synapse.IsNotFound(getErr)
}

func (r *UploadSettingResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data UploadSettingResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	entityID := data.EntityID.ValueString()
	setting, err := r.client.GetUploadSetting(ctx, entityID)
	if err != nil {
		if r.entityGone(ctx, entityID, err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Error reading the upload setting of "+entityID, err.Error())
		return
	}
	elems := []attr.Value{}
	if setting != nil {
		for _, id := range setting.Locations {
			elems = append(elems, types.StringValue(strconv.FormatInt(id, 10)))
		}
	}
	data.ID = data.EntityID
	data.Locations = types.ListValueMust(types.StringType, elems)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *UploadSettingResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var data UploadSettingResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}
	entityID := data.EntityID.ValueString()
	if err := r.client.DeleteUploadSetting(ctx, entityID); err != nil && !r.entityGone(ctx, entityID, err) {
		resp.Diagnostics.AddError("Error deleting the upload setting of "+entityID, err.Error())
	}
}

func (r *UploadSettingResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !checkImportID(req.ID, importBySynapseID, synapse.ValidateEntityID, &resp.Diagnostics) {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), req.ID)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("entity_id"), req.ID)...)
}
