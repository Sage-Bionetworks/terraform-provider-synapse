# An upload setting is imported by the Synapse ID of its project or folder.
#
# Destroying it later deletes the setting, even though Terraform did not
# create it: a project then uploads to Synapse's default storage, and a folder
# to its parent's upload destination. Add lifecycle { prevent_destroy = true }
# to an imported synapse_upload_setting, or to one that takes over a setting
# the container already had.
terraform import synapse_upload_setting.study syn12345678
