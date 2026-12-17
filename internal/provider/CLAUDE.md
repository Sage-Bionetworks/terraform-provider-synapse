# internal/provider: resources, data sources and their tests

## Shape of a resource file

Each type has one file, `<name>_resource.go` (or `<name>_data_source.go`), and a matching `_test.go`.
`schema_binding_resource.go` is a short, current example to copy. Declare things in this order:

1. **Interface assertions** in one `var ( … )` block: `_ resource.Resource = &XResource{}`,
   `_ resource.ResourceWithImportState = …`, and any `WithValidateConfig`, `WithModifyPlan` or
   `WithConfigValidators` you implement.
2. **Types:**
   - `NewXResource()`;
   - `type XResource struct{ client *synapse.Client }`;
   - `XResourceModel`, with `tfsdk:"snake_case"` tags;
   - any nested models.
3. **Methods**, in order:
   - `Metadata`, setting `req.ProviderTypeName + "_x"`;
   - `Schema`;
   - `Configure`;
   - the plan-time hooks (`ValidateConfig`, `ConfigValidators`, `ModifyPlan`);
   - `Create`, `Read`, `Update`, `Delete`, `ImportState`.
4. **The mapping helper,** `xToState` or `xToModel`. Most files put it at the end;
   `schema_binding_resource.go` and `schema_organization_resource.go` put it just before `Create`.
   Either is fine.

Register the constructor in `Resources()` or `DataSources()` in `provider.go`. Shared code goes in
`helpers.go`.

**Configure** is always `r.client = clientFromProviderData(req.ProviderData, &resp.Diagnostics)`.
`project_resource.go` and `user_profile_data_source.go` write the type assertion out by hand; don't
copy them.

## Models and schema

### Types and docs

- **Use framework types.** IDs are always `types.String`, even numeric ones. Use `types.Int64` and
  `types.Bool`, `types.List` or `types.Set` for collections, and `jsontypes.Normalized` for JSON
  bodies.
- **Give every attribute and block a `MarkdownDescription`.** It becomes `docs/`.
  - Resource descriptions warn about dangerous behaviour with `!>` or `~>` callouts.
  - Plain `Description` is not used.

### Computed fields

| Field | Settings |
| --- | --- |
| `id` | Computed, with `stringplanmodifier.UseStateForUnknown()` |
| `created_on`, `created_by` | Same as `id` |
| `etag`, `modified_on`, `modified_by` | No plan modifier, because they change on every update |

### Optional values and defaults

- Optional strings that Synapse leaves out when empty go through `stringOrNull`, so they stay null.
- Optional descriptions get `stringvalidator.LengthAtLeast(1)`.
- A default is Optional plus Computed plus `Default`, for example `can_public_join = false`.

### Validators

- **Every settable string that holds an ID** or part of a schema URI needs a validator from
  `helpers.go`:
  - `entityIDValidator()`;
  - `numericIDValidator(kind)`;
  - `schemaURIValidator()`;
  - `organizationNameValidator()`;
  - `principalIDValidator{}`.
- `id_validation_test.go` fails if any attribute named `*_id` or `*schema_uri` is missing from its
  `want` map.
- **Grants use `grantBlock()`**, a `SetNestedBlock` that has validators, together with the
  `GrantModel` helpers. Don't write another one; `synapse_acl`'s own `resource_access` block is
  older and is missing those validators.

### Sensitive values and replacement

- **Only the provider's `auth_token` is `Sensitive`.**
- **Use `RequiresReplace` only when Synapse can't change the field in place.**
  - `folder.parent_id` and `record_set.parent_id` move the object; they don't replace it.
  - Custom plan modifiers live in the file of the resource that uses them, for example
    `requiresReplaceIfJSONChanged`, `useStateUnlessSchemaChanged` and `replaceIfKindChanges`.

### Plan-time checks

Checks at plan time belong in `ValidateConfig`, `ConfigValidators` or `ModifyPlan`, and must handle
unknown values. Read blocks as a `types.Set` first, so a `dynamic` block whose `for_each` is unknown
doesn't break validation. Examples:

- `synapse_json_schema`'s `ModifyPlan` rejects a body change that doesn't bump the version.
- `synapse_acl` rejects duplicate principals, such as `PUBLIC` together with `273949`.

## CRUD

### Create, Read, Update, Delete

- **Create and Update** follow the same steps:
  1. `req.Plan.Get`;
  2. call the client;
  3. map the result with `xToState`;
  4. `resp.State.Set`.

  Create, Read, Update and Import all share the same mapping helper.
- **Read:** `if synapse.IsNotFound(err) { resp.State.RemoveResource(ctx); return }`. If the object
  exists but has the wrong `concreteType`, return an error.
- **Update** changes only what the plan changed; the client methods do read-modify-write. Pass the
  etag from state when the client accepts one.
- **Delete** ignores not-found: `if err != nil && !synapse.IsNotFound(err)`.
- **Multi-step Create:** when Create makes several calls, save state as soon as the first object exists.
  A later failure then doesn't orphan it (see `schema_organization_resource.go`).
- **Private state:** facts Terraform must remember but users shouldn't see go in private state. For
  example, `synapse_acl_grants` stores `created_local_acl` there.

### Error messages

- Use `resp.Diagnostics.AddError(summary, err.Error())`.
- In new code, name the object in the summary, for example
  `"Error binding schema "+uri+" to "+entityID`.
- When a config value is the cause, use `AddAttributeError` and say how to fix it. For example, if the
  object already exists, suggest `terraform import`.

### ImportState

1. **Validate first** with `checkImportID(req.ID, importBy, check, &resp.Diagnostics)`. It reports the
   summary `"Invalid import ID"` and makes no client call. `TestImportRejectsMalformedIDs` checks
   this.
2. Then set `id` and the key attributes and let Read fill in the rest. This is the preferred way;
   `ImportStatePassthroughID` also works.
3. Importing a resource that manages grants must manage **no** principals.

## Tests

### The fake Synapse

The fake is the default for tests, in `fake_synapse_test.go`, `fake_schema_test.go` and
`fake_curation_test.go`.

- **Start it with `newFakeSynapse(t)`.** It starts an in-memory Synapse and calls `t.Setenv` for the
  token and both endpoints, so test configs can be just `provider "synapse" {}`. Because of
  `t.Setenv`, tests can't run in parallel.
- **Add routes for new endpoints.** Any request the fake doesn't handle fails the test. Add a route in:
  - `registerCore`;
  - `registerSchema`;
  - `registerCuration`;
  - or a new `fake_<domain>_test.go`, with a state struct and a `register<Domain>` function called
    from `newFakeSynapse`.
- **Behave like Synapse.** Return 404 with `{"reason": …}` (`writeFakeError`), 412 when the etag
  doesn't match, and 409 when a name is taken. A fake that is more forgiving than Synapse hides bugs.
- **Accessors** let tests seed and inspect the fake:
  - `Entity`, `LocalACL`, `SetLocalACL`, `ForbidACLDelete`;
  - `Requests`, `RequestsTo`, `EntitiesOfType`;
  - `RegisterSchema`, `BindSchema`, `Binding`, …

  They lock `f.mu` for you. Lock `fake.mu` yourself if you touch its maps directly.

### Writing a resource test

Use `resource.UnitTest` with `ProtoV6ProviderFactories: testAccProtoV6ProviderFactories`. Cover:

- **Create:** check the fake's state, not only Terraform state.
- **Import:** `ImportState` plus `ImportStateVerify`.
- **In-place update:** `plancheck.ExpectResourceAction(addr, plancheck.ResourceActionUpdate)`, and
  `statecheck.CompareValue(compare.ValuesSame())` on `id`.
- **Drift:** change the fake in `PreConfig`, then expect the next plan to fix it.
- **Validation:** `PlanOnly` plus `ExpectError`.
  - Build the regexp with `errorText`, because the CLI wraps lines.
  - Put the invalid steps **first**, since the final destroy uses the last config.
- **Malformed IDs** never reach the fake; check with `fake.Requests(prefix)`.
- **`CheckDestroy`:** nothing is left behind.

**`terraformRunner`** (`terraform_runner_test.go`) runs the real CLI against an in-process provider.
Use it for what the framework can't express: warnings, modules, and running a real `examples/`
directory.

**Test names:** follow the style of the file you're in. Helpers shared across files are prefixed
`coreTest*`, `schemaTest*` or `curationTest*`.

### Live tests

Only three tests are live: `TestAccProjectResource`, `TestAccExampleTemplate` and
`TestAccCuratorTemplate`. CI runs them against staging.

- **Keep them rare.** Add a live test only for behaviour the fake can't prove.
- **Make global names unique** with `liveRunID()`. CI runs two Terraform versions against staging at
  the same time.
- **Always destroy on cleanup** (`tf.destroyOnCleanup()`).
- **Without a token, they fail rather than skip.** With `TF_ACC` set and no token, `testAccPreCheck`
  and `liveClient` call `t.Fatal`. CI handles this by running them only when the token secret is
  available.
- **Use `make testacc`,** which targets staging. A bare `TF_ACC=1 go test` without
  `SYNAPSE_STAGING=1` runs them against production.

## Provider config (`provider.go`)

- **Token:** the `auth_token` attribute, then `SYNAPSE_AUTH_TOKEN`, then `authtoken` in
  `~/.synapseConfig`.
- **Endpoints**, in order of precedence:
  1. the `repo_endpoint` / `file_endpoint` attributes;
  2. `staging`, when it is not null;
  3. `SYNAPSE_REPO_ENDPOINT` / `SYNAPSE_FILE_ENDPOINT`;
  4. `SYNAPSE_STAGING`;
  5. production.
- **`checkEndpoints`:**
  - requires `https`, except on loopback hosts;
  - requires both endpoints to point at the same Synapse;
  - warns about hosts outside `synapse.org` and `sagebase.org`.
- **New provider attributes:** config wins over the environment, and null means "fall through".

## Known deviations: fix them when you touch the code

Remove a line once it's fixed. (R) means a pure refactor; (B) means a behaviour change, which gets its
own PR with a CHANGELOG entry. See "Converge as you go" in the root CLAUDE.md.

- (R) **Configure** writes the type assertion out by hand in `project_resource.go` and
  `user_profile_data_source.go`. Canonical: `clientFromProviderData`.
- (R) **Interface assertions** are two separate `var _` lines in `project_resource.go`,
  `folder_resource.go` and `team_resource.go`. Canonical: one `var ( … )` block.
- (R) **Error summaries don't name the object** in project, folder, team, record_set,
  schema_entity_view, curation_task, user_profile, and in `acl` except its Delete. For example,
  `"Error creating Synapse project"`. Canonical: add the ID, URI or name. This changes only the
  diagnostic text.
- (R) **Test names use two styles.** The schema and curation family uses `Test<Type>Resource_lower`
  names and `xTestConfig` builders; the rest use CamelCase names and `testXConfig`. Canonical for new
  tests: CamelCase and `testXConfig`. Rename only when you're rewriting a test file anyway.
- (R) **The `staging` attribute's description** (`provider.go`) says `https://staging.synapse.org`.
  That is the web UI; the API endpoints are `repo-staging.prod.sagebase.org` /
  `file-staging.prod.sagebase.org`. Fix it, then run `make generate`.
- (B) **`synapse_acl.resource_access.access_type` has no validators.** Every `grantBlock` has
  `SizeAtLeast(1)` and `^[A-Z_]+$`. Adding them would start rejecting `"read"` or `access_type = []`
  at plan time.
