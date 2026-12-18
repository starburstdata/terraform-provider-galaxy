terraform {
  required_providers {
    galaxy = {
      source = "starburstdata/galaxy"
    }
  }
}

provider "galaxy" {
}

# List all catalogs (any type) in the Galaxy account.
data "galaxy_catalogs" "all" {}

output "catalog_names" {
  value       = [for c in data.galaxy_catalogs.all.result : c.catalog_name]
  description = "Names of all catalogs"
}

output "catalogs_count" {
  value       = length(data.galaxy_catalogs.all.result)
  description = "Total number of catalogs"
}
