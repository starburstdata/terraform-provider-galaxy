terraform {
  required_providers {
    galaxy = {
      source = "starburstdata/galaxy"
    }
  }
}

provider "galaxy" {
}

data "galaxy_cassandra_catalogs" "all" {}

output "cassandra_catalog_names" {
  value       = [for c in data.galaxy_cassandra_catalogs.all.result : c.name]
  description = "Names of all Cassandra catalogs"
}

output "cassandra_catalogs_count" {
  value       = length(data.galaxy_cassandra_catalogs.all.result)
  description = "Total number of Cassandra catalogs"
}
