package provider

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/Sage-Bionetworks/terraform-provider-synapse/internal/synapse"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

func testStorageLocationConfig(args string) string {
	return fmt.Sprintf(`
provider "synapse" {}

resource "synapse_storage_location" "test" {
  %s
}
`, args)
}

// storageTestOnlyCreatesAndReads fails if anything but GET or POST was sent
// for a storage location: Synapse cannot delete one.
func storageTestOnlyCreatesAndReads(fake *fakeSynapse) error {
	for _, r := range fake.Requests("/repo/v1/storageLocation") {
		if !strings.HasPrefix(r, "GET ") && !strings.HasPrefix(r, "POST ") {
			return fmt.Errorf("unexpected storage location request %s", r)
		}
	}
	return nil
}

func TestStorageLocationResource(t *testing.T) {
	fake := newFakeSynapse(t)
	const addr = "synapse_storage_location.test"
	// A location the caller made earlier with the Synapse Python client,
	// with the fields its create_s3_storage_location sends.
	existing := fake.AddStorageLocation(fakeUserID, map[string]interface{}{
		"concreteType": synapse.ExternalS3StorageLocationConcreteType,
		"uploadType":   "S3",
		"bucket":       "my-bucket",
		"baseKey":      "raw",
		"stsEnabled":   false,
	})
	var sts, otherKey, otherBucket int64

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		CheckDestroy: func(*terraform.State) error {
			if n := fake.StorageLocations(); n != 5 {
				return fmt.Errorf("%d storage locations left after destroy, want all 5", n)
			}
			return storageTestOnlyCreatesAndReads(fake)
		},
		Steps: []resource.TestStep{
			// Identical settings get the existing location back. The fake, like
			// Synapse, matches every field, so this also checks that the request
			// sends stsEnabled = false as create_s3_storage_location does.
			{
				Config: testStorageLocationConfig(`bucket = "my-bucket"
  base_key = "raw"`),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "id", strconv.FormatInt(existing, 10)),
					resource.TestCheckResourceAttr(addr, "bucket", "my-bucket"),
					resource.TestCheckResourceAttr(addr, "base_key", "raw"),
					resource.TestCheckResourceAttr(addr, "sts_enabled", "false"),
					resource.TestCheckResourceAttr(addr, "created_by", fakeUserID),
				),
			},
			{
				ResourceName:      addr,
				ImportState:       true,
				ImportStateVerify: true,
			},
			// Every argument change makes a new location.
			{
				Config: testStorageLocationConfig(`bucket = "my-bucket"
  base_key = "raw"
  sts_enabled = true`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr(addr, "sts_enabled", "true"),
					storageTestCaptureID(addr, &sts, existing),
				),
			},
			{
				Config: testStorageLocationConfig(`bucket = "my-bucket"
  base_key = "processed"
  sts_enabled = true`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace)},
				},
				Check: storageTestCaptureID(addr, &otherKey, sts),
			},
			{
				Config: testStorageLocationConfig(`bucket = "other-bucket"
  base_key = "processed"
  sts_enabled = true`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace)},
				},
				Check: storageTestCaptureID(addr, &otherBucket, otherKey),
			},
			// Removing base_key replaces the location too.
			{
				Config: testStorageLocationConfig(`bucket = "other-bucket"
  sts_enabled = true`),
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionReplace)},
				},
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckNoResourceAttr(addr, "base_key"),
					// Replacing deleted nothing in Synapse.
					func(*terraform.State) error { return storageTestOnlyCreatesAndReads(fake) },
				),
			},
		},
	})
}

// storageTestCaptureID stores the location's ID in into and checks that it
// is a new location, not previous.
func storageTestCaptureID(addr string, into *int64, previous int64) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		id, err := coreTestID(s, addr)
		if err != nil {
			return err
		}
		if *into, err = strconv.ParseInt(id, 10, 64); err != nil {
			return err
		}
		if *into == previous {
			return fmt.Errorf("%s kept location %d, want a new one", addr, previous)
		}
		return nil
	}
}

func TestStorageLocationResourceGoneFromSynapse(t *testing.T) {
	fake := newFakeSynapse(t)
	const addr = "synapse_storage_location.test"
	config := testStorageLocationConfig(`bucket = "my-bucket"`)
	var id string

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config, Check: coreTestCaptureID(addr, &id)},
			// A location that reads as 404 is created again.
			{
				PreConfig: func() {
					n, _ := strconv.ParseInt(id, 10, 64)
					fake.ForgetStorageLocation(n)
				},
				Config: config,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PreApply: []plancheck.PlanCheck{plancheck.ExpectResourceAction(addr, plancheck.ResourceActionCreate)},
				},
			},
		},
	})
}

func TestStorageLocationResourceReadByAnotherUser(t *testing.T) {
	fake := newFakeSynapse(t)
	const addr = "synapse_storage_location.test"
	config := testStorageLocationConfig(`bucket = "my-bucket"`)

	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			// The error names the creator from the state.
			{
				PreConfig:   func() { fake.SetStorageCaller("2000") },
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)Only its creator, user 1000, can read\s+storage\s+location.*authenticated\s+as\s+another\s+user`),
			},
			// On import the creator is not known yet.
			{
				Config:        config,
				ResourceName:  addr,
				ImportState:   true,
				ImportStateId: strconv.FormatInt(fake.AddStorageLocation(fakeUserID, map[string]interface{}{"bucket": "b"}), 10),
				ExpectError:   regexp.MustCompile(`(?s)Only its creator can read\s+storage\s+location`),
			},
			{
				PreConfig: func() { fake.SetStorageCaller(fakeUserID) },
				Config:    config,
			},
		},
	})
}

func TestStorageLocationResourceSynapseRejects(t *testing.T) {
	fake := newFakeSynapse(t)
	fake.RejectBucket("not-mine")
	resource.UnitTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      testStorageLocationConfig(`bucket = "not-mine"`),
				ExpectError: regexp.MustCompile(`(?s)Could\s+not\s+find\s+a\s+valid\s+user\s+identifier\s+under\s+key\s+owner\.txt`),
			},
			{
				Config:      testStorageLocationConfig(`bucket = "b"` + "\n" + `base_key = "raw/"`),
				PlanOnly:    true,
				ExpectError: regexp.MustCompile(`(?s)base_key.*must not be empty or start or end with a slash`),
			},
		},
	})
	if posts := fake.RequestsTo("POST", "/repo/v1/storageLocation"); len(posts) != 1 {
		t.Errorf("sent %d POST /storageLocation, want 1 (no retry)", len(posts))
	}
}
