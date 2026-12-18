terraform {
  required_providers {
    galaxy = {
      source = "starburstdata/galaxy"
    }
  }
}

provider "galaxy" {
  # Credentials are provided via environment variables
}

# List all BigQuery catalogs in the Galaxy account.
data "galaxy_bigquery_catalogs" "all" {}

output "bigquery_catalog_names" {
  value       = [for c in data.galaxy_bigquery_catalogs.all.result : c.name]
  description = "Names of all BigQuery catalogs"
}

output "bigquery_catalogs_count" {
  value       = length(data.galaxy_bigquery_catalogs.all.result)
  description = "Total number of BigQuery catalogs"
}
