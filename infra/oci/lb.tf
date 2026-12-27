# Flexible load balancer: 10/10 Mbps, public subnet, 443 TLS listener and
# 80 -> 443 redirect, one backend (the API on :8080), /healthz health check.
# Worker metrics and API metrics listeners stay on loopback and are never
# backends.

resource "oci_load_balancer_load_balancer" "this" {
  compartment_id             = var.compartment_ocid
  display_name               = "sandbox-lb"
  shape                      = "flexible"
  subnet_ids                 = [oci_core_subnet.public.id]
  is_private                 = false
  network_security_group_ids = [oci_core_network_security_group.lb.id]

  shape_details {
    minimum_bandwidth_in_mbps = 10
    maximum_bandwidth_in_mbps = 10
  }
}

resource "oci_load_balancer_certificate" "this" {
  load_balancer_id   = oci_load_balancer_load_balancer.this.id
  certificate_name   = "sandbox-cert"
  public_certificate = var.cert_pem
  private_key        = var.cert_key_pem
}

resource "oci_load_balancer_backend_set" "api" {
  load_balancer_id = oci_load_balancer_load_balancer.this.id
  name             = "api-backends"
  policy           = "ROUND_ROBIN"
  # No session_persistence_configuration: session persistence is off.

  health_checker {
    protocol          = "HTTP"
    port              = 8080
    url_path          = "/healthz"
    interval_ms       = 10000
    timeout_in_millis = 3000
    retries           = 3
  }
}

resource "oci_load_balancer_backend" "api" {
  load_balancer_id = oci_load_balancer_load_balancer.this.id
  backendset_name  = oci_load_balancer_backend_set.api.name
  ip_address       = local.api_private_ip
  port             = 8080
  weight           = 1

  depends_on = [oci_load_balancer_backend_set.api]
}

resource "oci_load_balancer_rule_set" "http_redirect" {
  load_balancer_id = oci_load_balancer_load_balancer.this.id
  name             = "redirect-http-to-https"

  items {
    action = "REDIRECT"

    conditions {
      attribute_name  = "PATH"
      attribute_value = "/"
      operator        = "FORCE_LONGEST_PREFIX_MATCH"
    }

    redirect_uri {
      protocol = "https"
      port     = 443
    }
  }
}

resource "oci_load_balancer_listener" "http" {
  load_balancer_id         = oci_load_balancer_load_balancer.this.id
  name                     = "http"
  default_backend_set_name = oci_load_balancer_backend_set.api.name
  port                     = 80
  protocol                 = "HTTP"
  rule_set_names           = [oci_load_balancer_rule_set.http_redirect.name]
}

resource "oci_load_balancer_listener" "https" {
  load_balancer_id         = oci_load_balancer_load_balancer.this.id
  name                     = "https"
  default_backend_set_name = oci_load_balancer_backend_set.api.name
  port                     = 443
  protocol                 = "HTTP"

  ssl_configuration {
    certificate_name = oci_load_balancer_certificate.this.certificate_name
    protocols        = ["TLSv1.2"]
  }
}
