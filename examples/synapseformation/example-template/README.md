# example-template

A Terraform translation of synapseformation's
[`templates/example_template.yaml`](https://github.com/Sage-Bionetworks/synapseformation/blob/main/templates/example_template.yaml):
a team, a project, a folder tree and grants on the project and one folder.

| YAML | Terraform |
| --- | --- |
| `data_scientists: {type: team}` | `resource "synapse_team" "data_scientists"` |
| `treat_ad_project: {type: project}` | `resource "synapse_project" "treat_ad_project"` |
| `raw_data: {type: folder, properties: {parent: !Ref treat_ad_project}}` | `resource "synapse_folder" "raw_data" { parent_id = synapse_project.treat_ad_project.id }` |
| `project_acl: {type: acl, properties: {resource: …, grants: […]}}` | `resource "synapse_acl" "project_acl"` with one `resource_access` block per grant, plus one for you as administrator |
| `import: syn12345` | an `import { to = …, id = "syn12345" }` block |
| `protect: true` | `lifecycle { prevent_destroy = true }` |

Resources can be listed in any order in both: dependencies come from the
references.

```shell
export SYNAPSE_AUTH_TOKEN=...
terraform init      # or: tofu init
terraform plan      # synapseformation plan
terraform apply     # synapseformation apply
terraform output    # synapseformation output
terraform destroy   # synapseformation destroy
```

Try it against Synapse staging first: `SYNAPSE_STAGING=1 terraform plan`.
