# Bootstrap module: local state only.
# Creates the Terraform state bucket, the app IAM user/group, a policy that
# scopes the app user to the logs bucket, and a customer secret key for the
# S3-compatible API. Run once before the root module.

data "oci_objectstorage_namespace" "this" {
  compartment_id = var.compartment_ocid
}

resource "oci_objectstorage_bucket" "tfstate" {
  compartment_id = var.compartment_ocid
  namespace      = data.oci_objectstorage_namespace.this.namespace
  name           = var.state_bucket_name
  access_type    = "NoPublicAccess"
  storage_tier   = "Standard"
  versioning     = "Enabled"
}

resource "oci_identity_group" "app" {
  name        = var.app_group_name
  description = "sandbox-runner app group (logs bucket only)"
}

resource "oci_identity_user" "app" {
  name        = var.app_user_name
  description = "sandbox-runner app user for Object Storage logs"
}

resource "oci_identity_user_group_membership" "app" {
  user_id  = oci_identity_user.app.id
  group_id = oci_identity_group.app.id
}

resource "oci_identity_policy" "app" {
  compartment_id = var.compartment_ocid
  name           = "${var.app_user_name}-logs"
  description    = "sandbox-runner app user: Object Storage on the logs bucket only"

  statements = [
    "Allow group ${oci_identity_group.app.name} to read buckets in tenancy where target.bucket.name = '${var.logs_bucket_name}'",
    "Allow group ${oci_identity_group.app.name} to manage objects in tenancy where target.bucket.name = '${var.logs_bucket_name}'",
  ]
}

resource "oci_identity_customer_secret_key" "app" {
  user_id      = oci_identity_user.app.id
  display_name = "${var.app_user_name}-s3"
}
