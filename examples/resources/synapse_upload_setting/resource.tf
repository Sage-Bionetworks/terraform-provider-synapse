resource "synapse_project" "study" {
  name = "Example Study"
}

resource "synapse_storage_location" "raw_data" {
  bucket   = "example-study-data"
  base_key = "raw"
}

# Files uploaded into the project go to the bucket.
resource "synapse_upload_setting" "study" {
  entity_id = synapse_project.study.id
  locations = [synapse_storage_location.raw_data.id]
}

resource "synapse_folder" "sequencing" {
  name      = "Sequencing"
  parent_id = synapse_project.study.id
}

resource "synapse_storage_location" "sts" {
  bucket      = "example-study-data"
  base_key    = "sequencing"
  sts_enabled = true
}

# A folder can have its own upload setting. An STS location must be its only
# location, set while the folder is empty.
resource "synapse_upload_setting" "sequencing" {
  entity_id = synapse_folder.sequencing.id
  locations = [synapse_storage_location.sts.id]
}
