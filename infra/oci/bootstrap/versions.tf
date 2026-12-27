terraform {
  required_version = ">= 1.9"

  required_providers {
    oci = {
      source  = "hashicorp/oci"
      version = "9.15.0"
    }
  }
}
