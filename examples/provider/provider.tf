terraform {
  required_providers {
    synapse = {
      source = "Sage-Bionetworks/synapse"
    }
  }
}

# The auth token can also come from the SYNAPSE_AUTH_TOKEN environment
# variable, or from authtoken in the [authentication] section of
# ~/.synapseConfig.
provider "synapse" {
  auth_token = var.synapse_auth_token

  # Every plan and apply fails unless the token is one of these users'. Null
  # (the default) accepts any token.
  allowed_user_ids = var.allowed_user_ids

  # use_staging = true works against Synapse staging
  # (https://staging.synapse.org) and false against production, whatever the
  # environment says. Left null (the default), SYNAPSE_REPO_ENDPOINT and
  # SYNAPSE_FILE_ENDPOINT apply, then SYNAPSE_STAGING=1, then production.
  # Staging is a copy of production, so keep the state of staging and
  # production apart.
  staging = var.use_staging
}

variable "synapse_auth_token" {
  description = "Synapse personal access token"
  type        = string
  sensitive   = true
  default     = null
}

variable "allowed_user_ids" {
  description = "The Synapse user IDs whose token the provider accepts. Null accepts any token."
  type        = set(string)
  default     = null
}

variable "use_staging" {
  description = "Use Synapse staging (true) or production (false). Null leaves the choice to the environment, e.g. SYNAPSE_STAGING=1."
  type        = bool
  default     = null
  nullable    = true
}
