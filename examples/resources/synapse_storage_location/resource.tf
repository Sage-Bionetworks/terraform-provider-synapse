# The bucket's owner.txt, under base_key, must list the caller's user ID, user
# name or email, or a team they are in.
resource "synapse_storage_location" "raw_data" {
  bucket   = "example-study-data"
  base_key = "raw"
}

# STS lets clients get AWS credentials for the location. An STS location must
# be the sole upload location of a folder, set while the folder is empty.
resource "synapse_storage_location" "sts" {
  bucket      = "example-study-data"
  base_key    = "sts"
  sts_enabled = true
}
