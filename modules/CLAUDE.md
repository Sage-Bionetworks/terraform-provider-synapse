# modules/

These are reusable Terraform modules for curator workflows. They are the Terraform versions of the
Synapse Python client's `create_file_based_metadata_task` and `create_record_based_metadata_task`.
`examples/synapseformation/curator-template` uses both, and its tests exercise them.

Each module has five files: `main.tf`, `variables.tf`, `outputs.tf`, `versions.tf` and `README.md`.

**`versions.tf`**

- Use `required_version = ">= 1.3"`, with the comment "Works with Terraform and OpenTofu".
- The provider source is `Sage-Bionetworks/synapse`, with no version constraint.

**`main.tf`**

- Start with a comment naming the synapseformation type and the Python client function it reproduces.
- Name the main resource `this`.
- Make optional parts conditional with `count = var.x ? 1 : 0`.
- Express rules that involve more than one variable as a `precondition`.

**`variables.tf`**

- Give every variable a full-sentence `description` and a `type`. Optional variables default to
  `null`.
- Use `validation` blocks to catch at plan time what would otherwise fail at apply, matching the
  provider's checks:
  - `syn` IDs match `^syn[0-9]+$`, and principal IDs are numeric;
  - names are not empty;
  - values come from allowed lists;
  - lists have no duplicates.

**`outputs.tf`**

- Give every output a description.
- Use `one(x[*].id)` for resources that may not exist.

**`README.md`**

- Sections, in order:
  1. a summary;
  2. a numbered "It creates:" list;
  3. Usage;
  4. an Inputs table;
  5. an Outputs table.
- In Usage, pin the module `source` with `?ref=`.
- The tables are written by hand. Update them whenever `variables.tf` or `outputs.tf` changes.

`make generate` only formats `examples/`, so format the modules yourself:

```sh
terraform fmt -recursive modules/
```
