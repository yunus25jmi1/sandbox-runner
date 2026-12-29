output "vcn_id" {
  description = "VCN OCID."
  value       = oci_core_vcn.this.id
}

output "public_subnet_id" {
  description = "Public subnet OCID (LB only)."
  value       = oci_core_subnet.public.id
}

output "private_subnet_id" {
  description = "Private subnet OCID (API, workers, DB)."
  value       = oci_core_subnet.private.id
}

output "nsg_ids" {
  description = "NSG OCIDs by role."
  value = {
    lb      = oci_core_network_security_group.lb.id
    api     = oci_core_network_security_group.api.id
    worker  = oci_core_network_security_group.worker.id
    db      = oci_core_network_security_group.db.id
    bastion = oci_core_network_security_group.bastion.id
  }
}

output "bastion_id" {
  description = "OCI Bastion OCID."
  value       = oci_bastion_bastion.this.id
}

output "api_instance_id" {
  description = "API instance OCID."
  value       = oci_core_instance.api.id
}

output "arm1_instance_id" {
  description = "ARM-1 (Postgres + worker) instance OCID."
  value       = oci_core_instance.arm1.id
}

output "arm2_instance_id" {
  description = "ARM-2 (worker) instance OCID."
  value       = oci_core_instance.arm2.id
}

output "api_private_ip" {
  description = "API instance private IP."
  value       = local.api_private_ip
}

output "arm1_private_ip" {
  description = "ARM-1 private IP (PostgreSQL listens here)."
  value       = local.arm1_private_ip
}

output "arm2_private_ip" {
  description = "ARM-2 private IP."
  value       = local.arm2_private_ip
}

output "artifact_par_url_api" {
  description = "Object PAR URL for api-linux-amd64 (capability secret)."
  value       = oci_objectstorage_preauthrequest.artifacts["api-linux-amd64"].access_uri
  sensitive   = true
}

output "artifact_par_url_worker" {
  description = "Object PAR URL for worker-linux-arm64 (capability secret)."
  value       = oci_objectstorage_preauthrequest.artifacts["worker-linux-arm64"].access_uri
  sensitive   = true
}

output "artifact_par_url_migrate" {
  description = "Object PAR URL for migrate-linux-arm64 (capability secret)."
  value       = oci_objectstorage_preauthrequest.artifacts["migrate-linux-arm64"].access_uri
  sensitive   = true
}

output "artifact_par_url_sums" {
  description = "Object PAR URL for SHA256SUMS (capability secret)."
  value       = oci_objectstorage_preauthrequest.artifacts["SHA256SUMS"].access_uri
  sensitive   = true
}

output "lb_public_ip" {
  description = "Public IP address of the flexible load balancer."
  value       = oci_load_balancer_load_balancer.this.ip_address_details[0].ip_address
}

output "lb_url" {
  description = "DNS-shaped HTTPS URL for the LB (nip.io resolves the embedded LB IP)."
  value       = "https://sandbox.${replace(oci_load_balancer_load_balancer.this.ip_address_details[0].ip_address, ".", "-")}.nip.io"
}
