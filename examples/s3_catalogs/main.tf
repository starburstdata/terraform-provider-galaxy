terraform {
  required_providers {
    galaxy = {
      source = "starburstdata/galaxy"
    }
  }
}

provider "galaxy" {
}

data "galaxy_s3_catalogs" "all" {}

output "s3_catalog_names" {
  value       = [for c in data.galaxy_s3_catalogs.all.result : c.name]
  description = "Names of all S3 catalogs"
}

output "s3_catalogs_count" {
  value       = length(data.galaxy_s3_catalogs.all.result)
  description = "Total number of S3 catalogs"
}
