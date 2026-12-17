package provider

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Sage-Bionetworks/terraform-provider-synapse/internal/synapse"
)

// The tests in this file apply the synapseformation examples to a real
// Synapse, check the result through its API and destroy everything they
// made, even when a check fails. They run only with TF_ACC=1. Set
// SYNAPSE_STAGING=1 to use staging instead of production.
//
// Team, project and schema organization names are global in Synapse, so each
// run gives them a unique suffix.

// liveClient returns a client for the Synapse the provider will use, from the
// same environment variables, or skips the test unless TF_ACC is set.
func liveClient(t *testing.T) *synapse.Client {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("set TF_ACC=1 to run against a real Synapse")
	}
	token := os.Getenv("SYNAPSE_AUTH_TOKEN")
	if token == "" {
		token, _ = synapse.TokenFromConfigFile(synapse.DefaultConfigFile())
	}
	if token == "" {
		t.Fatal("no Synapse auth token: set SYNAPSE_AUTH_TOKEN or add one to ~/.synapseConfig")
	}
	repo, file := synapse.ProductionRepoEndpoint, synapse.ProductionFileEndpoint
	if envBool("SYNAPSE_STAGING") {
		repo, file = synapse.StagingRepoEndpoint, synapse.StagingFileEndpoint
	}
	return synapse.NewClientWithOptions(synapse.Options{
		AuthToken:    token,
		RepoEndpoint: firstSet(os.Getenv("SYNAPSE_REPO_ENDPOINT"), repo),
		FileEndpoint: firstSet(os.Getenv("SYNAPSE_FILE_ENDPOINT"), file),
	})
}

// liveRunID returns a suffix that makes this run's global names unique. CI
// runs the live tests in parallel jobs, so the time alone is not enough.
func liveRunID() string {
	return time.Now().UTC().Format("20060102150405") + fmt.Sprintf("%04d", rand.IntN(10000))
}

// accessOf returns the sorted permissions of a principal in an ACL.
func accessOf(acl *synapse.ACL, principalID string) []string {
	if acl == nil {
		return nil
	}
	for _, ra := range acl.ResourceAccess {
		if strconv.FormatInt(ra.PrincipalID, 10) == principalID {
			access := slices.Clone(ra.AccessType)
			slices.Sort(access)
			return access
		}
	}
	return nil
}

func expectAccess(t *testing.T, what string, acl *synapse.ACL, principalID string, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := accessOf(acl, principalID); !slices.Equal(got, want) {
		t.Errorf("%s: principal %s has %v, want %v", what, principalID, got, want)
	}
}

func expectGone(t *testing.T, what string, err error) {
	t.Helper()
	if !synapse.IsNotFound(err) {
		t.Errorf("%s still exists after destroy (err = %v)", what, err)
	}
}

func TestAccExampleTemplate(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	run := liveRunID()

	tf := newTerraformRunner(t, "examples/synapseformation/example-template")
	tf.editMain(`"Treat AD Data Scientists"`, `"Treat AD Data Scientists `+run+`"`)
	tf.editMain(`"Treat AD Longitudinal Study"`, `"Treat AD Longitudinal Study `+run+`"`)
	tf.destroyOnCleanup()

	tf.run("init", "-input=false")
	tf.run("apply", "-input=false", "-auto-approve")

	me, err := c.GetMyProfile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	team := tf.id("synapse_team.data_scientists")
	project := tf.id("synapse_project.treat_ad_project")
	mri := tf.id("synapse_folder.mri")
	pet := tf.id("synapse_folder.pet")
	t.Logf("project %s, team %s, MRI folder %s", project, team, mri)

	admin := []string{"CHANGE_PERMISSIONS", "CHANGE_SETTINGS", "CREATE", "DELETE", "DOWNLOAD", "MODERATE", "READ", "UPDATE"}
	acl, err := c.GetACL(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	expectAccess(t, "project ACL", acl, team, "READ", "DOWNLOAD", "CREATE")
	expectAccess(t, "project ACL", acl, me.OwnerID, admin...)

	// The MRI folder got its own ACL with exactly the listed entries. PET
	// still inherits from the project.
	if local, err := c.HasLocalACL(ctx, mri); err != nil || !local {
		t.Fatalf("the MRI folder has no local ACL (err = %v)", err)
	}
	acl, err = c.GetACL(ctx, mri)
	if err != nil {
		t.Fatal(err)
	}
	if len(acl.ResourceAccess) != 2 {
		t.Errorf("MRI ACL = %+v, want only you and the team", acl.ResourceAccess)
	}
	expectAccess(t, "MRI ACL", acl, team, "READ", "DOWNLOAD")
	expectAccess(t, "MRI ACL", acl, me.OwnerID, admin...)
	if local, err := c.HasLocalACL(ctx, pet); err != nil || local {
		t.Errorf("PET has a local ACL = %v (%v), want it to inherit", local, err)
	}
	tf.expectNoChanges()

	// Destroying the folder's ACL makes it inherit the project's again.
	tf.run("destroy", "-input=false", "-auto-approve", "-target=synapse_acl.mri_folder_acl")
	if local, err := c.HasLocalACL(ctx, mri); err != nil || local {
		t.Errorf("after destroying its ACL, MRI has a local ACL = %v (%v), want it to inherit", local, err)
	}

	tf.run("destroy", "-input=false", "-auto-approve")
	_, err = c.GetEntity(ctx, project)
	expectGone(t, "project "+project, err)
	_, err = c.GetTeam(ctx, team)
	expectGone(t, "team "+team, err)
}

func TestAccCuratorTemplate(t *testing.T) {
	c := liveClient(t)
	ctx := context.Background()
	run := liveRunID()
	org := "tfprovider.run" + run

	tf := newTerraformRunner(t, "examples/synapseformation/curator-template", "modules")
	tf.editMain(`"Example Study Curators"`, `"Example Study Curators `+run+`"`)
	tf.editMain(`"Example Curation Study"`, `"Example Curation Study `+run+`"`)
	tf.editMain(`name = "example.org"`, `name = "`+org+`"`)
	tf.destroyOnCleanup()

	tf.run("init", "-input=false")
	tf.run("apply", "-input=false", "-auto-approve")

	project := tf.id("synapse_project.study_project")
	team := tf.id("synapse_team.curators")
	rawData := tf.id("synapse_folder.raw_data")
	recordSet := tf.output("biospecimen_record_set_id")
	oldView := tf.output("raw_data_view_id")
	t.Logf("project %s, organization %s, view %s, record set %s", project, org, oldView, recordSet)

	v1 := org + "-Biospecimen-1.0.0"
	for _, id := range []string{rawData, recordSet} {
		b, err := c.GetJSONSchemaBinding(ctx, id)
		if err != nil {
			t.Fatalf("binding of %s: %v", id, err)
		}
		if b.JSONSchemaVersionInfo.ID != v1 {
			t.Errorf("%s is bound to %q, want %q", id, b.JSONSchemaVersionInfo.ID, v1)
		}
	}

	o, err := c.GetOrganization(ctx, org)
	if err != nil {
		t.Fatal(err)
	}
	acl, err := c.GetOrganizationACL(ctx, string(o.ID))
	if err != nil {
		t.Fatal(err)
	}
	expectAccess(t, "organization ACL", acl, team, "CREATE", "READ")

	// The view leads with name and id, then the requested column order.
	cols, err := c.GetEntityColumnNames(ctx, oldView)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"name", "id", "specimenID", "individualID"}; len(cols) < len(want) || !slices.Equal(cols[:len(want)], want) {
		t.Errorf("view columns = %v, want them to start with %v", cols, want)
	}
	for _, col := range []string{"tissue", "assay"} {
		if !slices.Contains(cols, col) {
			t.Errorf("view columns = %v, missing schema property %s", cols, col)
		}
	}

	tasks, err := c.ListCurationTasks(ctx, project)
	if err != nil {
		t.Fatal(err)
	}
	var types []string
	for _, task := range tasks {
		types = append(types, task.DataType)
		if string(task.AssigneePrincipalID) != team {
			t.Errorf("task %s is assigned to %s, want the team %s", task.DataType, task.AssigneePrincipalID, team)
		}
	}
	slices.Sort(types)
	if want := []string{"BiospecimenRecords", "RawDataFiles"}; !slices.Equal(types, want) {
		t.Errorf("curation tasks = %v, want %v", types, want)
	}
	tf.expectNoChanges()

	// Publish a changed schema: a new property needs a new version.
	schemaPath := filepath.Join(tf.dir, "schemas", "biospecimen.json")
	body, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	newBody := strings.Replace(string(body), `"properties": {`, `"properties": {
    "collectionSite": {"type": "string"},`, 1)
	tf.write(schemaPath, newBody)
	tf.editMain(`version      = "1.0.0"`, `version      = "1.0.1"`)
	tf.run("apply", "-input=false", "-auto-approve")

	v2 := org + "-Biospecimen-1.0.1"
	for _, id := range []string{rawData, recordSet} {
		b, err := c.GetJSONSchemaBinding(ctx, id)
		if err != nil {
			t.Fatalf("binding of %s: %v", id, err)
		}
		if b.JSONSchemaVersionInfo.ID != v2 {
			t.Errorf("%s is bound to %q, want %q", id, b.JSONSchemaVersionInfo.ID, v2)
		}
	}
	_, err = c.GetJSONSchemaBody(ctx, v1)
	expectGone(t, "schema "+v1, err)
	newView := tf.output("raw_data_view_id")
	if newView == oldView {
		t.Errorf("view %s was kept, want it rebuilt with the new schema's columns", oldView)
	}
	if cols, err := c.GetEntityColumnNames(ctx, newView); err != nil || !slices.Contains(cols, "collectionSite") {
		t.Errorf("new view columns = %v (%v), want collectionSite among them", cols, err)
	}
	_, err = c.GetEntity(ctx, oldView)
	expectGone(t, "old view "+oldView, err)
	if got := tf.output("biospecimen_record_set_id"); got != recordSet {
		t.Errorf("record set %s was replaced by %s", recordSet, got)
	}
	tf.expectNoChanges()

	tf.run("destroy", "-input=false", "-auto-approve")
	_, err = c.GetEntity(ctx, project)
	expectGone(t, "project "+project, err)
	_, err = c.GetTeam(ctx, team)
	expectGone(t, "team "+team, err)
	_, err = c.GetOrganization(ctx, org)
	expectGone(t, "organization "+org, err)
}
