variable "ssh_private_key_path" {
  description = "Path to the SSH private key used to reach both nodes and to sudo on them."
  type        = string
  default     = "~/.ssh/id_ed25519"
}

variable "sudo_password" {
  description = "Password for the SSH user's sudo on both nodes. Supply via TF_VAR_sudo_password or a gitignored tfvars file."
  type        = string
  sensitive   = true
}

variable "node_1_host" {
  description = "SSH host/IP of node-1 (PostgreSQL, API, worker)."
  type        = string
  default     = "192.168.1.16"
}

variable "node_1_host_key" {
  description = "Expected SSH host public key for node-1 in known_hosts format. Collect with `ssh-keyscan -t rsa,ecdsa,ed25519 <host> | awk '{print $2, $3}'` and pin the key Terraform negotiates (preference order: rsa-sha2-512/rsa-sha2-256/ssh-rsa, then ecdsa-sha2-nistp256/384/521, then ssh-ed25519). Used to verify the host and reject MITM connections."
  type        = string

  validation {
    condition     = can(regex("^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)) [A-Za-z0-9+/=]+$", trimspace(var.node_1_host_key)))
    error_message = "node_1_host_key must be a public host key in known_hosts format starting with ssh-ed25519, ssh-rsa, or ecdsa-sha2-*."
  }
}

variable "node_1_user" {
  description = "SSH user for node-1."
  type        = string
  default     = "yunus"
}

variable "node_2_host" {
  description = "SSH host/IP of node-2 (worker only)."
  type        = string
  default     = "192.168.1.18"
}

variable "node_2_host_key" {
  description = "Expected SSH host public key for node-2 in known_hosts format. Collect with `ssh-keyscan -t rsa,ecdsa,ed25519 <host> | awk '{print $2, $3}'` and pin the key Terraform negotiates (preference order: rsa-sha2-512/rsa-sha2-256/ssh-rsa, then ecdsa-sha2-nistp256/384/521, then ssh-ed25519). Used to verify the host and reject MITM connections."
  type        = string

  validation {
    condition     = can(regex("^(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)) [A-Za-z0-9+/=]+$", trimspace(var.node_2_host_key)))
    error_message = "node_2_host_key must be a public host key in known_hosts format starting with ssh-ed25519, ssh-rsa, or ecdsa-sha2-*."
  }
}

variable "node_2_user" {
  description = "SSH user for node-2."
  type        = string
  default     = "yunus"
}

variable "postgres_password" {
  description = "Password for the PostgreSQL sandbox role on node-1. Required: supply via TF_VAR_postgres_password or a gitignored terraform.tfvars. Must be at least 16 characters and must not be the legacy default \"sandbox\"."
  type        = string
  sensitive   = true

  validation {
    condition = (
      length(var.postgres_password) >= 16 &&
      var.postgres_password != "sandbox" &&
      can(regex("^[^\\s'\\\\]+$", var.postgres_password))
    )
    error_message = "postgres_password must be at least 16 characters, must not be the legacy default \"sandbox\", and must not contain whitespace, single quotes, or backslashes."
  }
}

variable "node_1_database_host" {
  description = "PostgreSQL host node-1's services connect to. The loopback default matches the container's loopback-only port publish."
  type        = string
  default     = "127.0.0.1"
}

variable "node_1_database_port" {
  description = "PostgreSQL port node-1's services connect to."
  type        = number
  default     = 5432
}

variable "node_2_database_host" {
  description = "PostgreSQL host node-2's worker connects to. Defaults to the Mac SSH relay because the Wi-Fi AP isolates clients; switch to node-1's LAN IP when direct LAN routing is available."
  type        = string
  default     = "192.168.1.19"
}

variable "node_2_database_port" {
  description = "PostgreSQL port node-2's worker connects to. Defaults to the Mac SSH relay's forwarded port."
  type        = number
  default     = 15432
}

variable "postgres_sslmode" {
  description = "libpq sslmode for both nodes' DATABASE_URL. Stays \"disable\" because this module does not provision Postgres TLS certificates; see infra/local/README.md before raising it."
  type        = string
  default     = "disable"

  validation {
    condition     = contains(["disable", "allow", "prefer", "require", "verify-ca", "verify-full"], var.postgres_sslmode)
    error_message = "postgres_sslmode must be a libpq sslmode: disable, allow, prefer, require, verify-ca, or verify-full."
  }
}

variable "node_1_worker_id" {
  description = "WORKER_ID for node-1's worker."
  type        = string
  default     = "node1-worker"
}

variable "node_2_worker_id" {
  description = "WORKER_ID for node-2's worker."
  type        = string
  default     = "node2-worker"
}

variable "node_1_listen_addr" {
  description = "LISTEN_ADDR for node-1's API."
  type        = string
  default     = ":8080"
}

variable "node_1_metrics_addr" {
  description = "METRICS_ADDR for node-1's API."
  type        = string
  default     = "127.0.0.1:9090"
}

variable "worker_metrics_addr" {
  description = "WORKER_METRICS_ADDR for workers on both nodes."
  type        = string
  default     = "127.0.0.1:9091"
}

variable "allowed_image_prefixes" {
  description = "ALLOWED_IMAGE_PREFIXES for both nodes."
  type        = string
  default     = "alpine"
}

variable "extra_env" {
  description = "Additional KEY=value entries appended to /etc/sandbox/env on both nodes."
  type        = map(string)
  default     = {}
}

variable "postgres_container" {
  description = "Name of the PostgreSQL container on node-1."
  type        = string
  default     = "sandbox-postgres"

  validation {
    condition     = can(regex("^[A-Za-z0-9][A-Za-z0-9_.-]*$", var.postgres_container))
    error_message = "postgres_container must be a valid Docker container name (letters, digits, '_', '.' and '-')."
  }
}

variable "postgres_image" {
  description = "PostgreSQL image for node-1."
  type        = string
  default     = "postgres:17-alpine"
}

variable "postgres_volume" {
  description = "Named Docker volume holding PostgreSQL data on node-1. Never removed by Terraform."
  type        = string
  default     = "sandbox-pgdata"
}

variable "postgres_host_port" {
  description = "Host port published for PostgreSQL on node-1."
  type        = number
  default     = 5432
}

variable "postgres_bind_address" {
  description = "IPv4 address on node-1 that publishes PostgreSQL's port. Keep the loopback default so only SSH-forwarded clients reach it; set node-1's LAN IP only when node-2 connects over the LAN directly."
  type        = string
  default     = "127.0.0.1"

  validation {
    condition     = can(regex("^([0-9]{1,3}\\.){3}[0-9]{1,3}$", var.postgres_bind_address))
    error_message = "postgres_bind_address must be an IPv4 address such as 127.0.0.1."
  }
}

variable "binary_dir" {
  description = "Install directory for cluster binaries."
  type        = string
  default     = "/opt/sandbox/bin"
}

variable "env_dir" {
  description = "Directory holding /etc/sandbox/env."
  type        = string
  default     = "/etc/sandbox"
}

variable "unit_dir" {
  description = "Systemd unit directory. Kept under /usr/lib/systemd/system so systemctl mask works during failover."
  type        = string
  default     = "/usr/lib/systemd/system"
}

variable "api_binary_path" {
  description = "Prebuilt linux/amd64 api binary (relative to the repo root or absolute)."
  type        = string
  default     = "dist/api-linux-amd64"
}

variable "worker_binary_path" {
  description = "Prebuilt linux/amd64 worker binary (relative to the repo root or absolute)."
  type        = string
  default     = "dist/worker-linux-amd64"
}

variable "migrate_binary_path" {
  description = "Prebuilt linux/amd64 migrate binary (relative to the repo root or absolute)."
  type        = string
  default     = "dist/migrate-linux-amd64"
}

variable "operator_tenant_name" {
  description = "Tenant name seeded with the operator API key."
  type        = string
  default     = "operator"

  validation {
    condition     = can(regex("^[A-Za-z0-9][A-Za-z0-9_-]*$", var.operator_tenant_name))
    error_message = "operator_tenant_name must contain only letters, digits, '_' and '-' (and not start with a symbol)."
  }
}

variable "seed_operator_api_key_sha256" {
  description = "Optional SHA-256 hex of the operator API key to seed on node-1. Leave empty to skip seeding."
  type        = string
  default     = ""

  validation {
    condition     = var.seed_operator_api_key_sha256 == "" || can(regex("^[0-9a-f]{64}$", var.seed_operator_api_key_sha256))
    error_message = "seed_operator_api_key_sha256 must be empty or 64 lowercase hex characters (sha256)."
  }
}
