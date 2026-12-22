variable "TESTING_BYOC_SCHEMA_REGISTRY_URL" {
  description = "Schema Registry URL reachable from Galaxy"
  type        = string
}

variable "TESTING_BYOC_SCHEMA_REGISTRY_ACCESS_KEY" {
  description = "Schema Registry access key"
  type        = string
  sensitive   = true
}

variable "TESTING_BYOC_SCHEMA_REGISTRY_SECRET_KEY" {
  description = "Schema Registry secret key"
  type        = string
  sensitive   = true
}
