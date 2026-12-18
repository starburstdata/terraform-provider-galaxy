terraform {
  required_providers {
    galaxy = {
      source = "starburstdata/galaxy"
    }
  }
}

provider "galaxy" {
}

data "galaxy_mysql_catalogs" "all" {}

output "mysql_catalog_names" {
  value       = [for c in data.galaxy_mysql_catalogs.all.result : c.name]
  description = "Names of all MySQL catalogs"
}

output "mysql_catalogs_count" {
  value       = length(data.galaxy_mysql_catalogs.all.result)
  description = "Total number of MySQL catalogs"
}
