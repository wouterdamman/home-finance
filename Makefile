.PHONY: dev db-up db-down migrate sqlc test test-integration import seed-demo build-image lint e2e generate

# ── Local dev ────────────────────────────────────────────────────
dev:
	docker compose up -d db dex
	cd frontend && npm install --silent && npm run dev &
	cd backend && go run ./cmd/server

db-up:
	docker compose up -d db dex

db-down:
	docker compose down

# ── Backend ──────────────────────────────────────────────────────
migrate:
	cd backend && go run ./cmd/server --migrate-only

sqlc:
	cd backend && sqlc generate

generate: sqlc

test:
	cd backend && go test ./...
	cd frontend && npx vitest run

test-integration:
	cd backend && go test -tags integration ./...

import:
	cd backend && go run ./cmd/importer $(ARGS)

# Deterministic demo dataset (year 2026) for local dev. Refuses to run
# against anything but a localhost/127.0.0.1 DSN. Pass ARGS=--wipe to
# replace an existing demo dataset.
seed-demo:
	cd backend && go run ./cmd/seeddemo $(ARGS)

seed-realistic:
	cd backend && go run ./cmd/seedrealistic --wipe-all

# ── Frontend ─────────────────────────────────────────────────────
frontend-build:
	cd frontend && npm install && npm run build

# ── Docker ───────────────────────────────────────────────────────
build-image:
	docker build -f deploy/docker/backend.Dockerfile -t home-finance:latest .
	docker build -f deploy/docker/frontend.Dockerfile -t home-finance-web:latest .

# ── Lint ─────────────────────────────────────────────────────────
lint:
	cd backend && go vet ./... && golangci-lint run ./...
	# No JS/TS linter: @typescript-eslint needs the legacy TypeScript compiler
	# API, which typescript@7's native port does not expose, and it peer-caps
	# below TS 7. The type checker is the frontend gate until that lands.
	cd frontend && npm run typecheck

# ── E2E ──────────────────────────────────────────────────────────
# Drives a RUNNING instance of the real app with the demo dataset loaded
# (default http://localhost:8080, override with E2E_BASE_URL). CI builds the
# frontend, seeds a fresh database and starts the server itself; locally:
#   make db-up migrate seed-demo, `npm run build` in frontend/, then start the
#   backend with ENV=development DEV_FAKE_AUTH=true SESSION_SECURE=false
#   STATIC_DIR=frontend/dist, and finally `make e2e`.
e2e:
	cd frontend && npx playwright test
