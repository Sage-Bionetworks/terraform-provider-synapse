# internal/synapse: the Synapse REST client

This is a hand-written client for the Synapse repo and file services. It has no Terraform imports and
no generated code. The provider and `cmd/synapse-import` both use it.

## Files

- **`client.go`** holds:
  - `Client`, `Options` and `NewClientWithOptions`;
  - the `request` / `do` / `doFile` core;
  - retries, locks and error types;
  - `FlexString`.
- **`paths.go`** holds `reqPath` and the ID validators. Every request path is built here.
- **One file per domain:** `project.go`, `folder.go`, `entity.go`, `entity_children.go`, `team.go`,
  `acl.go`, `grants.go`, `schema.go`, `columns.go`, `curation.go`, `upload.go`, `user_profile.go`.
  New code goes in its domain's file, or in a new `<domain>.go`.
- **No HTTP:** `config.go` (`~/.synapseConfig`), `jsonobject.go`, and the grant maths in `grants.go`.
- Files that cover several domains are divided by `// ── Section ───` comments.

## Making a request

- Use `c.do(ctx, method, path, body, out)` for the repo service and `c.doFile` for the file service.
  Use `c.request` when you need the status code (`runAsyncJob` does).
- **Build every path with `reqPath`**, for example
  `reqPath("/entity/{id}/acl", asEntityID(id))`.
  - Template segments contain letters only; placeholders look like `{name}`.
  - Each value comes from `asEntityID`, `asNumericID(kind, id)`, `asSchemaURI`, or `asSegment`.
    `asSegment` is for opaque tokens Synapse hands out; it is the only one that escapes.
  - Add queries with `.withQuery(url.Values)`.
  - `do` takes an `apiPath`, never a string. Don't build paths with `fmt.Sprintf` or by joining
    strings.
- **Check IDs that aren't in the first request.** If a method's first request doesn't carry the ID,
  validate the ID before sending anything. `ResetACLToCurrentUser` is an example: it starts with
  `/userProfile`.
- IDs inside JSON bodies are not checked here. The provider's schema validators cover those.
- **Test malformed IDs.** Add every new method that takes an ID to the
  `TestMalformed*NeverReachTheServer` tables in `paths_test.go`.

## Models

- **JSON tags** use Synapse's camelCase names.
- **`omitempty`:**
  - Server-managed fields use it: `id`, `etag`, `createdOn`, `modifiedOn`, `createdBy` and
    `modifiedBy`.
  - Required fields must not use it: `name`, `concreteType`, and the folder's `parentId`.
  - Booleans that must always be sent must not use it either. `canPublicJoin` is one;
    `TestCreateTeamSendsCanPublicJoin` checks it.
- **Field types:**
  - Use plain values, not pointers, unless the field is a whole optional object.
  - Timestamps are `string`.
  - IDs that Synapse may send as either a number or a string are `FlexString`.
- **Concrete types** are package constants, defined in `entity.go`, `curation.go` and `columns.go`.
  Decide what kind of entity something is from its `concreteType`, never from how Synapse answers. A
  403 was once mistaken for "this is a project".
- **Data Synapse needs back unchanged** (for example, default view columns) stays as
  `map[string]interface{}` or `json.RawMessage`, not a lossy struct.
- **Key order in JSON schemas matters**, because property order sets column order. Use the
  `OrderedObject` helpers in `jsonobject.go`.
- **Return values:** methods return `(*T, error)`; deletes return `error`. The package uses
  `interface{}`, not `any`.

## Updates

- **Read, modify, then write the raw JSON.** Use
  `UpdateEntity(ctx, id, mutate func(map[string]interface{}))`, or follow the same pattern as
  `UpdateProject`, `UpdateFolder`, `UpdateTeam` and `UpdateCurationTask`.
  - Never PUT a typed struct: fields the struct doesn't model would be cleared.
  - `SetEntityField` deletes a key when the value is empty.
- **Optimistic concurrency.** `UpdateProject` and `UpdateFolder` take the etag from Terraform state,
  so a stale state gets a 412. Use the same approach for new types whose etag is kept in state.
- **Teams update with `PUT /team`**, not `/team/{id}`.

## ACLs and locks

- Any read-modify-write of an ACL holds a lock:
  - `defer c.lock("entity-acl:"+id)()` for entities;
  - `"org-acl:"+id` for schema organizations.
- Locks only work within one process, and they are not re-entrant. Never call another locking method
  while you hold the same key.
- Write an ACL with the etag from a GET made just before it.
- `ApplyGrants` keeps the entries of principals the caller doesn't manage.
- `RemoveEntityGrants` restores inheritance only when every other entry still matches what the entity
  would inherit.
- `RemoveACL` resets a **project** to the caller as sole admin, and deletes the local ACL of anything
  else.

## Errors

- **Error types:** a status of 400 or above returns `*APIError`. A 404 returns `*NotFoundError` and a
  403 returns `*ForbiddenError`; test for them with `IsNotFound` and `IsForbidden`.
  - `IsStatus` only matches `*APIError`, so it can't detect a 403 or 404.
- **A validation failure must never look like not-found.** Resources treat not-found as "already
  gone" and would quietly drop the object from state. `paths_test.go` checks this.
- **Message style:** wrap with `%w`, in lowercase, with no final period, for example
  `fmt.Errorf("registering schema %s: %w", uri, err)`.
- **No logging.** The package logs nothing. Never include the token in an error.

## Retries and timeouts

`retryable` and `retryableError` in `client.go` decide what is retried:

| Failure | Retried for |
| --- | --- |
| 429 | Every method. Synapse didn't process the request. |
| Dial error | Every method. Nothing was sent. |
| 502, 503, 504, or a dropped connection | Every method **except POST**. The server may already have done the work. |
| Timeout | Never. Each attempt could take minutes. |

- The POST rule applies to every POST you add, including ones that only read, such as
  `/entity/children`.
- **Backoff:** 5 retries by default, starting at 1s and doubling. `MaxRetries: 0` means the default;
  a negative value disables retries.
- **Timeouts:** the HTTP timeout is 5 minutes, and the async-job cap is 30 minutes.

## Recurring patterns

- **Async jobs:** `runAsyncJob(ctx, path, request, out)` POSTs `path/start`, then polls
  `path/get/{token}`.
- **Paging:** loop until `nextPageToken` comes back empty. See `GetFolderChildren` and
  `ListCurationTasks`.
- **Uploads:** `UploadFile` does a single-part upload of up to 5 MiB through the file service. Its
  `putPart` PUTs to the presigned URL **without** the Synapse token.

## Tests

- **Style:** tests are white-box (`package synapse`) and use only the standard library: no testify,
  no `t.Parallel`.
- **Harness:** `newTestServer(t)` in `client_test.go`.
  - `s.handle` registers a handler with a Go 1.22 method pattern, such as
    `"GET /repo/v1/entity/{id}"`.
  - `s.client()` returns a client with 1ms retry and poll delays.
  - `s.find(method, prefix)` and `s.count()` show what was actually sent.
  - `reply` and `decodeBody` help write handlers.
- **Table tests:** failures read `t.Errorf("Func(%q) = %v, want %v", ...)`.
- **Names describe the behaviour,** for example `TestPostNotRetriedOnGatewayError`. When the reason
  isn't obvious, add a comment above the test saying why.

## Known deviations: fix them when you touch the code

Remove a line once it's fixed. (R) means a pure refactor; (B) means a behaviour change, which gets its
own PR. See "Converge as you go" in the root CLAUDE.md.

- (R) **Duplicate requests.**
  - `GetProject` (`project.go`) and `GetFolder` (`folder.go`) make the same `GET /entity/{id}` as
    `GetEntity`.
  - `DeleteProject` and `DeleteFolder` make the same request as `DeleteEntity`.
  - `HasLocalACL` (`acl.go`) and `GetBenefactor` (`grants.go`) make the same request.

  Canonical: keep the typed wrappers, but as one-line calls to the generic function.
- (R) **`UpdateProject` and `UpdateFolder` repeat `UpdateEntity`.** Their only difference is that
  they override the etag. Canonical: give `UpdateEntity` an etag parameter and build both on it.
- (B) **Etag handling differs.** `UpdateProject` and `UpdateFolder` send the etag from state, so a
  stale state gets a 412. `UpdateTeam`, `UpdateEntity` (record sets, entity views) and
  `UpdateCurationTask` reuse the etag they just fetched, so they never detect concurrent edits.
  Canonical: send the etag from state. Users may see new 412s after drift.
- (R) **`NotFoundError.ID` holds the request path**, not an ID (set in `apiError`). Rename the field
  to `Path`.
- (R) **`IsStatus` only matches `*APIError`,** so `IsStatus(err, 404)` is always false. Only tests
  call it. Either make it also match `NotFoundError` and `ForbiddenError`, or delete it.
- (R) **`SetEntityField` isn't only for entities.** It is also used on team maps and in
  `curation_task_resource.go`. Rename it to describe what it does: set the field, or delete it when
  the value is empty.
- (R) **Only tests use these:** `GetColumnModel`, `IsForbidden` and `Client.RepoEndpoint()`. Delete
  them, or add a comment saying why they're kept. (`NewClient` and `GetFolderChildren` are used, by
  `cmd/synapse-import`.)
