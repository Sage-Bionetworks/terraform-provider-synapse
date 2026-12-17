# An ACL is imported by the Synapse ID of the entity that has it. synapse_acl is
# authoritative, so the next apply removes any entry not in the configuration.
#
# Destroying it later does not leave the ACL as it was: a project's ACL is
# reset so that only you are an administrator, and a folder inherits its
# parent's ACL again.
# Add lifecycle { prevent_destroy = true } to an imported synapse_acl.
terraform import synapse_acl.study syn12345678
