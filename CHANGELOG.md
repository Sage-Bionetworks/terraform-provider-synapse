## 0.1.0 (Unreleased)

FEATURES:

* **New resource:** `synapse_acl_grants` grants permissions to specific principals on a project or folder without taking over the rest of its ACL. An inheriting entity's ACL is copied down first, and destroying the resource restores inheritance (synapseformation's `acl` semantics) if the entity's other entries still match the ACL it would inherit; otherwise the local ACL is kept, without the resource's principals, and a warning says why. Principals can be numeric IDs, `PUBLIC` or `AUTHENTICATED_USERS`.
* **New resource:** `synapse_schema_organization` manages a JSON schema organization and grants on its ACL.
* **New resource:** `synapse_json_schema` registers a version of a JSON schema. Changing the body without bumping the version is rejected at plan time.
* **New resource:** `synapse_schema_binding` binds a JSON schema to a project, folder or record set.
* **New resource:** `synapse_record_set` creates a record set whose CSV header comes from a schema's properties, upsert keys first.
* **New resource:** `synapse_schema_entity_view` creates an entity view of a folder with one column per schema property.
* **New resource:** `synapse_curation_task` manages file-based and record-based metadata curation tasks.
* **New resource:** `synapse_storage_location` creates an external S3 storage location owned by the caller. Creating one identical to a location the caller already has, such as one made with the Synapse Python client's `create_s3_storage_location` or the web UI, returns that location and its ID. Every change replaces it, and destroying it only removes it from the state, since Synapse cannot delete a storage location.
* **New resource:** `synapse_upload_setting` sets the storage locations a project or folder uploads to, the first being the default. Changing them updates the upload setting in place, a setting the container already has is taken over, and destroying the resource deletes the setting, including one that predates Terraform.
* **New modules:** `modules/file-based-metadata-task` and `modules/record-based-metadata-task`, the Terraform equivalents of the Synapse Python client's `create_file_based_metadata_task` and `create_record_based_metadata_task`.
* `synapse_team`: new `can_public_join` attribute.
* `synapse_folder`: new `description` attribute.
* Provider: new `staging` attribute (or `SYNAPSE_STAGING=1`) to work against Synapse staging, and `repo_endpoint` / `file_endpoint` overrides. The auth token can also come from `~/.synapseConfig`.
* Provider: throttled and unavailable Synapse responses are retried with backoff.
* Provider: new `allowed_user_ids` attribute. When set, every plan and apply first asks Synapse whose auth token the provider has, and fails before any other request unless it is one of those users', including when a saved plan is applied.
* Examples translating synapseformation's example and curator templates.

BUG FIXES:

* `synapse_team`: updating a team sent `PUT /team/{id}`, which Synapse does not support; it now sends `PUT /team`.
* `synapse_folder`: changing `parent_id` destroyed and recreated the folder, deleting everything in it. The folder is now moved in place.
* `synapse_folder`: an update sent only the fields the provider manages, clearing the rest of the entity (such as its description). Updates now read the folder first and change only the managed fields.
* Security: IDs from configuration or `terraform import` were put into request paths unchecked, so a `#`, `?`, `/` or `..` in one sent the request to another object. Importing `synapse_schema_binding` as `syn123#` succeeded, and destroying it then deleted the entity `syn123`; importing `synapse_json_schema` as `org-Name?-1.0.0` and destroying it deleted every version of the schema. Every attribute and import ID holding an entity ID must now be a Synapse ID such as `syn12345678`, team, principal and curation task IDs must be numeric, and schema URIs must be valid `<organization>-<name>[-<version>]` URIs. The client also refuses to send a request with a malformed ID in its path.
* `synapse_acl`: destroying it took any 403 from deleting the ACL to mean the entity was a project and reset the ACL to only the caller, even on a folder. Projects are now recognised by their type, and a folder whose ACL cannot be deleted fails the destroy with its ACL unchanged.
* Security: provider settings now beat environment variables, and `staging` set in the provider block beats `SYNAPSE_REPO_ENDPOINT` / `SYNAPSE_FILE_ENDPOINT`. The provider example set `staging = var.use_staging` with a default of `false`, which silently overrode `SYNAPSE_STAGING=1` and sent everything to production; its default is now `null`. Endpoints must use `https` (plain `http` only for loopback hosts), overriding just one of the two endpoints is an error, and a host outside Synapse gets a warning.
* Security: `synapse-import` wrote Synapse names and descriptions into the generated configuration without escaping HCL templates, so a description such as `${file(...)}` was evaluated on apply and could read local files, including the auth token. The configuration is now written with `hclwrite`. Every imported resource gets `lifecycle { prevent_destroy = true }`, and folder descriptions and `can_public_join` are written, so the first apply no longer clears or changes them.
