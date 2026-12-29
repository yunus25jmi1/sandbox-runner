# S3-compatible remote state on OCI Object Storage.
# All backend settings live in the gitignored backend.hcl
# (copy backend.hcl.example). The backend has no locking: run apply from
# exactly one operator at a time.
terraform {
  backend "s3" {}
}
