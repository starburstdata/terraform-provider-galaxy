terraform {
  required_providers {
    galaxy = {
      source = "starburstdata/galaxy"
    }
  }
}

provider "galaxy" {
}

data "galaxy_snowflake_catalogs" "all" {}

output "snowflake_catalog_names" {
  value       = [for c in data.galaxy_snowflake_catalogs.all.result : c.name]
  description = "Names of all Snowflake catalogs"
}

output "snowflake_catalogs_count" {
  value       = length(data.galaxy_snowflake_catalogs.all.result)
  description = "Total number of Snowflake catalogs"
}
