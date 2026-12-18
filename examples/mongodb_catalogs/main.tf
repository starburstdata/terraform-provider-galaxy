terraform {
  required_providers {
    galaxy = {
      source = "starburstdata/galaxy"
    }
  }
}

provider "galaxy" {
}

data "galaxy_mongodb_catalogs" "all" {}

output "mongodb_catalog_names" {
  value       = [for c in data.galaxy_mongodb_catalogs.all.result : c.name]
  description = "Names of all MongoDB catalogs"
}

output "mongodb_catalogs_count" {
  value       = length(data.galaxy_mongodb_catalogs.all.result)
  description = "Total number of MongoDB catalogs"
}
