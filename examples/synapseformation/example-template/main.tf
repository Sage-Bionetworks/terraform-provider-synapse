# Terraform translation of synapseformation's templates/example_template.yaml.
# Each YAML resource becomes a Terraform resource with the same logical name,
# and each `!Ref <name>` becomes a reference such as synapse_folder.<name>.id.

terraform {
  required_providers {
    synapse = {
      source = "Sage-Bionetworks/synapse"
    }
  }
}

provider "synapse" {
  # staging = true   # synapseformation --staging
}

# data_scientists: { type: team }
resource "synapse_team" "data_scientists" {
  name        = "Treat AD Data Scientists"
  description = "Group of scientists analyzing Treat-AD data"
}

# treat_ad_project: { type: project }
resource "synapse_project" "treat_ad_project" {
  name        = "Treat AD Longitudinal Study"
  description = "Synapse project for Treat-AD longitudinal cohort"

  # protect: true  ->  refuse to delete this resource
  # lifecycle {
  #   prevent_destroy = true
  # }
}

# import: syn12345  ->  adopt an existing project instead of creating one
# import {
#   to = synapse_project.treat_ad_project
#   id = "syn12345"
# }

# raw_data: { type: folder, parent: !Ref treat_ad_project }
resource "synapse_folder" "raw_data" {
  name      = "Raw Data"
  parent_id = synapse_project.treat_ad_project.id
}

# imaging: { type: folder, parent: !Ref raw_data }
resource "synapse_folder" "imaging" {
  name      = "Imaging"
  parent_id = synapse_folder.raw_data.id
}

# mri: { type: folder, parent: !Ref imaging }
resource "synapse_folder" "mri" {
  name      = "MRI"
  parent_id = synapse_folder.imaging.id
}

# pet: { type: folder, parent: !Ref imaging }
resource "synapse_folder" "pet" {
  name      = "PET"
  parent_id = synapse_folder.imaging.id
}

# synapse_acl owns the whole ACL of an entity, so each one lists you as an
# administrator: synapseformation's acl only added the listed grants.
data "synapse_user_profile" "me" {}

locals {
  administrator = ["READ", "DOWNLOAD", "CREATE", "UPDATE", "DELETE", "CHANGE_PERMISSIONS", "CHANGE_SETTINGS", "MODERATE"]
}

# project_acl: { type: acl, resource: !Ref treat_ad_project }
resource "synapse_acl" "project_acl" {
  entity_id = synapse_project.treat_ad_project.id

  resource_access {
    principal_id = data.synapse_user_profile.me.id
    access_type  = local.administrator
  }

  resource_access {
    principal_id = synapse_team.data_scientists.id
    access_type  = ["READ", "DOWNLOAD", "CREATE"]
  }
}

# mri_folder_acl: { type: acl, resource: !Ref mri }
# The MRI folder gets its own sharing settings: exactly these entries, with
# nothing copied from the project. Later changes to the project's ACL no
# longer reach it. Destroying this resource makes the folder inherit the
# project's ACL again.
resource "synapse_acl" "mri_folder_acl" {
  entity_id = synapse_folder.mri.id

  resource_access {
    principal_id = data.synapse_user_profile.me.id
    access_type  = local.administrator
  }

  resource_access {
    principal_id = synapse_team.data_scientists.id
    access_type  = ["READ", "DOWNLOAD"]
  }
}

# synapseformation output  ->  terraform output
output "ids" {
  value = {
    data_scientists  = synapse_team.data_scientists.id
    treat_ad_project = synapse_project.treat_ad_project.id
    raw_data         = synapse_folder.raw_data.id
    imaging          = synapse_folder.imaging.id
    mri              = synapse_folder.mri.id
    pet              = synapse_folder.pet.id
  }
}
