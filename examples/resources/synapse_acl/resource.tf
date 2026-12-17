# synapse_acl owns the WHOLE ACL of an entity: any principal not listed loses
# access, including you.
#
# Destroying it resets a project's ACL so that only you are an administrator,
# and makes a folder inherit its parent's ACL again.
data "synapse_user_profile" "me" {}

resource "synapse_project" "study" {
  name = "Example Study"
}

resource "synapse_team" "data_scientists" {
  name = "Example Data Scientists"
}

resource "synapse_acl" "study" {
  entity_id = synapse_project.study.id

  # Keep full administrator access for the account Terraform runs as.
  resource_access {
    principal_id = data.synapse_user_profile.me.id
    access_type  = ["READ", "DOWNLOAD", "CREATE", "UPDATE", "DELETE", "CHANGE_PERMISSIONS", "CHANGE_SETTINGS", "MODERATE"]
  }

  resource_access {
    principal_id = synapse_team.data_scientists.id
    access_type  = ["READ", "DOWNLOAD"]
  }
}
