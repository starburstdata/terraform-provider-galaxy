terraform {
  required_providers {
    galaxy = {
      source = "starburstdata/galaxy"
    }
  }
}

provider "galaxy" {
}

data "galaxy_postgresql_catalogs" "all" {}

output "postgresql_catalog_names" {
  value       = [for c in data.galaxy_postgresql_catalogs.all.result : c.name]
  description = "Names of all PostgreSQL catalogs"
}

output "postgresql_catalogs_count" {
  value       = length(data.galaxy_postgresql_catalogs.all.result)
  description = "Total number of PostgreSQL catalogs"
}
