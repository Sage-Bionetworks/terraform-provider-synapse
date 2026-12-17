package provider

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"

	"github.com/Sage-Bionetworks/terraform-provider-synapse/internal/synapse"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	"github.com/hashicorp/terraform-plugin-framework/function"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

var _ provider.Provider = &SynapseProvider{}

// SynapseProvider defines the Synapse Terraform provider implementation.
type SynapseProvider struct {
	version string

	// httpClient, when set, replaces the Synapse client's default HTTP
	// client. Tests use it to keep requests from leaving the machine.
	httpClient *http.Client
}

// SynapseProviderModel describes the provider configuration.
type SynapseProviderModel struct {
	AuthToken      types.String `tfsdk:"auth_token"`
	AllowedUserIDs types.Set    `tfsdk:"allowed_user_ids"`
	Staging        types.Bool   `tfsdk:"staging"`
	RepoEndpoint   types.String `tfsdk:"repo_endpoint"`
	FileEndpoint   types.String `tfsdk:"file_endpoint"`
}

func (p *SynapseProvider) Metadata(ctx context.Context, req provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "synapse"
	resp.Version = p.version
}

func (p *SynapseProvider) Schema(ctx context.Context, req provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Provider for managing Synapse.org resources as infrastructure as code.",
		Attributes: map[string]schema.Attribute{
			"auth_token": schema.StringAttribute{
				MarkdownDescription: "Synapse personal access token. Defaults to the `SYNAPSE_AUTH_TOKEN` environment " +
					"variable, then to `authtoken` in the `[authentication]` section of `~/.synapseConfig`.",
				Optional:  true,
				Sensitive: true,
			},
			"allowed_user_ids": schema.SetAttribute{
				MarkdownDescription: "The Synapse user IDs whose auth token the provider accepts. When set, the " +
					"provider asks Synapse whose token it has before any other request, on every plan and apply, " +
					"and fails unless that user is listed. Use it when a configuration holds several users' " +
					"tokens, such as one provider per service account: a token stored under the wrong account " +
					"then fails before it changes anything, including when a saved plan is applied with another " +
					"copy of the tokens.",
				ElementType: types.StringType,
				Optional:    true,
				Validators: []validator.Set{
					setvalidator.SizeAtLeast(1),
					setvalidator.ValueStringsAre(numericIDValidator("user")),
				},
			},
			"staging": schema.BoolAttribute{
				MarkdownDescription: "Send every request to Synapse staging (`https://staging.synapse.org`) instead of " +
					"production. When set, it beats the environment: `staging = false` means production even if " +
					"`SYNAPSE_REPO_ENDPOINT`, `SYNAPSE_FILE_ENDPOINT` or `SYNAPSE_STAGING` is set. When null, those " +
					"endpoint variables apply, then `SYNAPSE_STAGING` (`1`, `true` or `yes`), then production. " +
					"`repo_endpoint` and `file_endpoint` beat it. Staging is a copy of production, so the same " +
					"Synapse IDs exist in both: keep the state of staging and production configurations apart.",
				Optional: true,
			},
			"repo_endpoint": schema.StringAttribute{
				MarkdownDescription: endpointDescription("repository", "https://repo-prod.prod.sagebase.org/repo/v1",
					"SYNAPSE_REPO_ENDPOINT", "file_endpoint"),
				Optional: true,
			},
			"file_endpoint": schema.StringAttribute{
				MarkdownDescription: endpointDescription("file", "https://file-prod.prod.sagebase.org/file/v1",
					"SYNAPSE_FILE_ENDPOINT", "repo_endpoint"),
				Optional: true,
			},
		},
	}
}

func endpointDescription(service, example, envVar, other string) string {
	return fmt.Sprintf("Override the %s service URL, e.g. `%s`. It beats `staging`. When unset, `staging` "+
		"decides if it is set; otherwise the URL defaults to the `%s` environment variable, then to staging if "+
		"`SYNAPSE_STAGING` is set, then to production. Set `%s` too: overriding only one of the two is an error. "+
		"The auth token is sent to this URL, so it must use `https`, except on a loopback host (`localhost`, "+
		"`127.0.0.0/8`, `::1`), and a host outside `sagebase.org` and `synapse.org` gets a warning.",
		service, example, envVar, other)
}

func envBool(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "1", "true", "yes":
		return true
	}
	return false
}

func firstSet(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

func (p *SynapseProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var data SynapseProviderModel

	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	repo := resolveEndpoint("repo_endpoint", data.RepoEndpoint, data.Staging, "SYNAPSE_REPO_ENDPOINT",
		synapse.ProductionRepoEndpoint, synapse.StagingRepoEndpoint)
	file := resolveEndpoint("file_endpoint", data.FileEndpoint, data.Staging, "SYNAPSE_FILE_ENDPOINT",
		synapse.ProductionFileEndpoint, synapse.StagingFileEndpoint)
	resp.Diagnostics.Append(checkEndpoints(repo, file)...)
	if resp.Diagnostics.HasError() {
		return
	}

	authToken := os.Getenv("SYNAPSE_AUTH_TOKEN")
	if !data.AuthToken.IsNull() && !data.AuthToken.IsUnknown() {
		authToken = data.AuthToken.ValueString()
	}
	if authToken == "" {
		token, err := synapse.TokenFromConfigFile(synapse.DefaultConfigFile())
		if err != nil {
			resp.Diagnostics.AddWarning("Could not read ~/.synapseConfig", err.Error())
		}
		authToken = token
	}
	if authToken == "" {
		resp.Diagnostics.AddAttributeError(
			path.Root("auth_token"),
			"Missing Synapse auth token",
			"Set auth_token in the provider block, the SYNAPSE_AUTH_TOKEN environment variable, "+
				"or authtoken in the [authentication] section of ~/.synapseConfig.",
		)
		return
	}

	client := synapse.NewClientWithOptions(synapse.Options{
		AuthToken:    authToken,
		RepoEndpoint: repo.url,
		FileEndpoint: file.url,
		UserAgent:    "terraform-provider-synapse/" + p.version,
		HTTPClient:   p.httpClient,
	})
	// While auth_token, repo_endpoint or staging is unknown at plan, the client
	// holds a fallback token or repository endpoint, not the one apply uses:
	// apply checks the configured ones.
	if !data.AuthToken.IsUnknown() && !data.RepoEndpoint.IsUnknown() && !data.Staging.IsUnknown() {
		resp.Diagnostics.Append(checkTokenUser(ctx, client, data.AllowedUserIDs)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	resp.DataSourceData = client
	resp.ResourceData = client
}

// checkTokenUser fails unless the token is one of the allowed users'. It runs
// whenever the provider is configured, before any other request: at plan, and
// again at apply, which reads no data source of a saved plan again but does
// configure the provider again.
func checkTokenUser(ctx context.Context, client *synapse.Client, allowed types.Set) diag.Diagnostics {
	var diags diag.Diagnostics
	if allowed.IsNull() || allowed.IsUnknown() {
		return diags
	}
	var ids []types.String
	diags.Append(allowed.ElementsAs(ctx, &ids, false)...)
	if diags.HasError() {
		return diags
	}
	want := make([]string, 0, len(ids))
	for _, id := range ids {
		// An ID that is unknown at plan is known at apply, which checks then.
		if id.IsUnknown() {
			return diags
		}
		want = append(want, id.ValueString())
	}
	profile, err := client.GetMyProfile(ctx)
	if err != nil {
		diags.AddAttributeError(path.Root("allowed_user_ids"), "Could not check whose auth token this is", err.Error())
		return diags
	}
	if !slices.Contains(want, profile.OwnerID) {
		slices.Sort(want)
		diags.AddAttributeError(path.Root("allowed_user_ids"), "Auth token of another user", fmt.Sprintf(
			"The auth token is user %s's (%s), who is not in allowed_user_ids (%s). Give the provider the token "+
				"of one of those users.", profile.OwnerID, profile.UserName, strings.Join(want, ", ")))
	}
	return diags
}

// endpoint is a resolved service URL and what set it.
type endpoint struct {
	attribute  string // the provider attribute, e.g. repo_endpoint
	url        string
	source     string // what set url, for diagnostics
	production string
	staging    string
}

// resolveEndpoint picks a service URL. A setting in the provider block beats
// the environment: the endpoint attribute, then staging when it is not null,
// then the endpoint environment variable, then SYNAPSE_STAGING, then
// production. So staging = false means production whatever the environment
// says.
func resolveEndpoint(attribute string, configured types.String, staging types.Bool, envVar, production, stagingURL string) endpoint {
	e := endpoint{attribute: attribute, production: production, staging: stagingURL}
	switch {
	case configured.ValueString() != "": // "" when null or unknown
		e.url, e.source = configured.ValueString(), attribute
	case !staging.IsNull() && !staging.IsUnknown():
		e.url, e.source = production, "staging = false"
		if staging.ValueBool() {
			e.url, e.source = stagingURL, "staging = true"
		}
	case os.Getenv(envVar) != "":
		e.url, e.source = os.Getenv(envVar), envVar
	case envBool("SYNAPSE_STAGING"):
		e.url, e.source = stagingURL, "SYNAPSE_STAGING"
	default:
		e.url, e.source = production, "the production default"
	}
	return e
}

// stack describes the Synapse the endpoint belongs to.
func (e endpoint) stack() string {
	switch strings.TrimRight(e.url, "/") {
	case e.production:
		return "production"
	case e.staging:
		return "staging"
	}
	return "a custom URL"
}

// String shows the URL without any password in it.
func (e endpoint) String() string {
	if u, err := url.Parse(e.url); err == nil {
		return u.Redacted()
	}
	return e.url
}

// diagnostic points d at the endpoint's attribute when the URL came from it.
func (e endpoint) diagnostic(d diag.Diagnostic) diag.Diagnostic {
	if e.source == e.attribute {
		return diag.WithPath(path.Root(e.attribute), d)
	}
	return d
}

// checkEndpoints guards the auth token, which is sent to both endpoints: each
// must use https, unless its host is a loopback address, a host outside
// Synapse gets a warning, and both must point at the same Synapse.
func checkEndpoints(repo, file endpoint) diag.Diagnostics {
	var diags diag.Diagnostics
	for _, e := range []endpoint{repo, file} {
		u, err := url.Parse(e.url)
		if err != nil || u.Host == "" {
			diags.Append(e.diagnostic(diag.NewErrorDiagnostic("Invalid Synapse endpoint", fmt.Sprintf(
				"%s (from %s) must be an absolute URL such as %s, got %q.", e.attribute, e.source, e.production, e))))
			continue
		}
		host := u.Hostname()
		if u.Scheme != "https" && (u.Scheme != "http" || !isLoopbackHost(host)) {
			diags.Append(e.diagnostic(diag.NewErrorDiagnostic("Insecure Synapse endpoint", fmt.Sprintf(
				"%s (from %s) is %s. The Synapse auth token is sent to it, so it must use https; plain http "+
					"is accepted only for a loopback host (localhost, 127.0.0.0/8, ::1).", e.attribute, e.source, e))))
		}
		// A loopback endpoint is a local test server, not somewhere a token leaks to.
		if !isSynapseHost(host) && !isLoopbackHost(host) {
			diags.Append(e.diagnostic(diag.NewWarningDiagnostic("Synapse endpoint outside Synapse", fmt.Sprintf(
				"%s (from %s) is %s, whose host is not under sagebase.org or synapse.org. Your Synapse auth "+
					"token is sent to it: use it only if you trust that host.", e.attribute, e.source, e))))
		}
	}
	if repo.stack() != file.stack() {
		diags.AddError("Incomplete Synapse endpoint override", fmt.Sprintf(
			"repo_endpoint is %s (%s, from %s) but file_endpoint is %s (%s, from %s): they must point at the "+
				"same Synapse. Set both repo_endpoint and file_endpoint, or both SYNAPSE_REPO_ENDPOINT and "+
				"SYNAPSE_FILE_ENDPOINT.", repo, repo.stack(), repo.source, file, file.stack(), file.source))
	}
	return diags
}

// isLoopbackHost reports whether host is localhost or a loopback IP address
// (127.0.0.0/8 or ::1).
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// isSynapseHost reports whether host is sagebase.org, synapse.org or under one
// of them.
func isSynapseHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	for _, domain := range []string{"sagebase.org", "synapse.org"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func (p *SynapseProvider) Resources(ctx context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewProjectResource,
		NewFolderResource,
		NewTeamResource,
		NewACLResource,
		NewACLGrantsResource,
		NewSchemaOrganizationResource,
		NewJSONSchemaResource,
		NewSchemaBindingResource,
		NewRecordSetResource,
		NewSchemaEntityViewResource,
		NewCurationTaskResource,
		NewStorageLocationResource,
		NewUploadSettingResource,
	}
}

func (p *SynapseProvider) DataSources(ctx context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewUserProfileDataSource,
	}
}

func (p *SynapseProvider) Functions(ctx context.Context) []func() function.Function {
	return []func() function.Function{}
}

func (p *SynapseProvider) EphemeralResources(ctx context.Context) []func() ephemeral.EphemeralResource {
	return []func() ephemeral.EphemeralResource{}
}

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &SynapseProvider{
			version: version,
		}
	}
}
