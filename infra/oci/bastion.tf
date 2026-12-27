# OCI Bastion (STANDARD): managed sessions and SSH port-forward to the
# private subnet; no extra VM, no public SSH rule, no public IPs.

resource "oci_bastion_bastion" "this" {
  bastion_type                 = "STANDARD"
  compartment_id               = var.compartment_ocid
  target_subnet_id             = oci_core_subnet.private.id
  client_cidr_block_allow_list = [var.operator_cidr]
  name                         = "sandbox-bastion"
}
