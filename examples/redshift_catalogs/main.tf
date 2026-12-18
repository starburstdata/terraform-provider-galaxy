terraform {
  required_providers {
    galaxy = {
      source = "starburstdata/galaxy"
    }
  }
}

provider "galaxy" {
}

data "galaxy_redshift_catalogs" "all" {}

output "redshift_catalog_names" {
  value       = [for c in data.galaxy_redshift_catalogs.all.result : c.name]
  description = "Names of all Redshift catalogs"
}

output "redshift_catalogs_count" {
  value       = length(data.galaxy_redshift_catalogs.all.result)
  description = "Total number of Redshift catalogs"
}
