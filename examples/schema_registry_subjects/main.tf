terraform {
  required_providers {
    galaxy = {
      source = "starburstdata/galaxy"
    }
  }
}

provider "galaxy" {}

locals {
  test_suffix = var.test_suffix != "" ? var.test_suffix : substr(replace(uuid(), "[^0-9]", ""), 0, 6)
}

variable "test_suffix" {
  description = "Suffix to append to resource names for testing"
  type        = string
  default     = ""
}

resource "galaxy_schema_registry" "example" {
  name       = "srsub${local.test_suffix}"
  url        = var.TESTING_BYOC_SCHEMA_REGISTRY_URL
  access_key = var.TESTING_BYOC_SCHEMA_REGISTRY_ACCESS_KEY
  secret_key = var.TESTING_BYOC_SCHEMA_REGISTRY_SECRET_KEY
}

data "galaxy_schema_registry_subjects" "example" {
  schema_registry_id = galaxy_schema_registry.example.schema_registry_id
}

output "schema_registry_subjects_count" {
  value = length(data.galaxy_schema_registry_subjects.example.result)
}
