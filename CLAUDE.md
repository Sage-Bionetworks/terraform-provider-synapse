# terraform-provider-synapse

This is a Terraform provider for [Synapse](https://www.synapse.org) (Sage Bionetworks). It is built on the Terraform
Plugin Framework and speaks protocol v6. It also replaces synapseformation; README.md has the
mapping table ("Coming from synapseformation").

Each area has its own CLAUDE.md, next to the code. Read it before changing that area:

- `internal/synapse/CLAUDE.md`: the REST client (paths, retries, errors, ACL locking).
- `internal/provider/CLAUDE.md`: resource and data source shape, schema rules, the fake Synapse, tests.
- `cmd/synapse-import/CLAUDE.md`: the HCL generator, including injection safety.
- `examples/CLAUDE.md`: doc snippets and synapseformation templates, which some tests depend on.
- `modules/CLAUDE.md`: the curator workflow modules.

## Layout

| Path | Contents |
| --- | --- |
| `main.go` | Plugin server for `registry.terraform.io/Sage-Bionetworks/synapse`. Supports `-debug`. |
| `internal/synapse/` | Hand-written Synapse REST client. It knows nothing about Terraform. |
| `internal/provider/` | Provider config, one file per resource or data source, tests, and an in-memory fake Synapse. |
| `cmd/synapse-import/` | CLI that writes a `main.tf` with `import` blocks for an existing project. |
| `examples/` | Snippets that tfplugindocs embeds in `docs/`, plus runnable synapseformation templates. |
| `modules/` | Terraform modules for file-based and record-based curation workflows. |
| `docs/` | **Generated** by tfplugindocs. Never edit it by hand. |
| `tools/` | A separate Go module that pins tfplugindocs. `make generate` runs from here. |

### Which files do I edit?

| Want to... | Edit |
| --- | --- |
| Call a new Synapse endpoint | `internal/synapse/<domain>.go`, plus a test in `internal/synapse/` |
| Add or change a resource | `internal/provider/<name>_resource.go` and `_test.go`, then register it in `provider.go` |
| Make the tests understand a new endpoint | `internal/provider/fake_*_test.go` |
| Add a validator, grant block or converter used by several resources | `internal/provider/helpers.go` |
| Change provider settings (token, endpoints) | `internal/provider/provider.go` |
| Change what appears in `docs/` | The schema's `MarkdownDescription`, or `examples/`; then run `make generate`. Never edit `docs/` itself |
| Import more of an existing project | `cmd/synapse-import/main.go` |
| Add a curator workflow | `modules/<name>/` |

Dependencies point one way:

- `internal/provider` → `internal/synapse`
- `cmd/synapse-import` → `internal/synapse`

`internal/synapse` must never import the framework or `internal/provider`. Every HTTP call goes
through `synapse.Client`; resources never build requests themselves.

There is **no code generation for API models or client methods**. `go generate` (in `tools/tools.go`)
only runs `terraform fmt` on `examples/` and then tfplugindocs.

## Commands

```sh
make check      # before every push: fmt + generate, then build, lint and all tests, like CI
make fmt        # gofmt -s -w -e .
make lint       # the pinned golangci-lint (GOLANGCI_LINT_VERSION); nothing to install
make test       # go test ./... with the fake Synapse; needs the terraform CLI on PATH
make generate   # terraform fmt examples/ + regenerate docs/; commit the result
make testacc    # live tests; staging unless SYNAPSE_STAGING=0
go run ./cmd/synapse-import syn123 > main.tf
```

Live tests create real Synapse objects:

```sh
SYNAPSE_AUTH_TOKEN=... make testacc
TF_ACC=1 SYNAPSE_STAGING=1 go test ./internal/provider/ -run '^TestAcc' -v   # just the live tests
```

- If you run `go test` with `TF_ACC=1` but without `SYNAPSE_STAGING=1`, the tests run against
  **production**.
- Never `export TF_ACC` in your shell. `.claude/settings.json` lets Claude run `go test` without asking,
  on the assumption that `go test` alone touches no real Synapse.

The jobs in CI (`.github/workflows/test.yml`):

- **Build:** `go build ./...`, then golangci-lint, pinned to the same version as `GNUmakefile`.
- **Generate:** fails if `make generate` leaves a diff.
- **Tests:** on Terraform 1.13 and 1.14, runs `go test ./...` with no Synapse token, then the
  `TestAcc*` live tests against staging. The live tests run only when the `SYNAPSE_AUTH_TOKEN` secret
  is available, so fork and Dependabot PRs skip them with a notice.

## Claude Code helpers

- **`/add-resource`** walks through adding a new resource or data source for a Synapse endpoint,
  from the client to docs.
- **`/add-attribute`** walks through adding an attribute to an existing resource.
- **`.claude/settings.json`** lets the local build, lint and test commands run without a permission
  prompt. Live tests, `synapse-import` and `git push` still ask first.

## Rules for all code

1. **Use only the Plugin Framework.** depguard bans `terraform-plugin-sdk/v2`. Test helpers come from
   `terraform-plugin-testing`.
2. **Don't trust IDs.** IDs from config, state or `terraform import` end up in request paths, where a
   `#`, `?`, `/` or `..` sends the request to a different object. This has happened: importing a
   binding as `syn123#` and then destroying it deleted entity `syn123`. So the code checks every ID in three places:
   - schema validators, for each ID-like attribute;
   - `checkImportID`, in each `ImportState`;
   - the client, which builds every path with `reqPath`.

   Keep all three layers.
3. **Retries must never create duplicates.** Only throttling (429) and connection failures (dial errors)
   are retried for every method. POST is never retried on 502/503/504 or a dropped connection, and
   timeouts are never retried. Don't loosen this.
4. **Updates read, modify, then write.** Fetch the current object as a raw map, change only the fields
   the provider manages, and PUT it back. That way fields the provider doesn't model survive.
   (Sending a typed struct used to wipe folder descriptions.)
5. **Don't take access the user didn't hand over.**
   - `synapse_acl` is authoritative: it owns the whole ACL.
   - `synapse_acl_grants` and `synapse_schema_organization` grants manage only the principals they list.
   - Importing a grants resource manages no principals.
   - Destroying a grants resource restores inheritance only if the resource created the local ACL
     *and* the other entries are unchanged.
   - Keep `synapse_acl` working as it does: users' existing state depends on it. New behaviour goes
     in a new resource. That is why `synapse_acl_grants` exists alongside `synapse_acl`.
6. **Protect secrets.**
   - `auth_token` is the only Sensitive attribute.
   - Never put the token in errors or logs, and never send it to a host other than Synapse. Presigned
     upload URLs get no `Authorization` header.
   - Endpoints must be `https`, except on loopback hosts (checked in `provider.go`).
7. **Config beats the environment.** Provider attributes win over environment variables, which win
   over `~/.synapseConfig` for the token and over production for endpoints. A null attribute means
   "fall through"; `staging = false` means production even when `SYNAPSE_STAGING=1` is set.
8. **Follow the Go style the linters enforce.**
   - Code is formatted with `gofmt -s`.
   - Comments are full sentences ending in a period (godot), and they explain *why*.
   - Type assertions use the two-value form (forcetypeassert).
   - Tests use `t.Setenv` and `t.TempDir` (usetesting).
9. **Add no copyright or SPDX headers.** They were removed on purpose.

## What a change must include

### New resource or data source

1. **Client:** methods in `internal/synapse/<domain>.go`, with tests. Add each method that takes an ID
   to the malformed-ID tables in `paths_test.go`.
2. **Resource:** `internal/provider/<name>_resource.go` (or `_data_source.go`), following
   `internal/provider/CLAUDE.md`. Register it in `Resources()` or `DataSources()` in `provider.go`.
3. **ID validation:** every ID-like attribute has a validator and an entry in the `want` map in
   `id_validation_test.go`. That test fails otherwise.
4. **Tests:** fake endpoints in `fake_*_test.go`, plus `<name>_resource_test.go` using
   `resource.UnitTest`.
5. **Examples:**
   - for a resource, `examples/resources/synapse_<name>/resource.tf` and `import.sh`;
   - for a data source, `examples/data-sources/synapse_<name>/data-source.tf`.
6. **Docs:** run `make generate` and commit `docs/`.
7. **Changelog and README:** a `CHANGELOG.md` entry, plus the resource and import-ID tables in
   `README.md`.
8. **synapse-import:** `cmd/synapse-import` only if the resource should be discovered in an existing
   project.

### New attribute on an existing resource

1. **Model and schema:**
   - give it a `MarkdownDescription`;
   - if it holds an ID, give it a validator and add it to `id_validation_test.go`;
   - give a default with Optional, Computed and `Default`.
2. **Client:** add the field to the client struct, or to the mutate callback. A boolean that must
   always be sent can't use `omitempty`.
3. **Fake and tests:** the fake handles the field. Tests cover create, in-place update, drift and
   import.
4. **synapse-import:** if the resource is a team, project, folder or ACL, check whether
   synapse-import has to write the attribute. See `cmd/synapse-import/CLAUDE.md`.
5. **Example, docs and changelog:** update the example, run `make generate`, and add a CHANGELOG entry.

### Changing behaviour

- Prefer in-place updates. Add `RequiresReplace` only when Synapse can't change the field. Replacing a
  folder deletes everything in it; `parent_id` is a move, not a replace.
- Don't rename or remove attributes, or change what an existing resource owns, without a plan for
  users' state.

## Changelog, commits and PRs

- **CHANGELOG.md** uses the HashiCorp provider style: a `## X.Y.Z (Unreleased)` heading, then
  `FEATURES:` and `BUG FIXES:` sections with `* ` bullets. Entries are full sentences that say what
  the user sees:
  - ``* **New resource:** `synapse_x` <what it does>.``
  - ``* `synapse_team`: new `can_public_join` attribute.``
  - Bug fixes say what went wrong and what happens now. Security fixes start with `Security:`.
- **PRs are squash-merged.** Titles are imperative, sentence case, with no prefix or trailing period
  (for example, "Port synapseformation to the Terraform provider").
  - Commit subjects may have a lowercase component prefix, as in `synapse-import: escape HCL literals …`.
  - Bodies, wrapped at about 72 columns, say what failed, what changed, and what the tests prove.
- **Fill in `.github/pull_request_template.md`.** Anything that touches auth, ACLs, endpoints or ID
  validation counts as a "Change to Security Controls".
- **Don't commit scratch files**: the local `synapse-test/` directory, tfstate files, or editor and R
  history (`docs/.Rhistory` is junk).

## Converge as you go

The code works, but some things are done in two ways. An AI or a new contributor copies whichever
version it reads first. Each CLAUDE.md therefore ends with a **Known deviations** list, giving the
canonical form and where the code departs from it.

- **Fix a deviation when you touch that file.** Remove its line from the list in the same PR.
- **Items marked (R)** are pure refactors. Put them in their own commit; don't mix them with a
  behaviour change. The existing tests must pass unchanged.
- **Items marked (B)** change behaviour: stricter validation, new 412s, different output. Each one
  gets its own PR, with tests and a CHANGELOG entry.
- **Don't add new deviations.** New code follows the canonical form, even when the file next to it
  doesn't.

Deviations in the documentation and repo setup:

- (R) The import-ID table in `README.md` leaves out `synapse_acl`.
- (R) `README.md` says Terraform ≥ 1.3. synapse-import emits `import` blocks, which need 1.5, and its
  header suggests `removed` blocks, which need 1.7.
- (B) The only tag is `0.1.0`, but `release.yml` triggers on `v*`. The READMEs pin `?ref=v0.1.0`,
  which doesn't exist. Choose one tag scheme, then fix the tag, the trigger, or both.
- (R) `CODE_OF_CONDUCT.md`, `issue-comment-triage.yml` and `lock.yml` came with the HashiCorp provider
  template. Decide whether to keep them; don't model new files on them.
