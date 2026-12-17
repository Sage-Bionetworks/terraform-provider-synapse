package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Sage-Bionetworks/terraform-provider-synapse/internal/synapse"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// exampleConfig reads one of the synapseformation template translations and
// rewrites its relative paths to absolute ones, since the test framework runs
// Terraform in a temporary directory.
func exampleConfig(t *testing.T, name string, replace ...string) string {
	t.Helper()
	// The examples name the provider by its registry source; tell the test
	// framework to serve the provider under test at that address.
	t.Setenv("TF_ACC_PROVIDER_NAMESPACE", "sage-bionetworks")
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(repo, "examples", "synapseformation", name)
	b, err := os.ReadFile(filepath.Join(dir, "main.tf"))
	if err != nil {
		t.Fatal(err)
	}
	config := strings.NewReplacer(
		`"../../../modules/`, `"`+filepath.Join(repo, "modules")+`/`,
		`${path.module}`, dir,
	).Replace(string(b))
	for i := 0; i+1 < len(replace); i += 2 {
		if !strings.Contains(config, replace[i]) {
			t.Fatalf("example %s does not contain %q", name, replace[i])
		}
		config = strings.ReplaceAll(config, replace[i], replace[i+1])
	}
	return config
}

func stateAttr(s *terraform.State, address, attr string) (string, error) {
	for _, m := range s.Modules {
		if r, ok := m.Resources[address]; ok {
			return r.Primary.Attributes[attr], nil
		}
	}
	return "", fmt.Errorf("%s not in state", address)
}

// TestExampleTemplate applies the translation of synapseformation's
// example_template.yaml and checks that a second plan is empty.
func TestExampleTemplate(t *testing.T) {
	f := newFakeSynapse(t)
	config := exampleConfig(t, "example-template")

	// Provider factories are set per step: only then does the test framework
	// run `terraform init` with the step's configuration, which installs the
	// modules it uses.
	resource.UnitTest(t, resource.TestCase{
		Steps: []resource.TestStep{
			{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Config:                   config,
				Check: func(s *terraform.State) error {
					if n := len(f.EntitiesOfType(synapse.FolderConcreteType)); n != 4 {
						return fmt.Errorf("created %d folders, want 4", n)
					}
					mri, err := stateAttr(s, "synapse_folder.mri", "id")
					if err != nil {
						return err
					}
					acl := f.LocalACL(mri)
					if acl == nil {
						return fmt.Errorf("the MRI folder has no local ACL")
					}
					// The folder's ACL holds exactly the listed entries,
					// with nothing copied from the project.
					if len(acl.ResourceAccess) != 2 {
						return fmt.Errorf("MRI ACL = %+v, want only you and the team", acl.ResourceAccess)
					}
					return nil
				},
			},
			{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Config: config, PlanOnly: true},
		},
	})
}

// TestCuratorTemplate applies the translation of synapseformation's
// curator_template.yaml, which uses both metadata task modules, then bumps
// the schema version as synapseformation users would.
//
// The test framework runs `terraform init` before it writes each step's
// configuration, so it never installs modules. This test therefore serves the
// provider itself and runs the Terraform CLI on a copy of the example and the
// modules, as a user would.
func TestCuratorTemplate(t *testing.T) {
	f := newFakeSynapse(t)
	tf := newTerraformRunner(t, "examples/synapseformation/curator-template", "modules")
	example := tf.dir

	tf.run("init", "-input=false")
	tf.run("apply", "-input=false", "-auto-approve")

	rawData := tf.id("synapse_folder.raw_data")
	recordSet := tf.output("biospecimen_record_set_id")
	oldView := tf.output("raw_data_view_id")
	if f.Binding(rawData) == nil || f.Binding(recordSet) == nil {
		t.Fatalf("schema not bound: folder %v, record set %v", f.Binding(rawData), f.Binding(recordSet))
	}
	if views := f.EntitiesOfType(synapse.EntityViewConcreteType); len(views) != 1 || views[0] != oldView {
		t.Fatalf("views = %v, want [%s]", views, oldView)
	}
	tf.expectNoChanges()

	// Publish a changed schema: a new property needs a new version.
	schemaPath := filepath.Join(example, "schemas", "biospecimen.json")
	body, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	newBody := strings.Replace(string(body), `"properties": {`, `"properties": {
    "collectionSite": {"type": "string"},`, 1)
	if newBody == string(body) {
		t.Fatal("could not add a property to the example schema")
	}
	tf.write(schemaPath, newBody)
	tf.editMain(`version      = "1.0.0"`, `version      = "1.0.1"`)
	tf.run("apply", "-input=false", "-auto-approve")

	for _, id := range []string{rawData, recordSet} {
		info, _ := f.Binding(id)["jsonSchemaVersionInfo"].(map[string]interface{})
		if got := fieldString(info, "$id"); got != "example.org-Biospecimen-1.0.1" {
			t.Errorf("%s is bound to %q, want version 1.0.1", id, got)
		}
	}
	if f.SchemaBody("example.org-Biospecimen-1.0.0") != nil {
		t.Error("the old schema version was not deleted")
	}
	// The view's columns come from the schema, so it is rebuilt; the record
	// set's rows belong to the curators, so it is kept.
	if views := f.EntitiesOfType(synapse.EntityViewConcreteType); len(views) != 1 || views[0] == oldView {
		t.Errorf("views = %v, want one new view replacing %s", views, oldView)
	}
	if got := tf.output("biospecimen_record_set_id"); got != recordSet {
		t.Errorf("record set %s was replaced by %s", recordSet, got)
	}
	tf.expectNoChanges()

	tf.run("destroy", "-input=false", "-auto-approve")
	for _, ct := range []string{synapse.ProjectConcreteType, synapse.FolderConcreteType, synapse.EntityViewConcreteType, synapse.RecordSetConcreteType} {
		if left := f.EntitiesOfType(ct); len(left) != 0 {
			t.Errorf("destroy left %s entities %v", ct, left)
		}
	}
}
