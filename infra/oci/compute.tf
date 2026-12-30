# Three private VMs: one AMD micro for the API, two ARM A1.Flex 1 OCPU / 6 GB
# for the workers (ARM-1 also runs PostgreSQL 17). Each has a 50 GB boot
# volume: 150 GB total, under the 200 GB Always Free cap.
# Private IPs are fixed so cloud-init can write peer addresses.

data "oci_identity_availability_domains" "ads" {
  compartment_id = var.compartment_ocid
}

data "oci_core_images" "ubuntu_amd64" {
  compartment_id           = var.compartment_ocid
  operating_system         = "Canonical Ubuntu"
  operating_system_version = "24.04"
  shape                    = "VM.Standard.E2.1.Micro"
  sort_by                  = "TIMECREATED"
  sort_order               = "DESC"
}

data "oci_core_images" "ubuntu_arm64" {
  compartment_id           = var.compartment_ocid
  operating_system         = "Canonical Ubuntu"
  operating_system_version = "24.04"
  shape                    = "VM.Standard.A1.Flex"
  sort_by                  = "TIMECREATED"
  sort_order               = "DESC"
}

locals {
  ad = var.availability_domain != "" ? var.availability_domain : data.oci_identity_availability_domains.ads.availability_domains[0].name

  api_private_ip  = "10.0.2.10"
  arm1_private_ip = "10.0.2.11"
  arm2_private_ip = "10.0.2.12"

  cloud_init_vars = {
    db_password              = var.db_password
    api_key_hash             = var.api_key_hash
    s3_access_key            = var.s3_access_key
    s3_secret_key            = var.s3_secret_key
    object_storage_namespace = data.oci_objectstorage_namespace.this.namespace
    region                   = var.region
    allowed_image_prefixes   = join(",", var.allowed_image_prefixes)
  }
}

resource "oci_core_instance" "api" {
  compartment_id      = var.compartment_ocid
  availability_domain = local.ad
  display_name        = "sandbox-api"
  shape               = "VM.Standard.E2.1.Micro"

  source_details {
    source_type             = "image"
    source_id               = data.oci_core_images.ubuntu_amd64.images[0].id
    boot_volume_size_in_gbs = "50"
  }

  create_vnic_details {
    subnet_id        = oci_core_subnet.private.id
    assign_public_ip = "false"
    private_ip       = local.api_private_ip
    hostname_label   = "sandbox-api"
    nsg_ids          = [oci_core_network_security_group.api.id]
  }

  metadata = {
    ssh_authorized_keys = var.ssh_public_key
    user_data           = base64encode(templatefile("${path.module}/cloud-init/api.yaml", local.cloud_init_vars))
  }
}

resource "oci_core_instance" "arm1" {
  compartment_id      = var.compartment_ocid
  availability_domain = local.ad
  display_name        = "sandbox-arm1"
  shape               = "VM.Standard.A1.Flex"

  shape_config {
    ocpus         = 1
    memory_in_gbs = 6
  }

  source_details {
    source_type             = "image"
    source_id               = data.oci_core_images.ubuntu_arm64.images[0].id
    boot_volume_size_in_gbs = "50"
  }

  create_vnic_details {
    subnet_id        = oci_core_subnet.private.id
    assign_public_ip = "false"
    private_ip       = local.arm1_private_ip
    hostname_label   = "sandbox-arm1"
    nsg_ids = [
      oci_core_network_security_group.worker.id,
      oci_core_network_security_group.db.id,
    ]
  }

  metadata = {
    ssh_authorized_keys = var.ssh_public_key
    user_data           = base64encode(templatefile("${path.module}/cloud-init/postgres-worker1.yaml", local.cloud_init_vars))
  }
}

resource "oci_core_instance" "arm2" {
  compartment_id      = var.compartment_ocid
  availability_domain = local.ad
  display_name        = "sandbox-arm2"
  shape               = "VM.Standard.A1.Flex"

  shape_config {
    ocpus         = 1
    memory_in_gbs = 6
  }

  source_details {
    source_type             = "image"
    source_id               = data.oci_core_images.ubuntu_arm64.images[0].id
    boot_volume_size_in_gbs = "50"
  }

  create_vnic_details {
    subnet_id        = oci_core_subnet.private.id
    assign_public_ip = "false"
    private_ip       = local.arm2_private_ip
    hostname_label   = "sandbox-arm2"
    nsg_ids          = [oci_core_network_security_group.worker.id]
  }

  metadata = {
    ssh_authorized_keys = var.ssh_public_key
    user_data           = base64encode(templatefile("${path.module}/cloud-init/worker2.yaml", local.cloud_init_vars))
  }
}
