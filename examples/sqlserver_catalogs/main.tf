terraform {
  required_providers {
    galaxy = {
      source = "starburstdata/galaxy"
    }
  }
}

provider "galaxy" {
}

data "galaxy_sqlserver_catalogs" "all" {}

output "sqlserver_catalog_names" {
  value       = [for c in data.galaxy_sqlserver_catalogs.all.result : c.name]
  description = "Names of all SQL Server catalogs"
}

output "sqlserver_catalogs_count" {
  value       = length(data.galaxy_sqlserver_catalogs.all.result)
  description = "Total number of SQL Server catalogs"
}
