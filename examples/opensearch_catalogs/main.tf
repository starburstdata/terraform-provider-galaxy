terraform {
  required_providers {
    galaxy = {
      source = "starburstdata/galaxy"
    }
  }
}

provider "galaxy" {
}

data "galaxy_opensearch_catalogs" "all" {}

output "opensearch_catalog_names" {
  value       = [for c in data.galaxy_opensearch_catalogs.all.result : c.name]
  description = "Names of all OpenSearch catalogs"
}

output "opensearch_catalogs_count" {
  value       = length(data.galaxy_opensearch_catalogs.all.result)
  description = "Total number of OpenSearch catalogs"
}
