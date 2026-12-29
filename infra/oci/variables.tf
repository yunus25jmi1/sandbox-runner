variable "tenancy_ocid" {
  description = "OCI tenancy OCID."
  type        = string
}

variable "user_ocid" {
  description = "OCI API user OCID."
  type        = string
}

variable "fingerprint" {
  description = "API key fingerprint for the OCI API user."
  type        = string
}

variable "private_key_path" {
  description = "Path to the OCI API private key PEM."
  type        = string
}

variable "region" {
  description = "OCI home region, for example eu-frankfurt-1."
  type        = string
}

variable "compartment_ocid" {
  description = "Compartment OCID that holds the sandbox-runner resources."
  type        = string
}

variable "ssh_public_key" {
  description = "SSH public key for the sandbox user on the private VMs."
  type        = string
}

variable "operator_cidr" {
  description = "Single operator CIDR allowed to reach the OCI Bastion."
  type        = string
}

variable "allowed_image_prefixes" {
  description = "Image repository prefixes accepted by the API (whole path segments)."
  type        = list(string)
  default     = ["alpine"]
}

variable "cert_pem" {
  description = "Operator-supplied TLS certificate PEM for the load balancer."
  type        = string
  sensitive   = true
}

variable "cert_key_pem" {
  description = "Operator-supplied TLS private key PEM for the load balancer."
  type        = string
  sensitive   = true
}

variable "db_password" {
  description = "Password for the sandbox PostgreSQL role."
  type        = string
  sensitive   = true
}

variable "api_key_hash" {
  description = "SHA-256 hex hash of the operator API key, seeded on ARM-1."
  type        = string
  sensitive   = true
}

variable "s3_access_key" {
  description = "Object Storage S3-compatible access key (customer secret key ID)."
  type        = string
  sensitive   = true
}

variable "s3_secret_key" {
  description = "Object Storage S3-compatible secret key."
  type        = string
  sensitive   = true
}

variable "artifact_par_expires" {
  description = "RFC3339 expiry for the release-artifact object PARs. Fixed so plans show zero drift; must stay in the future before deploy."
  type        = string
  default     = "2027-12-31T23:59:59Z"
}
