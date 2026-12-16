# cmd/synapse-import

This tool writes a `main.tf` for an existing Synapse project.

**What it imports:**

- the project and its folders;
- their local ACLs, written as the authoritative `synapse_acl`;
- the teams named in those ACLs.

Each one gets an `import` block and a `resource` block with `lifecycle { prevent_destroy = true }`.
Files, tables, views, schemas and curation tasks are not imported.

**Running it:**

```sh
SYNAPSE_AUTH_TOKEN=... go run ./cmd/synapse-import syn123 > main.tf
```

- The generated config goes to stdout and progress goes to stderr.
- It takes no flags and works against **production only** (`synapse.NewClient`).

## Structure

- `collect` does all the fetching into `importData`.
- `render` makes no network calls, which makes it testable. Keep the two separate.

## Generated HCL must be injection-safe

Names and descriptions come from Synapse, so anyone who can edit the project controls them. A
description such as `${file("~/.synapseConfig")}` used to be evaluated on apply.

- **Write every Synapse string with `SetAttributeValue(cty.StringVal(...))`.** Never use `%q`, `fmt`
  or raw tokens.
- **Build references with `traversal()`.** It panics on anything that isn't an identifier.
- **Pass comment text through `commentSafe`.**
- **Make resource labels with `tfName` and `nameRegistry`.**
- **Every imported resource gets `prevent_destroy`.** Destroying an imported `synapse_acl` resets or
  deletes the real ACL.

## When a resource gains an attribute

This applies to teams, projects, folders and ACLs.

1. Ask: if the generated config leaves the attribute out, does the first `terraform apply` change
   Synapse?
2. If it does, write the attribute in that type's `fill` closure, but only when its value differs
   from what leaving it out would give. See `can_public_join` and the folder `description`.
3. Make sure the struct in `internal/synapse` decodes the field.

**Tests to update:**

- Extend `TestRenderKeepsFolderDescriptionAndPublicTeams`, or add a test like it.
- Update the expected output of `TestRenderSample`.
- For a string attribute, set it in `hostileData` and add it to the `attrs` list in `checkStrings`.

## New resource type

Supporting a new resource type touches all of these:

- **Code:** `importData`, `collect`, and a new `render` section that uses `importedResource`.
- **Header:** the list of destroy consequences.
- **Tests:** `wantPerType` in `TestRenderPreventDestroy`, and the resource and import counts in
  `checkStrings`.
- **Docs:** the import section of `README.md`.

## Tests

Tests are in `package main` and use no network. `FuzzRenderStrings` is seeded from `hostileStrings`;
add new attack strings there.

## Known deviations: fix them when you touch the code

Remove a line once it's fixed. (R) means a pure refactor; (B) means a behaviour change, which gets its
own PR. See "Converge as you go" in the root CLAUDE.md.

- (R) **A test gap.** `hostileData` sets the folder `Description`, but `checkStrings` only checks the
  folder's `name`. As a result, nothing tests that the description is escaped. Fix: check
  `attrs = []string{"name", "description"}` for `synapse_folder`.
- (B) **It always talks to production.** It calls `synapse.NewClient(token)` and ignores
  `SYNAPSE_STAGING`, `SYNAPSE_REPO_ENDPOINT`, `SYNAPSE_FILE_ENDPOINT` and `~/.synapseConfig`.
  Canonical: resolve the token and endpoints the same way the provider does. Move that logic out of
  `provider.go` so both can share it.
