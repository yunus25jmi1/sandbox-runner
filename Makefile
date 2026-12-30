DATABASE_URL ?= postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable

TF_IMAGE ?= hashicorp/terraform:1.9.8@sha256:18f9986038bbaf02cf49db9c09261c778161c51dcc7fb7e355ae8938459428cd
# OCI API key PEMs live in TF_KEY_DIR and are mounted read-only at /oci inside
# the Terraform container; set private_key_path = "/oci/<key>.pem" in tfvars.
# S3-compatible backend credentials pass through only when exported in the shell.
TF_KEY_DIR ?= $(HOME)/.oci
TF_KEY_MOUNT = $(if $(wildcard $(TF_KEY_DIR)),-v "$(TF_KEY_DIR):/oci:ro",)
TF_RUN = docker run --rm --user "$$(id -u):$$(id -g)" -e HOME=/tmp -e AWS_ACCESS_KEY_ID -e AWS_SECRET_ACCESS_KEY -v "$$(pwd)/infra/oci:/work" $(TF_KEY_MOUNT) -w /work
TF_LOCAL_RUN = docker run --rm --user "$$(id -u):$$(id -g)" -e HOME=/tmp -e TF_VAR_sudo_password -v "$$(pwd):/work" -w /work/infra/local

.PHONY: up down reset migrate seed db-check build test lint integration tf-fmt tf-init tf-validate tf-plan tf-apply tf-local-validate tf-local-plan release bench

up:
	docker compose up -d --wait postgres

down:
	docker compose down

reset:
	docker compose down -v

migrate:
	DATABASE_URL='$(DATABASE_URL)' go run ./cmd/migrate

# Idempotent: safe to run repeatedly against a live database.
seed:
	docker compose exec -T postgres psql -U sandbox -d sandbox -v ON_ERROR_STOP=1 -f - < db/seed_dev.sql

# The proof owns its transaction and rolls back, so it is safe to re-run.
db-check:
	docker compose exec -T postgres psql -U sandbox -d sandbox -v ON_ERROR_STOP=1 -f - < db/validation/001_lifecycle.sql

build:
	go build ./...

test:
	go test -race -count=1 ./...

lint:
	test -z "$$(gofmt -l .)" && go vet ./...

# Integration proofs need Postgres, MinIO, and the sandbox-logs bucket.
integration:
	docker compose up -d --wait postgres minio
	docker compose up createbuckets
	S3_ENDPOINT="$${S3_ENDPOINT:-http://localhost:9000}" \
	S3_ACCESS_KEY="$${S3_ACCESS_KEY:-minioadmin}" \
	S3_SECRET_KEY="$${S3_SECRET_KEY:-minioadmin}" \
	go test -race -count=1 -tags=integration ./...

# Format check only; does not need provider plugins.
tf-fmt:
	$(TF_RUN) $(TF_IMAGE) fmt -check -recursive

# Real remote state; needs backend.hcl and AWS_ACCESS_KEY_ID/AWS_SECRET_ACCESS_KEY.
tf-init:
	$(TF_RUN) $(TF_IMAGE) init -backend-config=backend.hcl -input=false

# Offline check: no backend, then fmt check and schema validation for both modules.
tf-validate:
	$(TF_RUN) --entrypoint sh $(TF_IMAGE) -c 'set -e; terraform init -backend=false -reconfigure -input=false >/dev/null; terraform fmt -check -recursive; terraform validate; (cd bootstrap && terraform init -backend=false -reconfigure -input=false >/dev/null && terraform validate)'

tf-plan:
	$(TF_RUN) $(TF_IMAGE) plan -detailed-exitcode -var-file=terraform.tfvars -input=false

tf-local-validate:
	$(TF_LOCAL_RUN) --entrypoint sh $(TF_IMAGE) -c 'set -e; terraform init -backend=false -reconfigure -input=false >/dev/null; terraform fmt -check -recursive; terraform validate'

tf-local-plan:
	$(TF_LOCAL_RUN) $(TF_IMAGE) plan -var-file=terraform.tfvars -input=false

# Apply needs explicit human approval and a reviewed plan.
tf-apply:
	$(TF_RUN) $(TF_IMAGE) apply -var-file=terraform.tfvars

release:
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags "-X main.version=$${VERSION:-dev}" -o dist/api-linux-amd64 ./cmd/api
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-X main.version=$${VERSION:-dev}" -o dist/worker-linux-arm64 ./cmd/worker
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags "-X main.version=$${VERSION:-dev}" -o dist/migrate-linux-arm64 ./cmd/migrate
	cd dist && rm -f SHA256SUMS && (command -v sha256sum >/dev/null 2>&1 && sha256sum api-linux-amd64 worker-linux-arm64 migrate-linux-arm64 || shasum -a 256 api-linux-amd64 worker-linux-arm64 migrate-linux-arm64) > SHA256SUMS

# k6 reads BASE_URL and API_KEY from the environment; IMAGE overrides the
# default multi-arch alpine:3.20 manifest-list digest. jobs.js refuses a
# non-local BASE_URL unless ALLOW_NON_LOCAL=true is passed.
bench:
	docker run --rm --network host \
		-e BASE_URL -e API_KEY -e IMAGE -e RATE -e ITERATIONS -e POLL_TIMEOUT_MS -e ALLOW_NON_LOCAL \
		-v "$$(pwd)/bench/k6:/scripts" grafana/k6:0.54.0@sha256:1f40432b1cbe7234e977f96c362c9bc550a2d2b583d014dd8669fe40d3e9e755 run /scripts/jobs.js
