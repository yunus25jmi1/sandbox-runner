variable "tenancy_ocid" {
  description = "OCI tenancy OCID."
  type        = string
}

variable "user_ocid" {
  description = "OCI API user OCID (must be allowed to manage IAM and buckets)."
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

variable "state_bucket_name" {
  description = "Object Storage bucket that holds the Terraform state."
  type        = string
  default     = "sandbox-tfstate"
}

variable "logs_bucket_name" {
  description = "Object Storage bucket the app user may use (created in M3-T5)."
  type        = string
  default     = "sandbox-logs"
}

variable "app_user_name" {
  description = "IAM user that uploads and reads job logs."
  type        = string
  default     = "sandbox-runner-app"
}

variable "app_group_name" {
  description = "IAM group for the app user."
  type        = string
  default     = "sandbox-runner-app"
}
