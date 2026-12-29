output "object_storage_namespace" {
  description = "Tenancy Object Storage namespace (for backend.hcl and S3_ENDPOINT)."
  value       = data.oci_objectstorage_namespace.this.namespace
}

output "state_bucket_name" {
  description = "Bucket that holds the Terraform state."
  value       = oci_objectstorage_bucket.tfstate.name
}

output "app_user_id" {
  description = "OCID of the app IAM user."
  value       = oci_identity_user.app.id
}

output "app_customer_secret_key_id" {
  description = "Access key ID for the S3-compatible API (S3_ACCESS_KEY)."
  value       = oci_identity_customer_secret_key.app.id
}

output "app_customer_secret_key" {
  description = "Customer secret key for the S3-compatible API (S3_SECRET_KEY). Never print in CI."
  value       = oci_identity_customer_secret_key.app.key
  sensitive   = true
}
