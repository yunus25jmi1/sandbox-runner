# Object Storage buckets. Terraform state bucket is created by bootstrap/;
# this file owns the flow-log bucket (M3-T2) and the logs bucket (M3-T5).

data "oci_objectstorage_namespace" "this" {
  compartment_id = var.compartment_ocid
}

resource "oci_objectstorage_bucket" "flowlogs" {
  compartment_id = var.compartment_ocid
  namespace      = data.oci_objectstorage_namespace.this.namespace
  name           = "sandbox-flowlogs"
  access_type    = "NoPublicAccess"
  storage_tier   = "Standard"
}

resource "oci_objectstorage_bucket" "artifacts" {
  compartment_id = var.compartment_ocid
  namespace      = data.oci_objectstorage_namespace.this.namespace
  name           = "sandbox-artifacts"
  access_type    = "NoPublicAccess"
  storage_tier   = "Standard"
}

resource "oci_objectstorage_bucket" "logs" {
  compartment_id = var.compartment_ocid
  namespace      = data.oci_objectstorage_namespace.this.namespace
  name           = "sandbox-logs"
  access_type    = "NoPublicAccess"
  storage_tier   = "Standard"
}

# 30-day lifecycle rules: job logs under logs/, VCN flow logs under flowlogs/.
resource "oci_objectstorage_object_lifecycle_policy" "logs" {
  namespace = data.oci_objectstorage_namespace.this.namespace
  bucket    = oci_objectstorage_bucket.logs.name

  rules {
    name        = "expire-logs-30d"
    action      = "DELETE"
    time_amount = "30"
    time_unit   = "DAYS"
    is_enabled  = true
    target      = "logs/"
  }
}

resource "oci_objectstorage_object_lifecycle_policy" "flowlogs" {
  namespace = data.oci_objectstorage_namespace.this.namespace
  bucket    = oci_objectstorage_bucket.flowlogs.name

  rules {
    name        = "expire-flowlogs-30d"
    action      = "DELETE"
    time_amount = "30"
    time_unit   = "DAYS"
    is_enabled  = true
    target      = "flowlogs/"
  }
}

locals {
  artifact_objects = toset([
    "api-linux-amd64",
    "worker-linux-arm64",
    "migrate-linux-arm64",
    "SHA256SUMS",
  ])
}

# Object PARs for the release artifacts. deploy.sh reads their URLs from
# Terraform state and writes them to mode-600 dist/pars.env. The operator sets
# artifact_par_expires per deploy; delete dist/pars.env once deployed.
resource "oci_objectstorage_preauthrequest" "artifacts" {
  for_each = local.artifact_objects

  namespace    = data.oci_objectstorage_namespace.this.namespace
  bucket       = oci_objectstorage_bucket.artifacts.name
  object_name  = each.value
  name         = "sandbox-artifact-${each.key}"
  access_type  = "ObjectRead"
  time_expires = var.artifact_par_expires
}
