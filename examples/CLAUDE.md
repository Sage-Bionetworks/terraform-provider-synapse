# examples/

This directory holds two kinds of content:

1. **Doc snippets** that tfplugindocs embeds in `docs/`. tfplugindocs fixes their paths:
   - `provider/provider.tf`;
   - `resources/synapse_<type>/resource.tf` and `import.sh`;
   - `data-sources/synapse_<type>/data-source.tf`.
2. **`synapseformation/{example-template,curator-template}/`**: complete, runnable configurations
   translated from synapseformation templates. Each has a README with a YAML-to-Terraform mapping
   table.

After any edit here, run `make generate` (it runs `terraform fmt` and regenerates the docs) and commit
the changes to `docs/`.

## Snippet style

- **No `terraform` or `provider` blocks** in resource snippets. Create dependencies inline, such as a
  project before its folder.
- **Labels are snake_case** (`study`, `raw_data`), and names look like `"Example Study"`.
- **Use references** such as `synapse_folder.raw_data.id`, not hard-coded IDs. When an ID can't be
  avoided, add a comment: `"syn11111111" # e.g. synapse_folder.raw_data.id`.
- **Comment the behaviour that's easy to get wrong**, for example that an ACL is authoritative, or that
  a schema needs a version bump plus `create_before_destroy`.
- **`import.sh` has two lines:** a comment saying what the import ID is, then
  `terraform import <address> <id>`. The address must match the label in `resource.tf`.

## Tests that read these files

Most snippets are only used for docs. The ones below are run by tests, so editing them can break the
tests:

- **`synapseformation/*`** is run by `TestExampleTemplate`, `TestCuratorTemplate` and the live
  `TestAcc*Template` tests.
  - `editMain` replaces exact strings and fails if they are gone: `"Treat AD Data Scientists"`,
    `"Example Study Curators"`, `name = "example.org"`, and `version      = "1.0.0"` (with the
    spacing `terraform fmt` gives it).
  - `exampleConfig` rewrites `"../../../modules/` and `${path.module}`.
- **`resources/synapse_acl_grants/`** is run by `TestACLGrantsResourceWarnsWhenInheritanceNotRestored`.
- **`provider/provider.tf`** is run by `TestProviderExampleStaging`. Keep `staging = var.use_staging`
  with a `null` default. A `false` default once sent everything to production, even with
  `SYNAPSE_STAGING=1`.

After editing these, run:

```sh
go test ./internal/provider/ -run 'Template|ACLGrants|ProviderExample'
```
