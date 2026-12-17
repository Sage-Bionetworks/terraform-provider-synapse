---
name: add-resource
description: Add a new Terraform resource or data source for a Synapse REST endpoint to terraform-provider-synapse, end to end. It covers the client method, the fake Synapse, the resource, tests, examples, docs and the changelog. Use it when someone wants to support a new Synapse object or endpoint, such as "add a synapse_wiki resource" or "support the evaluation queue API".
---

# Add a resource or data source

The rules are in the CLAUDE.md files. Read them first, because this skill only gives the order of
work:

- `CLAUDE.md` (root)
- `internal/synapse/CLAUDE.md`
- `internal/provider/CLAUDE.md`
- `examples/CLAUDE.md`

## 1. Pin down the API and the Terraform shape

Before you write any code, get answers to these questions. If the user can't answer one, ask them.

- **Endpoints and model.** Which Synapse endpoints create, read, update and delete the object? Look
  them up at https://rest-docs.synapse.org. Note:
  - the request and response models, and the `concreteType`;
  - which fields the server manages;
  - whether there is an etag;
  - whether the API uses an async job or paging.
- **Attributes.** Which attributes are Required, Optional, Computed, or Optional with a default?
  Which ones can Synapse change in place, and which need `RequiresReplace`?
- **IDs.** Which attributes hold IDs, and of what format: `syn` entity, numeric, schema URI, or
  principal? Which ID is used for import?
- **Ownership.** Is the resource *authoritative* (it owns the whole object) or *additive* (it manages
  only what is listed)? For anything ACL-like, read `synapse_acl` (authoritative) and the grants of
  `synapse_schema_organization` (additive) first.
- **Deletion.** What happens to users' data on delete or replace?

Write the answers down as a short plan, and confirm it with the user before going further.

## 2. Client (`internal/synapse/`)

1. **Models and methods.** Add them to the domain's file, or to a new `<domain>.go`.
   - Build every path with `reqPath` and `as*` values.
   - Updates must read, modify, then write.
   - New POSTs must keep the retry rules.
2. **Tests.** Write them with `newTestServer(t)`, and check what was sent with `s.find`.
3. **Malformed IDs.** Add each method that takes an ID to the
   `TestMalformed*NeverReachTheServer` tables in `paths_test.go`.
4. **Run** `go test ./internal/synapse/`.

## 3. Fake Synapse (`internal/provider/fake_*_test.go`)

Add routes that behave like the real endpoints: 404 with `{"reason": …}`, 412 when the etag doesn't
match, and 409 when a name is taken. Add accessors so tests can seed and inspect the state.

## 4. Resource (`internal/provider/<name>_resource.go`)

1. Copy the shape of `schema_binding_resource.go`, then follow `internal/provider/CLAUDE.md`:
   - `clientFromProviderData`;
   - a `MarkdownDescription` on everything;
   - ID validators;
   - `RemoveResource` on 404 in Read;
   - Delete ignores 404;
   - `checkImportID` in ImportState.
2. Register the constructor in `Resources()` or `DataSources()` in `provider.go`.
3. Add every ID-like attribute to the `want` map in `id_validation_test.go`.

## 5. Tests (`internal/provider/<name>_resource_test.go`)

Use `resource.UnitTest` with `newFakeSynapse(t)`. Cover:

- create, checked against the fake;
- import, with `ImportStateVerify`;
- an in-place update, keeping the same `id`;
- drift;
- validation errors (put these steps first);
- malformed IDs never reaching the fake;
- `CheckDestroy`.

Run them:

```sh
go test ./internal/provider/ -run 'Test<Type>' -v
```

Add a live `TestAcc*` test only if the fake can't prove the behaviour. If you add one, ask the user
before running `make testacc`.

## 6. Examples, docs, README, CHANGELOG

1. **Examples:** `examples/resources/synapse_<name>/resource.tf` and `import.sh`. For a data source,
   `examples/data-sources/synapse_<name>/data-source.tf`.
2. **Docs:** run `make generate`.
3. **README:** add a row to the resources table and to the import-ID table in `README.md`.
4. **CHANGELOG:** add ``* **New resource:** `synapse_<name>` <what it does>.`` under `FEATURES:` in
   `CHANGELOG.md`.
5. **synapse-import:** only if the resource should be discovered in existing projects. See
   `cmd/synapse-import/CLAUDE.md`.

## 7. Verify

1. Run `make check`. It must pass, and the changes to `docs/` must be committed.
2. Re-read the diff against the checklist in the root CLAUDE.md, under "New resource or data source".
3. Summarise for the user:
   - what the resource manages;
   - which attributes force a replacement;
   - what a destroy does in Synapse;
   - anything you couldn't prove with the fake.
