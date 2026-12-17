package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Sage-Bionetworks/terraform-provider-synapse/internal/synapse"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-testing/config"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Every test here starts the fake first, so even a token found by mistake
// is only ever sent to the fake (or to a closed local port). Tests whose
// configuration resolves to production or staging use the offline provider,
// which never sends a request off the machine.

const profileConfig = `
data "synapse_user_profile" "me" {}
`

func profileStep(providerBlock string) resource.TestStep {
	return resource.TestStep{
		Config: providerBlock + profileConfig,
		Check:  resource.TestCheckResourceAttr("data.synapse_user_profile.me", "id", fakeUserID),
	}
}

// offlineTransport passes requests to a loopback host (the fake) on and
// answers any other with an error naming its URL, so a test sees where a
// request would have gone without it leaving the machine.
type offlineTransport struct{}

func (offlineTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if isLoopbackHost(r.URL.Hostname()) {
		return http.DefaultTransport.RoundTrip(r)
	}
	if r.Body != nil {
		_ = r.Body.Close()
	}
	body, err := json.Marshal(map[string]string{"reason": "offline test refused " + r.URL.String()})
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusMisdirectedRequest,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(body)),
		Request:    r,
	}, nil
}

var offlineHTTPClient = &http.Client{Transport: offlineTransport{}}

// offlineProviderFactories serve a provider that sends requests only to
// loopback hosts.
var offlineProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"synapse": providerserver.NewProtocol6WithError(&SynapseProvider{version: "test", httpClient: offlineHTTPClient}),
}

// refused matches the error of a request the offline provider did not send
// to the given endpoint.
func refused(endpoint string) *regexp.Regexp {
	return regexp.MustCompile(`offline test refused\s+` + regexp.QuoteMeta(endpoint) + `/`)
}

// errorText matches text in a Terraform error, which the CLI wraps at spaces.
func errorText(text string) *regexp.Regexp {
	return regexp.MustCompile(strings.Join(strings.Fields(regexp.QuoteMeta(text)), `\s+`))
}

func TestProviderMissingToken(t *testing.T) {
	newFakeSynapse(t)
	t.Setenv("SYNAPSE_AUTH_TOKEN", "")
	t.Setenv("HOME", t.TempDir()) // no ~/.synapseConfig

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      `provider "synapse" {}` + profileConfig,
				ExpectError: regexp.MustCompile(`Missing Synapse auth token`),
			},
		},
	})
}

func TestProviderTokenFromSynapseConfig(t *testing.T) {
	newFakeSynapse(t)
	home := t.TempDir()
	config := "[authentication]\nusername = fake-user\nauthtoken = " + fakeToken + "\n"
	if err := os.WriteFile(filepath.Join(home, ".synapseConfig"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SYNAPSE_AUTH_TOKEN", "")
	t.Setenv("HOME", home)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps:                    []resource.TestStep{profileStep(`provider "synapse" {}`)},
	})
}

func TestProviderTokenPrecedence(t *testing.T) {
	newFakeSynapse(t)
	t.Setenv("SYNAPSE_AUTH_TOKEN", "wrong-token")
	t.Setenv("HOME", t.TempDir())

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// The environment token is used without auth_token ...
			{
				Config:      `provider "synapse" {}` + profileConfig,
				ExpectError: regexp.MustCompile(`missing or wrong token`),
			},
			// ... and auth_token in the provider block overrides it.
			profileStep(fmt.Sprintf(`provider "synapse" { auth_token = %q }`, fakeToken)),
		},
	})
}

func TestProviderAllowedUserIDs(t *testing.T) {
	fake := newFakeSynapse(t)
	project := `
resource "synapse_project" "p" {
  name = "allowed-user-ids"
}
`

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// IDs must be numeric user IDs ...
			{
				Config:      `provider "synapse" { allowed_user_ids = ["syn1000"] }` + project,
				PlanOnly:    true,
				ExpectError: errorText(`"syn1000" is not a user ID`),
			},
			// ... and an empty set allows no one.
			{
				Config:      `provider "synapse" { allowed_user_ids = [] }` + project,
				PlanOnly:    true,
				ExpectError: errorText("set must contain at least 1 elements"),
			},
			// The token of a user who is not listed fails before any other
			// request ...
			{
				Config:      `provider "synapse" { allowed_user_ids = ["2000", "3000"] }` + project,
				ExpectError: errorText("The auth token is user 1000's (fake-user), who is not in allowed_user_ids (2000, 3000)."),
			},
			{
				PreConfig: func() {
					if made := fake.Requests("/repo/v1/entity"); len(made) != 0 {
						t.Errorf("requests with another user's token: %v", made)
					}
				},
				// ... and a listed user's token works.
				Config: `provider "synapse" { allowed_user_ids = ["2000", "` + fakeUserID + `"] }` + project,
			},
		},
	})
}

// TestProviderAllowedUserIDsWaitForUnknownSettings checks that while a setting
// that picks the token or the repository endpoint is unknown at plan, the
// token is not checked with the fallback the plan uses in its place, and that
// apply checks it once the setting is known.
func TestProviderAllowedUserIDsWaitForUnknownSettings(t *testing.T) {
	project := `
resource "synapse_project" "p" {
  name = "allowed-user-ids-unknown-settings"
}
`
	for _, tc := range []struct {
		name     string
		provider string // the provider block, with {fake} for the fake's URL
		// planOnly is set where the known setting points at a real Synapse,
		// which the offline provider never reaches.
		planOnly bool
	}{
		{
			name: "auth_token",
			provider: `
resource "terraform_data" "setting" {
  input = "` + fakeToken + `"
}

provider "synapse" {
  auth_token       = terraform_data.setting.output
  repo_endpoint    = "{fake}/repo/v1"
  file_endpoint    = "{fake}/file/v1"
  allowed_user_ids = ["` + fakeUserID + `"]
}
`,
		},
		{
			name: "repo_endpoint",
			provider: `
resource "terraform_data" "setting" {
  input = "{fake}"
}

provider "synapse" {
  repo_endpoint    = "${terraform_data.setting.output}/repo/v1"
  file_endpoint    = "${terraform_data.setting.output}/file/v1"
  allowed_user_ids = ["` + fakeUserID + `"]
}
`,
		},
		{
			name: "staging",
			provider: `
resource "terraform_data" "setting" {
  input = false
}

provider "synapse" {
  staging          = terraform_data.setting.output
  allowed_user_ids = ["` + fakeUserID + `"]
}
`,
			planOnly: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := newFakeSynapse(t)
			// The fallbacks: a token that is no one's, and production, which
			// the offline provider refuses.
			t.Setenv("SYNAPSE_REPO_ENDPOINT", "")
			t.Setenv("SYNAPSE_FILE_ENDPOINT", "")
			if tc.name == "auth_token" {
				t.Setenv("SYNAPSE_AUTH_TOKEN", "wrong-token")
			}
			step := resource.TestStep{
				Config:             strings.ReplaceAll(tc.provider, "{fake}", fake.srv.URL) + project,
				PlanOnly:           tc.planOnly,
				ExpectNonEmptyPlan: tc.planOnly,
			}
			if !tc.planOnly {
				step.Check = func(*terraform.State) error {
					if len(fake.EntitiesOfType(synapse.ProjectConcreteType)) != 1 {
						return fmt.Errorf("the project was not made")
					}
					return nil
				}
			}
			resource.UnitTest(t, resource.TestCase{
				ProtoV6ProviderFactories: offlineProviderFactories,
				Steps:                    []resource.TestStep{step},
			})
		})
	}
}

// TestProviderAllowedUserIDsAtApply checks that applying a saved plan checks
// the token again: a plan made with the right token, applied with another
// user's, changes nothing.
func TestProviderAllowedUserIDsAtApply(t *testing.T) {
	fake := newFakeSynapse(t)
	tf := newTerraformRunner(t, "examples/provider")
	tf.write(filepath.Join(tf.dir, "provider.tf"), `
terraform {
  required_providers {
    synapse = {
      source = "Sage-Bionetworks/synapse"
    }
  }
}

provider "synapse" {
  allowed_user_ids = ["`+fakeUserID+`"]
}

resource "synapse_project" "p" {
  name = "allowed-user-ids-at-apply"
}
`)
	tf.run("plan", "-input=false", "-out=saved.tfplan")

	fake.SetTokenUser("2000")
	out, code := tf.exec("apply", "-input=false", "-no-color", "saved.tfplan")
	if code == 0 || !errorText("The auth token is user 2000's").MatchString(out) {
		t.Fatalf("applying with another user's token: exit %d:\n%s", code, out)
	}
	if made := fake.Requests("/repo/v1/entity"); len(made) != 0 {
		t.Errorf("requests with another user's token: %v", made)
	}
}

func TestProviderEndpointPrecedence(t *testing.T) {
	fake := newFakeSynapse(t)
	// A closed local port: nothing listens there.
	t.Setenv("SYNAPSE_REPO_ENDPOINT", "http://127.0.0.1:1/repo/v1")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			// The environment endpoint is used without repo_endpoint ...
			{
				Config:      `provider "synapse" {}` + profileConfig,
				ExpectError: regexp.MustCompile(`127\.0\.0\.1:1`),
			},
			// ... repo_endpoint in the provider block overrides it ...
			profileStep(fmt.Sprintf(`provider "synapse" { repo_endpoint = %q }`, fake.srv.URL+"/repo/v1")),
			// ... and an explicit endpoint wins over staging.
			profileStep(fmt.Sprintf(`provider "synapse" {
  staging       = true
  repo_endpoint = %q
  file_endpoint = %q
}`, fake.srv.URL+"/repo/v1", fake.srv.URL+"/file/v1")),
		},
	})
}

func TestProviderStagingBeatsEnvironmentEndpoints(t *testing.T) {
	newFakeSynapse(t) // sets SYNAPSE_REPO_ENDPOINT and SYNAPSE_FILE_ENDPOINT

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: offlineProviderFactories,
		Steps: []resource.TestStep{
			// staging in the provider block beats the endpoint variables ...
			{
				Config:      `provider "synapse" { staging = true }` + profileConfig,
				ExpectError: refused(synapse.StagingRepoEndpoint),
			},
			// ... so staging = false means production ...
			{
				Config:      `provider "synapse" { staging = false }` + profileConfig,
				ExpectError: refused(synapse.ProductionRepoEndpoint),
			},
			// ... and without staging the endpoint variables apply.
			profileStep(`provider "synapse" {}`),
		},
	})
}

func TestProviderEnvironmentStaging(t *testing.T) {
	newFakeSynapse(t)
	t.Setenv("SYNAPSE_STAGING", "1")

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: offlineProviderFactories,
		Steps: []resource.TestStep{
			// The endpoint variables beat SYNAPSE_STAGING ...
			profileStep(`provider "synapse" {}`),
			// ... which applies without them ...
			{
				PreConfig: func() {
					t.Setenv("SYNAPSE_REPO_ENDPOINT", "")
					t.Setenv("SYNAPSE_FILE_ENDPOINT", "")
				},
				Config:      `provider "synapse" {}` + profileConfig,
				ExpectError: refused(synapse.StagingRepoEndpoint),
			},
			// ... unless staging in the provider block says otherwise.
			{
				Config:      `provider "synapse" { staging = false }` + profileConfig,
				ExpectError: refused(synapse.ProductionRepoEndpoint),
			},
		},
	})
}

// TestProviderExampleStaging checks that the provider example, which sets
// staging from a variable, leaves the choice to SYNAPSE_STAGING by default.
func TestProviderExampleStaging(t *testing.T) {
	newFakeSynapse(t)
	t.Setenv("SYNAPSE_REPO_ENDPOINT", "")
	t.Setenv("SYNAPSE_FILE_ENDPOINT", "")
	t.Setenv("SYNAPSE_STAGING", "1")
	// The example names the provider by its registry source.
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "sage-bionetworks")
	example, err := os.ReadFile(filepath.Join("..", "..", "examples", "provider", "provider.tf"))
	if err != nil {
		t.Fatal(err)
	}
	cfg := string(example) + profileConfig

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: offlineProviderFactories,
		Steps: []resource.TestStep{
			// use_staging is null by default, so SYNAPSE_STAGING applies ...
			{Config: cfg, ExpectError: refused(synapse.StagingRepoEndpoint)},
			// ... unless it is set ...
			{
				Config:          cfg,
				ConfigVariables: config.Variables{"use_staging": config.BoolVariable(false)},
				ExpectError:     refused(synapse.ProductionRepoEndpoint),
			},
			// ... and without SYNAPSE_STAGING the example uses production.
			{
				PreConfig:   func() { t.Setenv("SYNAPSE_STAGING", "") },
				Config:      cfg,
				ExpectError: refused(synapse.ProductionRepoEndpoint),
			},
		},
	})
}

func TestProviderPartialEndpointOverride(t *testing.T) {
	fake := newFakeSynapse(t)
	repo := fake.srv.URL + "/repo/v1"

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: offlineProviderFactories,
		Steps: []resource.TestStep{
			// staging = true sets file_endpoint, which then points at another
			// Synapse than repo_endpoint ...
			{
				Config: fmt.Sprintf(`provider "synapse" {
  staging       = true
  repo_endpoint = %q
}`, repo) + profileConfig,
				ExpectError: errorText(fmt.Sprintf("repo_endpoint is %s (a custom URL, from repo_endpoint) but "+
					"file_endpoint is %s (staging, from staging = true)", repo, synapse.StagingFileEndpoint)),
			},
			// ... as do a production and a staging endpoint ...
			{
				Config: fmt.Sprintf(`provider "synapse" {
  repo_endpoint = %q
  file_endpoint = %q
}`, synapse.ProductionRepoEndpoint, synapse.StagingFileEndpoint) + profileConfig,
				ExpectError: errorText("Incomplete Synapse endpoint override"),
			},
			// ... and a single endpoint variable.
			{
				PreConfig:   func() { t.Setenv("SYNAPSE_FILE_ENDPOINT", "") },
				Config:      `provider "synapse" {}` + profileConfig,
				ExpectError: errorText("file_endpoint is " + synapse.ProductionFileEndpoint + " (production, from the production default)"),
			},
		},
	})
}

func TestProviderEndpointRequiresHTTPS(t *testing.T) {
	fake := newFakeSynapse(t)
	localhost := strings.Replace(fake.srv.URL, "127.0.0.1", "localhost", 1)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: offlineProviderFactories,
		Steps: []resource.TestStep{
			// Plain http is rejected for a host that is not a loopback
			// address, in the provider block ...
			{
				Config: fmt.Sprintf(`provider "synapse" {
  repo_endpoint = %q
  file_endpoint = %q
}`, strings.Replace(synapse.ProductionRepoEndpoint, "https:", "http:", 1),
					strings.Replace(synapse.ProductionFileEndpoint, "https:", "http:", 1)) + profileConfig,
				ExpectError: errorText("Insecure Synapse endpoint"),
			},
			// ... or in the environment ...
			{
				PreConfig: func() {
					t.Setenv("SYNAPSE_REPO_ENDPOINT", "http://synapse.example.com/repo/v1")
					t.Setenv("SYNAPSE_FILE_ENDPOINT", "http://synapse.example.com/file/v1")
				},
				Config:      `provider "synapse" {}` + profileConfig,
				ExpectError: errorText("repo_endpoint (from SYNAPSE_REPO_ENDPOINT) is http://synapse.example.com/repo/v1"),
			},
			// ... but accepted for localhost, as it is for 127.0.0.1 in the
			// other tests.
			profileStep(fmt.Sprintf(`provider "synapse" {
  repo_endpoint = %q
  file_endpoint = %q
}`, localhost+"/repo/v1", localhost+"/file/v1")),
		},
	})
}

// configureEndpoints runs the provider's Configure with the given endpoints
// and returns its diagnostics. Terraform tests cannot check warnings.
func configureEndpoints(t *testing.T, repo, file string) diag.Diagnostics {
	t.Helper()
	p := &SynapseProvider{version: "test", httpClient: offlineHTTPClient}
	var schemaResp provider.SchemaResponse
	p.Schema(t.Context(), provider.SchemaRequest{}, &schemaResp)
	raw := tftypes.NewValue(schemaResp.Schema.Type().TerraformType(t.Context()), map[string]tftypes.Value{
		"auth_token":       tftypes.NewValue(tftypes.String, nil),
		"allowed_user_ids": tftypes.NewValue(tftypes.Set{ElementType: tftypes.String}, nil),
		"staging":          tftypes.NewValue(tftypes.Bool, nil),
		"repo_endpoint":    tftypes.NewValue(tftypes.String, repo),
		"file_endpoint":    tftypes.NewValue(tftypes.String, file),
	})
	var resp provider.ConfigureResponse
	p.Configure(t.Context(), provider.ConfigureRequest{Config: tfsdk.Config{Schema: schemaResp.Schema, Raw: raw}}, &resp)
	return resp.Diagnostics
}

func TestProviderNonSynapseHostWarning(t *testing.T) {
	newFakeSynapse(t)

	for _, tc := range []struct {
		name, repo, file string
		warned           []string // hosts warned about
	}{
		{name: "production", repo: synapse.ProductionRepoEndpoint, file: synapse.ProductionFileEndpoint},
		{name: "staging", repo: synapse.StagingRepoEndpoint, file: synapse.StagingFileEndpoint},
		{name: "synapse.org", repo: "https://repo.synapse.org/repo/v1", file: "https://FILE.Synapse.org./file/v1"},
		{
			name:   "other host",
			repo:   "https://synapse.example.com/repo/v1",
			file:   "https://synapse.example.com/file/v1",
			warned: []string{"synapse.example.com", "synapse.example.com"},
		},
		{
			name:   "look-alikes",
			repo:   "https://evilsagebase.org/repo/v1",
			file:   "https://synapse.org.example.com/file/v1",
			warned: []string{"evilsagebase.org", "synapse.org.example.com"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			diags := configureEndpoints(t, tc.repo, tc.file)
			if diags.HasError() {
				t.Fatalf("unexpected errors: %v", diags.Errors())
			}
			warnings := diags.Warnings()
			if len(warnings) != len(tc.warned) {
				t.Fatalf("got %d warnings, want %d: %v", len(warnings), len(tc.warned), warnings)
			}
			for i, w := range warnings {
				if w.Summary() != "Synapse endpoint outside Synapse" || !strings.Contains(w.Detail(), "//"+tc.warned[i]+"/") {
					t.Errorf("warning %d = %q: %q, want one about %s", i, w.Summary(), w.Detail(), tc.warned[i])
				}
			}
		})
	}
}
