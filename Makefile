DATABASE_URL ?= postgres://sandbox:sandbox@localhost:5432/sandbox?sslmode=disable

.PHONY: up down reset migrate seed db-check build test lint integration tf-validate bench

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

# Wired to infra/oci in M3-T1.
tf-validate:
	docker run --rm --user "$$(id -u):$$(id -g)" -e HOME=/tmp -v "$$(pwd)/infra/oci:/work" -w /work hashicorp/terraform:1.9.8 validate

# bench/k6/jobs.js arrives in M3-T6.
bench:
	docker run --rm --network host -v "$$(pwd)/bench/k6:/scripts" grafana/k6:0.54.0 run /scripts/jobs.js
