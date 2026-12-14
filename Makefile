SHELL := /bin/sh

GO_DOCKER_PROXY ?= https://goproxy.cn,direct

COMPOSE := docker compose --project-name k8s-platform
DEV_COMPOSE := $(COMPOSE) -f deploy/docker-compose.dev.yml --env-file deploy/.env
PROD_COMPOSE := $(COMPOSE) -f deploy/docker-compose.yml --env-file deploy/.env

.PHONY: help env-init deps dev dev-infra fake-alert smoke auth-acceptance web-acceptance lint test build openapi seed-rules deploy deploy-build env

SCENARIO ?= single

help:
	@printf '%s\n' \
	  'make env-init   create deploy/.env with random local credentials' \
	  'make deps       install agent and web dependencies' \
	  'make dev        start PG/Redis and run platform, mcp-server, agent, web' \
          'make fake-alert [SCENARIO=single|repeat|related|recurrence|cross-cluster] send scripted Alertmanager payloads' \
	  'make smoke      auth/registration smoke test against BASE_URL' \
	  'make auth-acceptance run fresh-database registration/role black-box test' \
	  'make web-acceptance run clean web+API deployment acceptance (Docker required)' \
	  'make lint       run Go, agent and web checks' \
	  'make test       run Go and web tests plus agent typecheck' \
	  'make build      build all deployable units' \
	  'make openapi    regenerate web types from api/openapi.yaml' \
	  'make seed-rules re-seed diagnosis rules on the ops compose stack' \
	  'make deploy     update compose services on k8s-ops' \
	  'make deploy-build rsync source and build compose services on k8s-ops' \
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
	set -a; . deploy/.env; set +a; \
	export MCP_PLATFORM_URL="http://127.0.0.1:8081/mcp"; \
	export PLATFORM_AGENT_URL="http://127.0.0.1:8090"; \
	if [ -n "$${PLATFORM_KUBECONFIG_PATH:-}" ] && [ -f "$$PLATFORM_KUBECONFIG_PATH" ]; then \
		export PLATFORM_BOOTSTRAP_CLUSTER_KUBECONFIG="$$PLATFORM_KUBECONFIG_PATH"; \
	elif [ -f "$$HOME/.kube/config" ]; then \
		export PLATFORM_BOOTSTRAP_CLUSTER_KUBECONFIG="$$HOME/.kube/config"; \
	fi; \
	go run ./cmd/platform & \
	go run ./cmd/mcp-server & \
	(cd agent && pnpm dev) & \
	(if [ -d web ]; then cd web && pnpm dev; else sleep infinity; fi) & \
	wait

fake-alert:
	sh scripts/fake-alert.sh $(SCENARIO)

smoke:
	sh scripts/smoke-auth.sh

auth-acceptance:
	sh scripts/local-auth-acceptance.sh

web-acceptance:
	FRESH_PLATFORM_IMAGE=$${FRESH_PLATFORM_IMAGE:-k8s-platform/platform:dev} \
	FRESH_WEB_IMAGE=$${FRESH_WEB_IMAGE:-k8s-platform/web:dev} \
	sh scripts/acceptance-web-fresh.sh

lint:
	@test -z "$$(gofmt -l cmd internal migrations)" || (gofmt -l cmd internal migrations; exit 1)
	go vet ./...
	cd demo/order-system && gofmt -l cmd internal && go vet ./...
	cd agent && pnpm typecheck
	@if [ -d web ]; then cd web && pnpm lint; fi

test:
	go test ./...
	cd demo/order-system && go test ./...
	cd agent && pnpm typecheck
	cd agent && pnpm test:contracts
	cd agent && pnpm test:runtime
	@if [ -d web ]; then cd web && pnpm test; fi

build:
	mkdir -p bin
	mkdir -p bin/demo
	go build -trimpath -o bin/platform ./cmd/platform
	go build -trimpath -o bin/mcp-server ./cmd/mcp-server
	cd demo/order-system && go build -o ../../bin/demo/order-web-api ./cmd/web-api
	cd demo/order-system && go build -o ../../bin/demo/order-worker ./cmd/order-worker
	cd demo/order-system && go build -o ../../bin/demo/order-loadgen ./cmd/loadgen
	cd demo/order-system && go build -o ../../bin/demo/order-init ./cmd/init
	cd agent && pnpm build
	@if [ -d web ]; then cd web && pnpm build; fi
	docker build --build-arg GOPROXY=$(GO_DOCKER_PROXY) -f deploy/Dockerfile.platform -t k8s-platform/platform:dev .
	docker build --build-arg GOPROXY=$(GO_DOCKER_PROXY) -f deploy/Dockerfile.mcp-server -t k8s-platform/mcp-server:dev .
	docker build -f deploy/Dockerfile.agent -t k8s-platform/agent:dev .
	docker build -f deploy/Dockerfile.web -t k8s-platform/web:dev .
	docker build --build-arg GOPROXY=$(GO_DOCKER_PROXY) -f demo/order-system/Dockerfile -t k8s-platform/order-system:dev demo/order-system

openapi:
	cd web && pnpm openapi

seed-rules:
	$(PROD_COMPOSE) run --rm platform --seed-rules

deploy:
	@test -n "$(OPS_HOST)" || (echo 'OPS_HOST is required'; exit 1)
	@test -n "$(OPS_DIR)" || (echo 'OPS_DIR is required'; exit 1)
	ssh "$(OPS_HOST)" "cd '$(OPS_DIR)' && $(PROD_COMPOSE) pull && $(PROD_COMPOSE) up -d --remove-orphans"

deploy-build:
	@test -n "$(OPS_HOST)" || (echo 'OPS_HOST is required'; exit 1)
	@test -n "$(OPS_DIR)" || (echo 'OPS_DIR is required'; exit 1)
	rsync -az --delete \
		--exclude '.git' --exclude 'deploy/.env' --exclude 'node_modules' \
		--exclude 'bin' --exclude 'web/dist' --exclude '.scratch/runtime' \
		--exclude 'deploy/*.kubeconfig' --exclude 'deploy/*.bak*' \
		--exclude 'deploy/docker-compose.override.yml' \
		./ "$(OPS_HOST):$(OPS_DIR)/"
	ssh "$(OPS_HOST)" "cd '$(OPS_DIR)' && $(PROD_COMPOSE) up -d --build --remove-orphans"

env:
	helm upgrade --install business env/business \
		--namespace business \
		--create-namespace \
		--wait --timeout 15m
