package provider

import (
	"context"
	"regexp"
	"strconv"

	"github.com/Sage-Bionetworks/terraform-provider-synapse/internal/synapse"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var (
	_ resource.Resource                = &StorageLocationResource{}
	_ resource.ResourceWithImportState = &StorageLocationResource{}
)

func NewStorageLocationResource() resource.Resource {
	return &StorageLocationResource{}
}

// StorageLocationResource manages an external S3 storage location owned by
// the caller.
type StorageLocationResource struct {
	client *synapse.Client
}

type StorageLocationResourceModel struct {
	ID         types.String `tfsdk:"id"`
	Bucket     types.String `tfsdk:"bucket"`
	BaseKey    types.String `tfsdk:"base_key"`
	StsEnabled types.Bool   `tfsdk:"sts_enabled"`
	CreatedBy  types.String `tfsdk:"created_by"`
}

// Synapse strips slashes and whitespace from both ends of a base key, so a
// key with them would read back different from the configuration.
var baseKeyRE = regexp.MustCompile(`^[^/\s](.*[^/\s])?$`)

func (r *StorageLocationResource) Metadata(ctx context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_storage_location"
}

func (r *StorageLocationResource) Schema(ctx context.Context, req resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages an external S3 storage location owned by the caller. List its `id` in a " +
			"`synapse_upload_setting` to make a project or folder upload to the bucket.\n\n" +
			"Synapse checks that the bucket has an `owner.txt` (under `base_key`, if set) that lists the caller " +
			"by user ID, user name or email, or a team the caller is in. Creating a location identical to one " +
			"the caller already has returns the existing location and its ID. Synapse compares every field of " +
			"the request, and this resource sends the same fields as the Synapse Python client's " +
			"`create_s3_storage_location` and the web UI, so a location the caller made with either is reused " +
			"when its settings match. The Python client's `StorageLocation` model also sends `endpointUrl`, and " +
			"some scripts leave out `stsEnabled`; a location made that way is not reused, and a new one is " +
			"created. Storage locations cannot change, so changing any argument creates a new location. Only " +
			"the creator can read a storage location, so the provider must be authenticated as its creator.\n\n" +
			"Synapse cannot delete a storage location: destroying this resource only removes it from the " +
			"Terraform state, and the location stays in Synapse, unused once no upload setting lists it.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "The numeric storage location ID.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"bucket": schema.StringAttribute{
				MarkdownDescription: "Name of the S3 bucket.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"base_key": schema.StringAttribute{
				MarkdownDescription: "Folder in the bucket that uploaded files go under, such as `raw/sequencing`. " +
					"Without it, files go under the root of the bucket.",
				Optional:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
				Validators: []validator.String{
					stringvalidator.RegexMatches(baseKeyRE, "must not be empty or start or end with a slash or whitespace"),
				},
			},
			"sts_enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether Synapse hands out AWS STS credentials for the location. An STS-enabled " +
					"location must be the sole upload location of a folder, set while the folder is empty. Defaults to `false`.",
				Optional:      true,
				Computed:      true,
				Default:       booldefault.StaticBool(false),
				PlanModifiers: []planmodifier.Bool{boolplanmodifier.RequiresReplace()},
			},
			"created_by": schema.StringAttribute{
				MarkdownDescription: "Synapse user ID of the location's creator, the only user who can read it.",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func (r *StorageLocationResource) Configure(ctx context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.client = clientFromProviderData(req.ProviderData, &resp.Diagnostics)
}

func (r *StorageLocationResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var data StorageLocationResourceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	location, err := r.client.CreateExternalS3StorageLocation(ctx, data.Bucket.ValueString(), data.BaseKey.ValueString(), data.StsEnabled.ValueBool())
	if err != nil {
		resp.Diagnostics.AddError("Error creating Synapse storage location for bucket "+data.Bucket.ValueString(), err.Error())
		return
	}
	storageLocationToState(location, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func (r *StorageLocationResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var data StorageLocationResourceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	location, err := r.client.GetStorageLocation(ctx, data.ID.ValueString())
	if synapse.IsNotFound(err) {
		resp.State.RemoveResource(ctx)
		return
	}
	if !r.checkRead(data.ID.ValueString(), data.CreatedBy.ValueString(), location, err, &resp.Diagnostics) {
		return
	}
	storageLocationToState(location, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

// checkRead adds an error if reading a storage location failed or found a
// location of another type, and reports whether it succeeded. creator is the
// location's creator if known.
func (r *StorageLocationResource) checkRead(id, creator string, location *synapse.StorageLocation, err error, diags *diag.Diagnostics) bool {
	summary := "Error reading Synapse storage location " + id
	if synapse.IsForbidden(err) {
		who := "its creator"
		if creator != "" {
			who += ", user " + creator + ","
		}
		diags.AddError(summary, "Only "+who+" can read storage location "+id+", and the provider is "+
			"authenticated as another user. Authenticate the provider as the creator. "+err.Error())
		return false
	}
	if err != nil {
		diags.AddError(summary, err.Error())
		return false
	}
	if location.ConcreteType != synapse.ExternalS3StorageLocationConcreteType {
		diags.AddError(summary, "Storage location "+id+" is a "+location.ConcreteType+", not an external S3 storage location.")
		return false
	}
	return true
}

// Update is never called: every argument requires replacement.
func (r *StorageLocationResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
}

// Delete only removes the location from the state: Synapse cannot delete a
// storage location.
func (r *StorageLocationResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
}

func (r *StorageLocationResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if !checkImportID(req.ID, "its numeric storage location ID, such as 12345", numericID("storage location"), &resp.Diagnostics) {
		return
	}
	location, err := r.client.GetStorageLocation(ctx, req.ID)
	if !r.checkRead(req.ID, "", location, err, &resp.Diagnostics) {
		return
	}
	var data StorageLocationResourceModel
	storageLocationToState(location, &data)
	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}

func storageLocationToState(l *synapse.StorageLocation, m *StorageLocationResourceModel) {
	m.ID = types.StringValue(strconv.FormatInt(l.StorageLocationID, 10))
	m.Bucket = types.StringValue(l.Bucket)
	m.BaseKey = stringOrNull(l.BaseKey)
	m.StsEnabled = types.BoolValue(l.StsEnabled)
	m.CreatedBy = types.StringValue(l.CreatedBy.String())
}
