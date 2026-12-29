# VCN flow log on the private subnet, moved to the flow-log bucket by a
# Service Connector Hub connector.

resource "oci_logging_log_group" "this" {
  compartment_id = var.compartment_ocid
  display_name   = "sandbox-logs"
  description    = "sandbox-runner VCN flow logs"
}

resource "oci_logging_log" "private_flow" {
  display_name       = "sandbox-private-subnet-flow"
  log_group_id       = oci_logging_log_group.this.id
  log_type           = "SERVICE"
  is_enabled         = true
  retention_duration = 30

  configuration {
    compartment_id = var.compartment_ocid

    source {
      category    = "all"
      resource    = oci_core_subnet.private.id
      service     = "flowlogs"
      source_type = "OCISERVICE"
    }
  }
}

resource "oci_sch_service_connector" "flowlogs" {
  compartment_id = var.compartment_ocid
  display_name   = "sandbox-flowlogs-to-object-storage"
  description    = "Move private-subnet VCN flow logs to the flow-log bucket"

  source {
    kind = "logging"

    log_sources {
      compartment_id = var.compartment_ocid
      log_group_id   = oci_logging_log_group.this.id
      log_id         = oci_logging_log.private_flow.id
    }
  }

  target {
    kind               = "objectStorage"
    compartment_id     = var.compartment_ocid
    namespace          = data.oci_objectstorage_namespace.this.namespace
    bucket             = oci_objectstorage_bucket.flowlogs.name
    object_name_prefix = "flowlogs/"
  }
}
