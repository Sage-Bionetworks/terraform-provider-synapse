# Terraform Provider for Synapse.org

A [Terraform](https://www.terraform.io) and [OpenTofu](https://opentofu.org) provider for managing [Synapse.org](https://www.synapse.org) resources as infrastructure as code.

> [!WARNING]
> This provider is a beta version. Resources, attributes and defaults may change at any time, but releases will follow semantic versioning guidelines. Use at your own risk.

> [!CAUTION]
> This provider is written by AI coding agents, within these guardrails:
> - tests that run the Terraform CLI against an in-memory fake of the Synapse API;
> - live tests against Synapse staging;
> - lint and generated-docs checks in CI;
> - validation of every ID before it reaches a request;
> - written rules for how each part of the code must be built (see [Contributing](#contributing)).
>
> Even so, read what `terraform plan` says it will change before you `terraform apply`, and try new configurations against Synapse staging (`staging = true` or `SYNAPSE_STAGING=1`) first.

Synapse is a collaborative data platform for biomedical research, maintained by [Sage Bionetworks](https://sagebionetworks.org). This provider manages Synapse teams, projects, folders, permissions, JSON schemas and metadata curation tasks declaratively. It covers everything [synapseformation](https://github.com/Sage-Bionetworks/synapseformation) manages, on the Terraform engine instead of Pulumi, so it works with the rest of the Terraform and OpenTofu ecosystem (backends, modules, CI tooling).

## Requirements

- [Terraform](https://developer.hashicorp.com/terraform/downloads) >= 1.3, or [OpenTofu](https://opentofu.org/docs/intro/install/)
- [Go](https://golang.org/doc/install) >= 1.25.8 (for development)
- A [Synapse personal access token](https://www.synapse.org/#!PersonalAccessTokens:)

## Authentication

The provider reads a Synapse personal access token from, in order:

1. `auth_token` in the provider block (use a variable, never hardcode it);
2. the `SYNAPSE_AUTH_TOKEN` environment variable (recommended);
3. `authtoken` in the `[authentication]` section of `~/.synapseConfig`, the file the Synapse Python client uses.

```shell
export SYNAPSE_AUTH_TOKEN="your-token-here"
```

```hcl
provider "synapse" {
  auth_token = var.synapse_auth_token
}
```

`allowed_user_ids` makes every plan and apply fail unless the token is one of the listed users'. The provider asks Synapse whose token it has before any other request, and again when a saved plan is applied. Set it when a configuration holds several users' tokens, such as one provider per service account, so a token stored under the wrong account changes nothing:

```hcl
provider "synapse" {
  auth_token       = var.service_account_token
  allowed_user_ids = ["3631461"]
}
```

### Synapse staging

Set `staging = true` in the provider block, or `SYNAPSE_STAGING=1`, to send every request to Synapse staging (`https://staging.synapse.org`) instead of production. Try new configurations against staging first.

Staging is a copy of production, so the same Synapse IDs exist in both. Keep the state of a staging configuration and a production configuration apart (separate directories, workspaces or backends): state made against one does not describe the other.

`repo_endpoint` and `file_endpoint` (or `SYNAPSE_REPO_ENDPOINT` and `SYNAPSE_FILE_ENDPOINT`) override the service URLs. Settings in the provider block beat environment variables, in this order: `repo_endpoint`/`file_endpoint`, then `staging`, then the endpoint variables, then `SYNAPSE_STAGING`, then production. So `staging = false` in the provider block means production even when `SYNAPSE_STAGING=1` is set; leave `staging` unset (null) to let the environment decide. Set both endpoints when you override them, and use `https` (plain `http` is accepted only for `localhost`): the auth token is sent to them.

## Usage

```hcl
terraform {
  required_providers {
    synapse = {
      source = "Sage-Bionetworks/synapse"
    }
  }
}

provider "synapse" {}

resource "synapse_team" "data_scientists" {
  name = "Example Data Scientists"
}

resource "synapse_project" "study" {
  name        = "Example Study"
  description = "Managed by Terraform"

  lifecycle {
    prevent_destroy = true
  }
}

resource "synapse_folder" "raw_data" {
  name      = "Raw Data"
  parent_id = synapse_project.study.id
}

data "synapse_user_profile" "me" {}

# The folder's own sharing settings: exactly these entries. List yourself, or
# you lose access.
resource "synapse_acl" "raw_data" {
  entity_id = synapse_folder.raw_data.id

  resource_access {
    principal_id = data.synapse_user_profile.me.id
    access_type  = ["READ", "DOWNLOAD", "CREATE", "UPDATE", "DELETE", "CHANGE_PERMISSIONS", "CHANGE_SETTINGS", "MODERATE"]
  }

  resource_access {
    principal_id = synapse_team.data_scientists.id
    access_type  = ["READ", "DOWNLOAD"]
  }
}
```

```shell
terraform init    # or: tofu init
terraform plan    # or: tofu plan
terraform apply   # or: tofu apply
```

More examples are in [`examples/`](examples), including Terraform translations of synapseformation's [example](examples/synapseformation/example-template) and [curator](examples/synapseformation/curator-template) templates.

## Resources and data sources

| Resource | Description |
|---|---|
| `synapse_project` | A Synapse project (top-level container). |
| `synapse_folder` | A folder in a project or another folder. Changing `parent_id` moves it. |
| `synapse_team` | A team; its ID is the principal ID to grant access to. |
| `synapse_acl` | The **whole** ACL of a project or folder (authoritative). |
| `synapse_schema_organization` | A JSON schema organization, with grants on its ACL. |
| `synapse_json_schema` | One registered version of a JSON schema. |
| `synapse_schema_binding` | A JSON schema bound to a project, folder or record set. |
| `synapse_record_set` | A record set whose CSV is seeded with a schema's columns. |
| `synapse_schema_entity_view` | An entity view of a folder with one column per schema property. |
| `synapse_curation_task` | A file-based or record-based metadata curation task. |
| `synapse_storage_location` | An external S3 storage location owned by the caller. Synapse cannot delete one, so destroying it only removes it from the state. |
| `synapse_upload_setting` | The storage locations files uploaded into a project or folder go to. |

| Data source | Description |
|---|---|
| `synapse_user_profile` | The account the provider authenticates as; its `id` is your principal ID. |

| Module | Description |
|---|---|
| [`modules/file-based-metadata-task`](modules/file-based-metadata-task) | Binds a schema to a folder, creates a file view of it and a file-based curation task (the curator extension's `create_file_based_metadata_task`). |
| [`modules/record-based-metadata-task`](modules/record-based-metadata-task) | Creates a record set from a schema, binds the schema to it and creates a record-based curation task (`create_record_based_metadata_task`). |

Use the modules from GitHub:

```hcl
module "raw_data_annotation" {
  # Pin a release tag or commit: without ?ref, every `terraform init`
  # takes whatever is on the default branch.
  source = "github.com/Sage-Bionetworks/terraform-provider-synapse//modules/file-based-metadata-task?ref=v0.1.0"
  # ...
}
```

### Permissions: `synapse_acl`

`synapse_acl` owns the entire ACL of a project or folder. Every principal that should have access must be listed, including yourself: include `data.synapse_user_profile.me.id` with full permissions or you lock yourself out.

- On a **project**, it replaces the project's ACL. Folders and files that inherit from the project get the same access.
- On a **folder**, it gives the folder its own sharing settings: exactly the listed entries, with nothing copied from the project. From then on, changes to the project's ACL no longer reach the folder.
- Destroying it makes a folder inherit again, and resets a project's ACL to just you, also for an imported ACL; protect imported ACLs with `lifecycle { prevent_destroy = true }`.

Use at most one `synapse_acl` per entity. Principals are numeric user or team IDs, or `PUBLIC` and `AUTHENTICATED_USERS`.

### JSON schemas

A registered schema version cannot change, so editing `body` without bumping `version` is an error at plan time. Bumping `version` replaces the resource: with `lifecycle { create_before_destroy = true }`, Terraform registers the new version, moves the bindings, views and tasks that reference its `uri` to it, and then deletes the old version.

Read the body with `file("schemas/x.json")` rather than `jsonencode()`: the order of the schema's properties is the column order of views and record sets, and `jsonencode()` sorts keys.

## Coming from synapseformation

synapseformation templates map onto Terraform directly:

| synapseformation | Terraform / OpenTofu |
| --- | --- |
| A template file | A Terraform configuration (a directory of `.tf` files) |
| `resources: <logical_name>: {type: folder, ...}` | `resource "synapse_folder" "<logical_name>" { ... }` |
| `parent: !Ref raw_data` | `parent_id = synapse_folder.raw_data.id` (any attribute, any type) |
| `principal: !Ref data_scientists` | `principal_id = synapse_team.data_scientists.id` |
| `schema: !Ref biospecimen_schema` | `schema_uri = synapse_json_schema.biospecimen_schema.uri` |
| `organization: !Ref example_org` | `organization = synapse_schema_organization.example_org.name` |
| `type: acl` with `grants` | `synapse_acl` with one `resource_access` block per grant, plus one for you as administrator |
| `type: schema_organization`, `json_schema`, `schema_binding` | `synapse_schema_organization`, `synapse_json_schema`, `synapse_schema_binding` |
| `path: schemas/x.json` | `body = file("${path.module}/schemas/x.json")` |
| `type: file_based_metadata_task` | `module "..." { source = ".../modules/file-based-metadata-task" }` |
| `type: record_based_metadata_task` | `module "..." { source = ".../modules/record-based-metadata-task" }` |
| `view_type_mask: FILE` | `view_types = ["FILE"]` |
| `import: syn123` | an `import` block with `to = synapse_project.x` and `id = "syn123"`, or `terraform import` |
| `protect: true` | `lifecycle { prevent_destroy = true }` |
| `--staging`, `SYNAPSEFORMATION_STAGING=1` | `staging = true`, `SYNAPSE_STAGING=1` |
| `synapseformation plan` / `apply` / `destroy` | `terraform plan` / `apply` / `destroy` (or `tofu ...`) |
| `synapseformation refresh` | `terraform apply -refresh-only` |
| `synapseformation output` | `terraform output` |
| `--diff` | shown by default in `terraform plan` |
| `--yes` | `-auto-approve` |
| `--no-refresh` | `-refresh=false` |
| `--stack NAME` | `terraform workspace select NAME`, or a separate state |
| `--backend-url s3://bucket/path` | a `backend "s3"` block with `bucket = "bucket"` and `key = "path"` |

Some differences worth knowing:

- A `!Ref` was limited to certain properties and checked by type; in Terraform any attribute can reference any other, and the provider validates the values (for example that a principal is numeric or `PUBLIC`/`AUTHENTICATED_USERS`).
- synapseformation's `acl` added its grants to the entity's ACL, copying a folder's inherited ACL down first. `synapse_acl` replaces the whole ACL instead, so list yourself as an administrator, as the [example template](examples/synapseformation/example-template/main.tf) does.
- Each synapseformation template was its own Pulumi stack. In Terraform each configuration directory (and workspace) has its own state; put shared state in a [backend](https://developer.hashicorp.com/terraform/language/backend) such as S3.
- The curator components are modules rather than single resources, so their parts (`module.x.synapse_schema_entity_view.this`, and so on) show up individually in plans.

## Importing existing resources

Resources created outside Terraform can be imported, either with an `import` block:

```hcl
import {
  to = synapse_project.study
  id = "syn12345678"
}
```

or on the command line:

```shell
terraform import synapse_project.study syn12345678
```

| Resource | Import ID |
| --- | --- |
| `synapse_project`, `synapse_folder`, `synapse_record_set`, `synapse_schema_entity_view` | Synapse ID, e.g. `syn12345678` |
| `synapse_team` | Team ID, e.g. `3412345` |
| `synapse_acl`, `synapse_schema_binding`, `synapse_upload_setting` | Synapse ID of the entity |
| `synapse_storage_location` | Storage location ID, e.g. `12345` |
| `synapse_schema_organization` | Organization name, e.g. `example.org` |
| `synapse_json_schema` | Versioned schema URI, e.g. `example.org-Biospecimen-1.0.0` |
| `synapse_curation_task` | Task ID, e.g. `1234` |

`synapse-import` generates a configuration, with import blocks, for an existing project's folders, teams and ACLs:

```shell
go run ./cmd/synapse-import syn12345678 > main.tf
```

## Building the provider

```shell
git clone https://github.com/Sage-Bionetworks/terraform-provider-synapse
cd terraform-provider-synapse
go install
```

To use a local build, add a [development override](https://developer.hashicorp.com/terraform/cli/config/config-file#development-overrides-for-provider-developers) to `~/.terraformrc` (OpenTofu reads `~/.tofurc`):

```hcl
provider_installation {
  dev_overrides {
    "Sage-Bionetworks/synapse" = "/path/to/go/bin"
  }
  direct {}
}
```

## Testing

```shell
go test ./...
```

runs the unit tests and the resource tests. The resource tests drive the real Terraform CLI against an in-memory fake of the Synapse REST API, so they need Terraform installed but no Synapse account.

Before pushing, run

```shell
make check
```

which formats the code, regenerates `docs/`, and then builds, lints (with the pinned golangci-lint, so nothing needs installing) and runs the tests, as CI does.

Acceptance tests create real resources in Synapse and need a valid auth token. `make testacc` runs them against Synapse staging unless `SYNAPSE_STAGING=0` is set:

```shell
export SYNAPSE_AUTH_TOKEN="your-token-here"
make testacc
```

Or run a specific test:

```shell
TF_ACC=1 go test ./internal/provider/ -run TestAccProjectResource -v
```

Set `SYNAPSE_STAGING=1` to run them against Synapse staging.

`TestAccStorageLocationAndUploadSetting` also needs `SYNAPSE_TEST_S3_BUCKET`, an S3 bucket that Synapse can read and whose `owner.txt` lists the caller; without it, the test is skipped. Synapse cannot delete a storage location, so the test leaves one in Synapse, and later runs get the same one back. CI reads the bucket from the repository variable of the same name:

```shell
TF_ACC=1 SYNAPSE_TEST_S3_BUCKET=my-test-bucket go test ./internal/provider/ -run TestAccStorageLocationAndUploadSetting -v
```

`TestAccExampleTemplate` and `TestAccCuratorTemplate` apply the two
[synapseformation examples](examples/synapseformation) end to end, including a
schema version bump, check the result through the Synapse API, and destroy
everything they created even when a check fails:

```shell
TF_ACC=1 SYNAPSE_STAGING=1 go test ./internal/provider/ -run 'TestAcc.*Template' -v
```

## Contributing

This provider is built to be extended by asking an AI coding agent. To add a Synapse feature:

1. Clone the repository and open it in [Claude Code](https://claude.com/claude-code).
2. Ask for what you need, for example "add a resource for Synapse wiki pages", or "let `synapse_project` set an alias".
3. Claude reads the `CLAUDE.md` files, which hold the rules for each part of the code, and follows `/add-resource` or `/add-attribute`. Those skills cover the client method, the fake Synapse endpoint, the resource, its tests, the example, the docs and the changelog. Confirm the plan it proposes before it starts writing code.
4. Run `make check`. If you have a Synapse token, also run `make testacc`, which uses staging.
5. Open a pull request and fill in the template. CI runs the same checks again, plus the live tests against staging.

The `CLAUDE.md` files are plain Markdown and work as a guide for people too. If you use a different agent, point it at them.

## Repository layout

```
.
├── main.go                      # plugin entry point
├── internal/
│   ├── synapse/                 # Synapse REST client: one file per domain (project.go, acl.go, schema.go, …)
│   └── provider/                # the Terraform layer
│       ├── provider.go          # provider settings; registers every resource and data source
│       ├── <name>_resource.go   # ONE FILE PER RESOURCE: this is where most changes go
│       ├── <name>_resource_test.go
│       ├── fake_*_test.go       # the in-memory fake Synapse that the tests run against
│       └── helpers.go           # shared validators, grant blocks and converters
├── cmd/synapse-import/          # generates Terraform configuration for an existing project
├── examples/                    # snippets embedded in docs/, plus the synapseformation templates
├── modules/                     # curator workflow modules
├── docs/                        # GENERATED by `make generate`: do not edit
├── tools/                       # pins the docs generator
└── .claude/                     # Claude Code settings and the /add-resource and /add-attribute skills
```

Each directory has a `CLAUDE.md` with the rules for working in it.

## Development

To add a new dependency:

```shell
go get github.com/author/dependency
go mod tidy
```

To regenerate documentation in `docs/` from the schemas and `examples/`:

```shell
make generate
```
