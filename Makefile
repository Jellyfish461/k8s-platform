SHELL := /bin/sh

GO_DOCKER_PROXY ?= https://goproxy.cn,direct
GIT_SHA ?= $(shell git rev-parse HEAD)
IMAGE_TAG ?= $(GIT_SHA)
IMAGE_PREFIX ?= k8s-platform

COMPOSE := docker compose --project-name k8s-platform
DEV_COMPOSE := $(COMPOSE) -f deploy/docker-compose.dev.yml --env-file deploy/.env
PROD_COMPOSE := $(COMPOSE) -f deploy/docker-compose.yml --env-file deploy/.env

.PHONY: help env-init deps dev dev-infra fake-alert smoke auth-acceptance web-acceptance lint test build openapi seed-rules migrate deploy rollback deploy-build release-order validate-env env fault-library fault-score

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
	  'make migrate    apply database migrations once on the ops compose stack' \
	  'make deploy IMAGE_TAG=<sha> update compose services on k8s-ops with automatic rollback' \
	  'make rollback IMAGE_TAG=<sha> explicitly roll the ops stack back to a commit image' \
	  'make deploy-build rsync source and build compose services on k8s-ops' \
	  'make release-order RELEASE_VERSION=<v> ORDER_IMAGE_SHA=<sha> release the demo order system' \
	  'make validate-env validate helm charts, manifests and alert rules' \
	  'make fault-library list repeatable demo faults' \
	  'make fault-score [FAULTS=all] score rule and agent diagnoses against the fault library' \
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

fault-library:
	sh scripts/fault-library.sh list

fault-score:
	sh scripts/fault-score.sh --reset --trigger-inspections $(if $(filter-out all,$(FAULTS)),--faults $(FAULTS),)

e2e-smoke:
	sh scripts/e2e-smoke.sh $(if $(filter-out all,$(SCENARIOS)),--grep $(SCENARIOS),)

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
	sh scripts/fault-library_test.sh
	cd demo/order-system && go test ./...
	cd agent && pnpm typecheck
	cd agent && pnpm test:contracts
	cd agent && pnpm test:runtime
	@if [ -d web ]; then cd web && pnpm test; fi

build:
	mkdir -p bin
	mkdir -p bin/demo
	go build -trimpath -ldflags="-X k8s-platform/internal/buildinfo.Version=$(IMAGE_TAG) -X k8s-platform/internal/buildinfo.Commit=$(GIT_SHA)" -o bin/platform ./cmd/platform
	go build -trimpath -ldflags="-X k8s-platform/internal/buildinfo.Version=$(IMAGE_TAG) -X k8s-platform/internal/buildinfo.Commit=$(GIT_SHA)" -o bin/mcp-server ./cmd/mcp-server
	cd demo/order-system && go build -o ../../bin/demo/order-web-api ./cmd/web-api
	cd demo/order-system && go build -o ../../bin/demo/order-worker ./cmd/order-worker
	cd demo/order-system && go build -o ../../bin/demo/order-loadgen ./cmd/loadgen
	cd demo/order-system && go build -o ../../bin/demo/order-init ./cmd/init
	cd agent && pnpm build
	@if [ -d web ]; then cd web && pnpm build; fi
	docker build --build-arg GOPROXY=$(GO_DOCKER_PROXY) --build-arg VERSION=$(IMAGE_TAG) --build-arg COMMIT=$(GIT_SHA) -f deploy/Dockerfile.platform -t $(IMAGE_PREFIX)/platform:$(IMAGE_TAG) -t $(IMAGE_PREFIX)/platform:dev .
	docker build --build-arg GOPROXY=$(GO_DOCKER_PROXY) --build-arg VERSION=$(IMAGE_TAG) --build-arg COMMIT=$(GIT_SHA) -f deploy/Dockerfile.mcp-server -t $(IMAGE_PREFIX)/mcp-server:$(IMAGE_TAG) -t $(IMAGE_PREFIX)/mcp-server:dev .
	docker build -f deploy/Dockerfile.agent -t $(IMAGE_PREFIX)/agent:$(IMAGE_TAG) -t $(IMAGE_PREFIX)/agent:dev .
	docker build -f deploy/Dockerfile.web -t $(IMAGE_PREFIX)/web:$(IMAGE_TAG) -t $(IMAGE_PREFIX)/web:dev .
	docker build --build-arg GOPROXY=$(GO_DOCKER_PROXY) -f demo/order-system/Dockerfile -t $(IMAGE_PREFIX)/order-system:$(IMAGE_TAG) -t $(IMAGE_PREFIX)/order-system:dev demo/order-system

openapi:
	cd web && pnpm openapi

seed-rules:
	$(PROD_COMPOSE) run --rm platform --seed-rules

migrate:
	$(PROD_COMPOSE) run --rm migrate

deploy:
	@test -n "$(OPS_HOST)" || (echo 'OPS_HOST is required'; exit 1)
	@test -n "$(OPS_DIR)" || (echo 'OPS_DIR is required'; exit 1)
	sh scripts/deploy-platform.sh

rollback:
	@test -n "$(OPS_HOST)" || (echo 'OPS_HOST is required'; exit 1)
	@test -n "$(OPS_DIR)" || (echo 'OPS_DIR is required'; exit 1)
	@test -n "$(IMAGE_TAG)" || (echo 'IMAGE_TAG is required'; exit 1)
	sh scripts/rollback-platform.sh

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

release-order:
	sh scripts/release-order.sh

validate-env:
	sh scripts/validate-env.sh

env:
	helm upgrade --install business env/business \
		--namespace business \
		--create-namespace \
		--wait --timeout 15m
