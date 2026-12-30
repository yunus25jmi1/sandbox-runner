locals {
  repo_root    = abspath("${path.module}/../..")
  ssh_key_path = pathexpand(var.ssh_private_key_path)

  unit_files = {
    "sandbox-api.service"    = file("${path.module}/../../systemd/sandbox-api.service")
    "sandbox-worker.service" = file("${path.module}/../../systemd/sandbox-worker.service")
    "sandbox-reaper.service" = file("${path.module}/../../systemd/sandbox-reaper.service")
    "sandbox-reaper.timer"   = file("${path.module}/../../systemd/sandbox-reaper.timer")
  }

  unit_b64 = { for name, content in local.unit_files : name => base64encode(content) }

  binary_sources = {
    api     = var.api_binary_path
    worker  = var.worker_binary_path
    migrate = var.migrate_binary_path
  }

  binary_abs = {
    for name, source in local.binary_sources :
    name => (startswith(source, "/") ? source : "${local.repo_root}/${source}")
  }

  binary_hashes = {
    for name, source in local.binary_abs :
    name => fileexists(source) ? filesha256(source) : "missing"
  }

  postgres_user = "sandbox"
  postgres_db   = "sandbox"

  node_1_database_url = "postgres://${local.postgres_user}:${urlencode(var.postgres_password)}@${var.node_1_database_host}:${var.node_1_database_port}/${local.postgres_db}?sslmode=${var.postgres_sslmode}"
  node_2_database_url = "postgres://${local.postgres_user}:${urlencode(var.postgres_password)}@${var.node_2_database_host}:${var.node_2_database_port}/${local.postgres_db}?sslmode=${var.postgres_sslmode}"

  extra_env_lines = [
    for key in sort(keys(var.extra_env)) : "${key}=${var.extra_env[key]}"
  ]

  node_1_env = join("\n", concat([
    "DATABASE_URL=${local.node_1_database_url}",
    "LISTEN_ADDR=${var.node_1_listen_addr}",
    "METRICS_ADDR=${var.node_1_metrics_addr}",
    "ALLOWED_IMAGE_PREFIXES=${var.allowed_image_prefixes}",
    "WORKER_ID=${var.node_1_worker_id}",
    "WORKER_METRICS_ADDR=${var.worker_metrics_addr}",
  ], local.extra_env_lines, [""]))

  node_2_env = join("\n", concat([
    "DATABASE_URL=${local.node_2_database_url}",
    "ALLOWED_IMAGE_PREFIXES=${var.allowed_image_prefixes}",
    "WORKER_ID=${var.node_2_worker_id}",
    "WORKER_METRICS_ADDR=${var.worker_metrics_addr}",
  ], local.extra_env_lines, [""]))

  node_1_services = [
    { name = "sandbox-api.service", binary = "api" },
    { name = "sandbox-worker.service", binary = "worker" },
    { name = "sandbox-reaper.timer", binary = "" },
  ]

  node_2_services = [
    { name = "sandbox-worker.service", binary = "worker" },
    { name = "sandbox-reaper.timer", binary = "" },
  ]

  nodes = {
    "node-1" = {
      host     = var.node_1_host
      user     = var.node_1_user
      host_key = var.node_1_host_key
      binaries = ["api", "migrate", "worker"]
      services = local.node_1_services
      env      = local.node_1_env
    }
    "node-2" = {
      host     = var.node_2_host
      user     = var.node_2_user
      host_key = var.node_2_host_key
      binaries = ["worker"]
      services = local.node_2_services
      env      = local.node_2_env
    }
  }

  units_fingerprint = sha256(join("\n", [
    for name in sort(keys(local.unit_files)) : "${name}:${sha256(local.unit_files[name])}"
  ]))
}

resource "terraform_data" "postgres" {
  triggers_replace = [
    var.node_1_host,
    var.node_1_user,
    var.node_1_host_key,
    var.postgres_container,
    var.postgres_image,
    var.postgres_volume,
    tostring(var.postgres_host_port),
    var.postgres_bind_address,
    sha256(var.postgres_password),
  ]

  provisioner "local-exec" {
    interpreter = ["bash", "-c"]
    environment = {
      POSTGRES_SCRIPT = templatefile("${path.module}/scripts/postgres.sh.tftpl", {
        container = var.postgres_container
        image     = var.postgres_image
        volume    = var.postgres_volume
        host_port = var.postgres_host_port
        bind_addr = var.postgres_bind_address
        password  = var.postgres_password
        user      = local.postgres_user
        db        = local.postgres_db
      })
    }
    command = templatefile("${path.module}/scripts/provision-postgres.sh.tftpl", {
      key_path = local.ssh_key_path
      host     = var.node_1_host
      user     = var.node_1_user
      host_key = var.node_1_host_key
    })
  }
}

resource "terraform_data" "node" {
  for_each = local.nodes

  triggers_replace = [
    each.value.host,
    each.value.user,
    each.value.host_key,
    sha256(each.value.env),
    sha256(join("\n", [
      for name in each.value.binaries : "${name}:${local.binary_hashes[name]}"
    ])),
    local.units_fingerprint,
    join(",", [for service in each.value.services : service.name]),
    var.binary_dir,
    var.env_dir,
    var.unit_dir,
  ]

  depends_on = [terraform_data.postgres]

  lifecycle {
    precondition {
      condition     = alltrue([for name in each.value.binaries : fileexists(local.binary_abs[name])])
      error_message = "Missing prebuilt binaries. Build them first, for example with the release commands in docs/self-hosted-runbook.md step 3 (linux/amd64 api, worker, migrate into dist/)."
    }
  }

  connection {
    type        = "ssh"
    host        = each.value.host
    user        = each.value.user
    private_key = file(local.ssh_key_path)
    host_key    = each.value.host_key
    timeout     = "30s"
  }

  provisioner "remote-exec" {
    inline = [
      "set -e",
      "umask 077",
      "mkdir -p \"$HOME/.sandbox-tf\"",
      "chmod 700 \"$HOME/.sandbox-tf\"",
      "rm -f \"$HOME/.sandbox-tf/sudo\" \"$HOME/.sandbox-tf/env\" /tmp/sandbox-tf-sudo /tmp/sandbox-tf-env",
    ]
  }

  provisioner "local-exec" {
    interpreter = ["bash", "-c"]
    command = templatefile("${path.module}/scripts/upload-binaries.sh.tftpl", {
      key_path = local.ssh_key_path
      host     = each.value.host
      user     = each.value.user
      host_key = each.value.host_key
      binaries = each.value.binaries
      sources  = local.binary_abs
    })
  }

  provisioner "file" {
    content = templatefile("${path.module}/scripts/node-provision.sh.tftpl", {
      binaries   = each.value.binaries
      services   = each.value.services
      units      = local.unit_b64
      binary_dir = var.binary_dir
      env_dir    = var.env_dir
      unit_dir   = var.unit_dir
    })
    destination = "/tmp/sandbox-tf-node.sh"
  }

  provisioner "local-exec" {
    interpreter = ["bash", "-c"]
    environment = {
      SUDO_PASSWORD = var.sudo_password
      NODE_ENV      = each.value.env
    }
    command = templatefile("${path.module}/scripts/provision-node.sh.tftpl", {
      key_path = local.ssh_key_path
      host     = each.value.host
      user     = each.value.user
      host_key = each.value.host_key
    })
  }
}

resource "terraform_data" "migrate_seed" {
  triggers_replace = [
    var.node_1_host,
    var.node_1_user,
    var.node_1_host_key,
    sha256(local.node_1_database_url),
    local.binary_hashes["migrate"],
    var.seed_operator_api_key_sha256,
    var.operator_tenant_name,
    var.postgres_container,
  ]

  depends_on = [
    terraform_data.postgres,
    terraform_data.node["node-1"],
  ]

  connection {
    type        = "ssh"
    host        = var.node_1_host
    user        = var.node_1_user
    private_key = file(local.ssh_key_path)
    host_key    = var.node_1_host_key
    timeout     = "30s"
  }

  provisioner "local-exec" {
    interpreter = ["bash", "-c"]
    environment = {
      MIGRATE_SCRIPT = templatefile("${path.module}/scripts/migrate-seed.sh.tftpl", {
        db_url_b64     = base64encode(local.node_1_database_url)
        binary_dir     = var.binary_dir
        seed_hash      = var.seed_operator_api_key_sha256
        seed_hash_b64  = base64encode(var.seed_operator_api_key_sha256)
        tenant_name    = var.operator_tenant_name
        container_name = var.postgres_container
      })
    }
    command = templatefile("${path.module}/scripts/provision-migrate.sh.tftpl", {
      key_path = local.ssh_key_path
      host     = var.node_1_host
      user     = var.node_1_user
      host_key = var.node_1_host_key
    })
  }
}
