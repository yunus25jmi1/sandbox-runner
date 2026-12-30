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

variable "availability_domain" {
  description = "Availability domain for all three VMs. Empty uses the tenancy's first AD; set another AD in tfvars when A1.Flex returns out of host capacity."
  type        = string
  default     = ""
}

variable "ssh_public_key" {
  description = "SSH public key for the sandbox user on the private VMs."
  type        = string
}

variable "operator_cidr" {
  description = "Single operator CIDR allowed to reach the OCI Bastion."
  type        = string

  validation {
    condition     = can(cidrhost(var.operator_cidr, 0)) && !endswith(var.operator_cidr, "/0")
    error_message = "operator_cidr must be a CIDR block narrower than /0, for example 203.0.113.7/32."
  }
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
  description = "Password for the sandbox PostgreSQL role. URL-safe characters only (A-Z, a-z, 0-9, '.', '_', '~', '-'), because it is embedded in DATABASE_URL."
  type        = string
  sensitive   = true

  validation {
    condition     = can(regex("^[A-Za-z0-9._~-]+$", var.db_password))
    error_message = "db_password must contain only URL-safe characters (A-Z, a-z, 0-9, '.', '_', '~', '-') because it is embedded in DATABASE_URL; generate one with: openssl rand -hex 24."
  }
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
  description = "RFC3339 UTC expiry for the release-artifact object PARs. Required: set it to a few hours or days after each deploy; re-applying with a new value regenerates the PARs."
  type        = string

  validation {
    condition     = can(regex("^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$", var.artifact_par_expires))
    error_message = "artifact_par_expires must be an RFC3339 UTC timestamp, for example 2027-01-02T00:00:00Z."
  }
}
