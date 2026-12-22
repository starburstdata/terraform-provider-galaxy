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
  name        = "sr${local.test_suffix}"
  description = "E2E schema registry"
  url         = var.TESTING_BYOC_SCHEMA_REGISTRY_URL
  access_key  = var.TESTING_BYOC_SCHEMA_REGISTRY_ACCESS_KEY
  secret_key  = var.TESTING_BYOC_SCHEMA_REGISTRY_SECRET_KEY
}

data "galaxy_schema_registry" "example" {
  schema_registry_id = galaxy_schema_registry.example.schema_registry_id
}

output "schema_registry_id" {
  value = galaxy_schema_registry.example.schema_registry_id
}

output "schema_registry_name" {
  value = data.galaxy_schema_registry.example.name
}
