# Five NSGs with the exact flows the topology needs. OCI Bastion is a managed
# service, not a VNIC in nsg-bastion: its session private endpoint lives in the
# target subnet (10.0.2.0/24), so SSH ingress on API, workers, and DB allows
# the private subnet CIDR, not the nsg-bastion NSG.

resource "oci_core_network_security_group" "lb" {
  compartment_id = var.compartment_ocid
  vcn_id         = oci_core_vcn.this.id
  display_name   = "nsg-lb"
}

resource "oci_core_network_security_group" "api" {
  compartment_id = var.compartment_ocid
  vcn_id         = oci_core_vcn.this.id
  display_name   = "nsg-api"
}

resource "oci_core_network_security_group" "worker" {
  compartment_id = var.compartment_ocid
  vcn_id         = oci_core_vcn.this.id
  display_name   = "nsg-worker"
}

resource "oci_core_network_security_group" "db" {
  compartment_id = var.compartment_ocid
  vcn_id         = oci_core_vcn.this.id
  display_name   = "nsg-db"
}

resource "oci_core_network_security_group" "bastion" {
  compartment_id = var.compartment_ocid
  vcn_id         = oci_core_vcn.this.id
  display_name   = "nsg-bastion"
}

locals {
  services_cidr = data.oci_core_services.all.services[0].cidr_block

  nsg_rules = {
    # nsg-lb: public HTTP/HTTPS in, port 8080 to the API.
    lb_in_80 = {
      nsg  = oci_core_network_security_group.lb.id, direction = "INGRESS", port = 80
      peer = "0.0.0.0/0", peer_type = "CIDR_BLOCK", description = "public HTTP"
    }
    lb_in_443 = {
      nsg  = oci_core_network_security_group.lb.id, direction = "INGRESS", port = 443
      peer = "0.0.0.0/0", peer_type = "CIDR_BLOCK", description = "public HTTPS"
    }
    lb_out_8080 = {
      nsg  = oci_core_network_security_group.lb.id, direction = "EGRESS", port = 8080
      peer = oci_core_network_security_group.api.id, peer_type = "NETWORK_SECURITY_GROUP", description = "to API"
    }

    # nsg-api: LB 8080, bastion 22, DB 5432, Object Storage 443, internet 80/443 via NAT.
    api_in_8080 = {
      nsg  = oci_core_network_security_group.api.id, direction = "INGRESS", port = 8080
      peer = oci_core_network_security_group.lb.id, peer_type = "NETWORK_SECURITY_GROUP", description = "from LB"
    }
    api_in_22 = {
      nsg  = oci_core_network_security_group.api.id, direction = "INGRESS", port = 22
      peer = oci_core_subnet.private.cidr_block, peer_type = "CIDR_BLOCK", description = "from OCI Bastion private endpoint in private subnet"
    }
    api_out_5432 = {
      nsg  = oci_core_network_security_group.api.id, direction = "EGRESS", port = 5432
      peer = oci_core_network_security_group.db.id, peer_type = "NETWORK_SECURITY_GROUP", description = "to DB"
    }
    api_out_443_services = {
      nsg  = oci_core_network_security_group.api.id, direction = "EGRESS", port = 443
      peer = local.services_cidr, peer_type = "SERVICE_CIDR_BLOCK", description = "to OCI Services (Object Storage)"
    }
    api_out_443_internet = {
      nsg  = oci_core_network_security_group.api.id, direction = "EGRESS", port = 443
      peer = "0.0.0.0/0", peer_type = "CIDR_BLOCK", description = "to internet via NAT (apt HTTPS, gVisor download)"
    }
    api_out_80_internet = {
      nsg  = oci_core_network_security_group.api.id, direction = "EGRESS", port = 80
      peer = "0.0.0.0/0", peer_type = "CIDR_BLOCK", description = "to internet via NAT (Ubuntu package mirror over HTTP)"
    }

    # nsg-worker: bastion 22, DB 5432, Object Storage 443, internet 80/443 via NAT.
    worker_in_22 = {
      nsg  = oci_core_network_security_group.worker.id, direction = "INGRESS", port = 22
      peer = oci_core_subnet.private.cidr_block, peer_type = "CIDR_BLOCK", description = "from OCI Bastion private endpoint in private subnet"
    }
    worker_out_5432 = {
      nsg  = oci_core_network_security_group.worker.id, direction = "EGRESS", port = 5432
      peer = oci_core_network_security_group.db.id, peer_type = "NETWORK_SECURITY_GROUP", description = "to DB"
    }
    worker_out_443_services = {
      nsg  = oci_core_network_security_group.worker.id, direction = "EGRESS", port = 443
      peer = local.services_cidr, peer_type = "SERVICE_CIDR_BLOCK", description = "to OCI Services (Object Storage)"
    }
    worker_out_443_internet = {
      nsg  = oci_core_network_security_group.worker.id, direction = "EGRESS", port = 443
      peer = "0.0.0.0/0", peer_type = "CIDR_BLOCK", description = "to internet via NAT (apt-get, docker pull)"
    }
    worker_out_80_internet = {
      nsg  = oci_core_network_security_group.worker.id, direction = "EGRESS", port = 80
      peer = "0.0.0.0/0", peer_type = "CIDR_BLOCK", description = "to internet via NAT (Ubuntu package mirror over HTTP)"
    }

    # nsg-db: 5432 from API and workers, 22 from bastion, no egress.
    db_in_5432_api = {
      nsg  = oci_core_network_security_group.db.id, direction = "INGRESS", port = 5432
      peer = oci_core_network_security_group.api.id, peer_type = "NETWORK_SECURITY_GROUP", description = "Postgres from API"
    }
    db_in_5432_worker = {
      nsg  = oci_core_network_security_group.db.id, direction = "INGRESS", port = 5432
      peer = oci_core_network_security_group.worker.id, peer_type = "NETWORK_SECURITY_GROUP", description = "Postgres from workers"
    }
    db_in_22 = {
      nsg  = oci_core_network_security_group.db.id, direction = "INGRESS", port = 22
      peer = oci_core_subnet.private.cidr_block, peer_type = "CIDR_BLOCK", description = "from OCI Bastion private endpoint in private subnet"
    }

    # nsg-bastion: operator 22 in, 22 to API, workers, and DB.
    bastion_in_22 = {
      nsg  = oci_core_network_security_group.bastion.id, direction = "INGRESS", port = 22
      peer = var.operator_cidr, peer_type = "CIDR_BLOCK", description = "operator SSH"
    }
    bastion_out_22_api = {
      nsg  = oci_core_network_security_group.bastion.id, direction = "EGRESS", port = 22
      peer = oci_core_network_security_group.api.id, peer_type = "NETWORK_SECURITY_GROUP", description = "SSH to API"
    }
    bastion_out_22_worker = {
      nsg  = oci_core_network_security_group.bastion.id, direction = "EGRESS", port = 22
      peer = oci_core_network_security_group.worker.id, peer_type = "NETWORK_SECURITY_GROUP", description = "SSH to workers"
    }
    bastion_out_22_db = {
      nsg  = oci_core_network_security_group.bastion.id, direction = "EGRESS", port = 22
      peer = oci_core_network_security_group.db.id, peer_type = "NETWORK_SECURITY_GROUP", description = "SSH to DB"
    }
  }
}

resource "oci_core_network_security_group_security_rule" "rules" {
  for_each = local.nsg_rules

  network_security_group_id = each.value.nsg
  direction                 = each.value.direction
  protocol                  = "6"
  description               = each.value.description

  source           = each.value.direction == "INGRESS" ? each.value.peer : null
  source_type      = each.value.direction == "INGRESS" ? each.value.peer_type : null
  destination      = each.value.direction == "EGRESS" ? each.value.peer : null
  destination_type = each.value.direction == "EGRESS" ? each.value.peer_type : null

  tcp_options {
    destination_port_range {
      min = each.value.port
      max = each.value.port
    }
  }
}
