---
name: add-attribute
description: Add an attribute to an existing terraform-provider-synapse resource or data source, or change one. It covers the schema, client, fake Synapse, tests, synapse-import, examples, docs and the changelog. Use it when someone wants to expose another Synapse field, such as "let synapse_project set alias", or to change how an existing attribute behaves.
---

# Add or change an attribute

Read `internal/provider/CLAUDE.md` and `internal/synapse/CLAUDE.md` first.

## 1. Decide how the attribute behaves

Answer these questions, then confirm them with the user:

- **What is the Synapse field?** Give its JSON name and type, and check them at
  https://rest-docs.synapse.org. Can Synapse change it in place?
- **How is it set?** Choose one:
  - Required;
  - Optional;
  - Computed;
  - Optional and Computed with a `Default`.

  What should happen when the user removes it from their config: keep the value in Synapse, clear
  it, or reset it to the default?
- **Is it an ID?** If so, it needs a validator, and an entry in `id_validation_test.go`.
- **Do existing users see a diff on their next plan?** That happens when a new default differs from
  what Synapse holds today. If they would, it's a behaviour change: say so in the CHANGELOG.

## 2. Make the change

1. **Model and schema** in `internal/provider/<name>_resource.go`:
   - give it a `MarkdownDescription`;
   - add the plan modifiers it needs;
   - add a validator if it's an ID;
   - use `stringOrNull` for optional strings that Synapse leaves out.
2. **Mapping.** Update the `xToState` / `xToModel` helper, so Create, Read, Update and Import all
   handle the attribute.
3. **Client.**
   - Add the struct field in `internal/synapse/`. Don't use `omitempty` on booleans that must always
     be sent.
   - Write the field in the update's mutate callback. Use `SetEntityField` so an empty value deletes
     the field.
4. **Fake Synapse.** Make the fake store the field and return it.
5. **Tests.** Cover:
   - create with the attribute;
   - an in-place update (`ResourceActionUpdate`, with the same `id`);
   - removing it from the config;
   - drift (`PreConfig` changes the fake);
   - import (`ImportStateVerify`).
6. **synapse-import.** For teams, projects, folders and ACLs, follow "When a resource gains an
   attribute" in `cmd/synapse-import/CLAUDE.md`.
7. **Example, docs and changelog.**
   - Update `examples/resources/synapse_<name>/resource.tf` if the attribute is commonly used.
   - Run `make generate`.
   - Add ``* `synapse_<name>`: new `<attr>` attribute.`` to `CHANGELOG.md`.

If the file you're editing is on a "Known deviations" list, you may fix that deviation in a separate
commit (see "Converge as you go" in the root CLAUDE.md).

## 3. Verify

1. Run `make check`.
2. Tell the user:
   - what a plan shows for existing users after upgrading;
   - whether any change to the attribute forces a replacement.
