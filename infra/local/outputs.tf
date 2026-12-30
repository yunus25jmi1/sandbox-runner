output "managed_nodes" {
  description = "SSH targets managed by this configuration."
  value = {
    for name, node in local.nodes : name => "${node.user}@${node.host}"
  }
}

output "postgres_container" {
  description = "PostgreSQL container managed on node-1."
  value       = var.postgres_container
}

output "managed_services" {
  description = "Systemd units enabled per node."
  value = {
    for name, node in local.nodes : name => [for service in node.services : service.name]
  }
}
