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
  name       = "srls${local.test_suffix}"
  url        = var.TESTING_BYOC_SCHEMA_REGISTRY_URL
  access_key = var.TESTING_BYOC_SCHEMA_REGISTRY_ACCESS_KEY
  secret_key = var.TESTING_BYOC_SCHEMA_REGISTRY_SECRET_KEY
}

data "galaxy_schema_registries" "all" {
  depends_on = [galaxy_schema_registry.example]
}

output "schema_registries_count" {
  value = length(data.galaxy_schema_registries.all.result)
}
