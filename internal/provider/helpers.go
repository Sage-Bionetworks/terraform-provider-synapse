package provider

import (
	"context"
	"fmt"
	"regexp"
	"strconv"

	"github.com/Sage-Bionetworks/terraform-provider-synapse/internal/synapse"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// clientFromProviderData returns the client the provider configured, or adds
// an error if the provider data has the wrong type. It returns nil before the
// provider is configured.
func clientFromProviderData(providerData any, diags *diag.Diagnostics) *synapse.Client {
	if providerData == nil {
		return nil
	}
	client, ok := providerData.(*synapse.Client)
	if !ok {
		diags.AddError(
			"Unexpected provider data type",
			fmt.Sprintf("Expected *synapse.Client, got %T. Please report this issue to the provider developers.", providerData),
		)
		return nil
	}
	return client
}

// stringOrNull returns a null string for "", so optional attributes that
// Synapse omits when empty stay null in state.
func stringOrNull(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

// stringList converts a list attribute into a Go slice. Null and unknown give
// nil.
func stringList(ctx context.Context, l types.List, diags *diag.Diagnostics) []string {
	if l.IsNull() || l.IsUnknown() {
		return nil
	}
	var out []string
	diags.Append(l.ElementsAs(ctx, &out, false)...)
	return out
}

// stringSet converts a set attribute into a Go slice. Null and unknown give
// nil.
func stringSet(ctx context.Context, s types.Set, diags *diag.Diagnostics) []string {
	if s.IsNull() || s.IsUnknown() {
		return nil
	}
	var out []string
	diags.Append(s.ElementsAs(ctx, &out, false)...)
	return out
}

func listOfStrings(values []string) types.List {
	elems := make([]attr.Value, len(values))
	for i, v := range values {
		elems[i] = types.StringValue(v)
	}
	return types.ListValueMust(types.StringType, elems)
}

func setOfStrings(values []string) types.Set {
	elems := make([]attr.Value, len(values))
	for i, v := range values {
		elems[i] = types.StringValue(v)
	}
	return types.SetValueMust(types.StringType, elems)
}

// ── Validators ───────────────────────────────────────────────────────────────

// IDs end up in Synapse request paths, so every attribute and import ID that
// holds one is checked against its format: a "#", "?", "/" or ".." in an ID
// would otherwise send the request to another object. The client checks them
// again before sending anything.

// funcStringValidator adapts a Go check into a string validator.
type funcStringValidator struct {
	description string
	check       func(string) error
}

func (v funcStringValidator) Description(context.Context) string { return v.description }

func (v funcStringValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v funcStringValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := v.check(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid value", err.Error())
	}
}

// entityIDValidator accepts a Synapse entity ID such as syn12345678.
func entityIDValidator() validator.String {
	return funcStringValidator{
		description: "must be a Synapse entity ID such as syn12345678",
		check:       synapse.ValidateEntityID,
	}
}

// numericID returns a check for a numeric ID of the given kind, such as
// "team".
func numericID(kind string) func(string) error {
	return func(id string) error { return synapse.ValidateNumericID(kind, id) }
}

// numericIDValidator accepts a numeric ID of the given kind.
func numericIDValidator(kind string) validator.String {
	return funcStringValidator{
		description: "must be a numeric " + kind + " ID",
		check:       numericID(kind),
	}
}

// schemaURIValidator accepts a JSON schema URI, with or without a version.
func schemaURIValidator() validator.String {
	return funcStringValidator{
		description: "must be a JSON schema URI such as my.org-Biospecimen-1.0.0 or my.org-Biospecimen",
		check:       synapse.ValidateSchemaURI,
	}
}

func organizationNameValidator() validator.String {
	return funcStringValidator{
		description: "must be a valid JSON schema organization name",
		check:       synapse.ValidateOrganizationName,
	}
}

// checkImportID checks an import ID and, if it is invalid, adds an error
// saying what to import the resource by (for example "its name, such as
// example.org"). It reports whether the ID is valid.
func checkImportID(id, importBy string, check func(string) error, diags *diag.Diagnostics) bool {
	if err := check(id); err != nil {
		diags.AddError("Invalid import ID", "Import this resource by "+importBy+": "+err.Error())
		return false
	}
	return true
}

// importBySynapseID is the importBy text of resources imported by an entity
// ID.
const importBySynapseID = "a Synapse entity ID, such as syn12345678"

// ── Grants ───────────────────────────────────────────────────────────────────

// GrantModel is one principal's permissions in a grant block.
type GrantModel struct {
	PrincipalID types.String `tfsdk:"principal_id"`
	AccessType  types.Set    `tfsdk:"access_type"`
}

var accessTypeRE = regexp.MustCompile(`^[A-Z_]+$`)

// principalIDValidator accepts a numeric principal ID, PUBLIC or
// AUTHENTICATED_USERS.
type principalIDValidator struct{}

func (principalIDValidator) Description(context.Context) string {
	return "must be a numeric principal ID, PUBLIC or AUTHENTICATED_USERS"
}

func (v principalIDValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (principalIDValidator) ValidateString(ctx context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if _, err := synapse.ParsePrincipalID(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid principal", err.Error())
	}
}

func grantBlock(description string) schema.SetNestedBlock {
	return schema.SetNestedBlock{
		MarkdownDescription: description,
		NestedObject: schema.NestedBlockObject{
			Attributes: map[string]schema.Attribute{
				"principal_id": schema.StringAttribute{
					MarkdownDescription: "Principal to grant access to: a team or user ID (for example " +
						"`synapse_team.x.id`), `PUBLIC` or `AUTHENTICATED_USERS`.",
					Required:   true,
					Validators: []validator.String{principalIDValidator{}},
				},
				"access_type": schema.SetAttribute{
					MarkdownDescription: "Permissions to grant, such as `READ`, `DOWNLOAD`, `CREATE`, `UPDATE`, " +
						"`DELETE`, `CHANGE_PERMISSIONS`, `CHANGE_SETTINGS` and `MODERATE`.",
					Required:    true,
					ElementType: types.StringType,
					Validators: []validator.Set{
						setvalidator.SizeAtLeast(1),
						setvalidator.ValueStringsAre(stringvalidator.RegexMatches(accessTypeRE, "must be an upper-case access type such as READ")),
					},
				},
			},
		},
	}
}

// validateGrantConfig rejects duplicate principals in the grant blocks of a
// configuration. The blocks are read as a set first, because a dynamic block
// whose for_each is unknown until apply is an unknown set.
func validateGrantConfig(ctx context.Context, config tfsdk.Config, diags *diag.Diagnostics) {
	var set types.Set
	diags.Append(config.GetAttribute(ctx, path.Root("grant"), &set)...)
	if diags.HasError() || set.IsNull() || set.IsUnknown() {
		return
	}
	var grants []GrantModel
	diags.Append(set.ElementsAs(ctx, &grants, false)...)
	validateUniquePrincipals(grants, diags)
}

// validateUniquePrincipals rejects two grant blocks for the same principal.
func validateUniquePrincipals(grants []GrantModel, diags *diag.Diagnostics) {
	seen := map[int64]string{}
	for _, g := range grants {
		if g.PrincipalID.IsUnknown() || g.PrincipalID.IsNull() {
			continue
		}
		id, err := synapse.ParsePrincipalID(g.PrincipalID.ValueString())
		if err != nil {
			continue
		}
		if prev, ok := seen[id]; ok {
			diags.AddAttributeError(path.Root("grant"), "Duplicate principal",
				"Principal "+g.PrincipalID.ValueString()+" (also given as "+prev+") has more than one grant block. "+
					"Put all of its permissions in one block.")
			return
		}
		seen[id] = g.PrincipalID.ValueString()
	}
}

// grantsFromModel converts grant blocks into grants for the API.
func grantsFromModel(ctx context.Context, models []GrantModel, diags *diag.Diagnostics) []synapse.Grant {
	grants := make([]synapse.Grant, 0, len(models))
	for _, m := range models {
		id, err := synapse.ParsePrincipalID(m.PrincipalID.ValueString())
		if err != nil {
			diags.AddError("Invalid principal_id", err.Error())
			return nil
		}
		grants = append(grants, synapse.Grant{PrincipalID: id, AccessType: stringSet(ctx, m.AccessType, diags)})
	}
	return grants
}

// principalSet returns the principals of grant blocks.
func principalSet(models []GrantModel) map[int64]bool {
	out := map[int64]bool{}
	for _, m := range models {
		if id, err := synapse.ParsePrincipalID(m.PrincipalID.ValueString()); err == nil {
			out[id] = true
		}
	}
	return out
}

// grantsToModel converts grants read from Synapse into grant blocks. A
// principal is written the way prior wrote it (for example PUBLIC rather than
// 273949), so reading back does not show a change.
func grantsToModel(grants []synapse.Grant, prior []GrantModel) []GrantModel {
	spelling := map[int64]string{}
	for _, m := range prior {
		if id, err := synapse.ParsePrincipalID(m.PrincipalID.ValueString()); err == nil {
			spelling[id] = m.PrincipalID.ValueString()
		}
	}
	out := make([]GrantModel, 0, len(grants))
	for _, g := range grants {
		principal, ok := spelling[g.PrincipalID]
		if !ok {
			principal = strconv.FormatInt(g.PrincipalID, 10)
		}
		out = append(out, GrantModel{PrincipalID: types.StringValue(principal), AccessType: setOfStrings(g.AccessType)})
	}
	return out
}
