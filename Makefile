SHELL := /bin/sh

GO_DOCKER_PROXY ?= https://goproxy.cn,direct

COMPOSE := docker compose --project-name k8s-platform
DEV_COMPOSE := $(COMPOSE) -f deploy/docker-compose.dev.yml --env-file deploy/.env
PROD_COMPOSE := $(COMPOSE) -f deploy/docker-compose.yml --env-file deploy/.env

.PHONY: help env-init deps dev dev-infra fake-alert lint test build openapi deploy env

help:
	@printf '%s\n' \
	  'make env-init   create deploy/.env with random local credentials' \
	  'make deps       install agent and web dependencies' \
	  'make dev        start PG/Redis and run platform, mcp-server, agent, web' \
	  'make fake-alert send an Alertmanager-shaped sample payload' \
	  'make lint       run Go, agent and web checks' \
	  'make test       run Go and web tests plus agent typecheck' \
	  'make build      build all deployable units' \
	  'make openapi    regenerate web types from api/openapi.yaml' \
	  'make deploy     update compose services on k8s-ops' \
	  'make env        apply business environment manifests when present'

env-init:
	@sh scripts/bootstrap-env.sh

deps: env-init
	cd agent && pnpm install
	@if [ -d web ]; then cd web && pnpm install; fi

dev-infra: env-init
	$(DEV_COMPOSE) up -d --wait
	$(DEV_COMPOSE) ps

dev: deps dev-infra
	@set -eu; \
	trap 'kill 0' EXIT INT TERM; \
	(set -a; . deploy/.env; set +a; go run ./cmd/platform) & \
	go run ./cmd/mcp-server & \
	(cd agent && pnpm dev) & \
	(if [ -d web ]; then cd web && pnpm dev; else sleep infinity; fi) & \
	wait

fake-alert:
	curl -fsS -X POST http://127.0.0.1:8080/api/v1/webhooks/alertmanager \
	  -H 'Content-Type: application/json' \
	  --data @deploy/fake-alert.json || echo 'webhook endpoint is introduced by ticket 10'

lint:
	@test -z "$$(gofmt -l cmd internal migrations)" || (gofmt -l cmd internal migrations; exit 1)
	go vet ./...
	cd agent && pnpm typecheck
	@if [ -d web ]; then cd web && pnpm lint; fi

test:
	go test ./...
	cd agent && pnpm typecheck
	@if [ -d web ]; then cd web && pnpm test; fi

build:
	mkdir -p bin
	go build -trimpath -o bin/platform ./cmd/platform
	go build -trimpath -o bin/mcp-server ./cmd/mcp-server
	cd agent && pnpm build
	@if [ -d web ]; then cd web && pnpm build; fi
	docker build --build-arg GOPROXY=$(GO_DOCKER_PROXY) -f deploy/Dockerfile.platform -t k8s-platform/platform:dev .
	docker build --build-arg GOPROXY=$(GO_DOCKER_PROXY) -f deploy/Dockerfile.mcp-server -t k8s-platform/mcp-server:dev .
	docker build -f deploy/Dockerfile.agent -t k8s-platform/agent:dev .

openapi:
	cd web && pnpm openapi

deploy:
	@test -n "$(OPS_HOST)" || (echo 'OPS_HOST is required'; exit 1)
	@test -n "$(OPS_DIR)" || (echo 'OPS_DIR is required'; exit 1)
	ssh "$(OPS_HOST)" "cd '$(OPS_DIR)' && $(PROD_COMPOSE) pull && $(PROD_COMPOSE) up -d --remove-orphans"

env:
	@if [ -d env ]; then kubectl apply -k env; else echo 'env/ is not present yet; nothing to apply'; fi
