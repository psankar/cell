SHELL := /bin/sh
.DEFAULT_GOAL := help

REGISTRY ?= ghcr.io/vetchium
TAG ?= $(shell git rev-parse --short=12 HEAD)
DEV_COMPOSE := docker compose -f deploy/dev/compose.yml
STAGING_COMPOSE_FILE := deploy/staging/compose.yml
GOCACHE ?= /tmp/multicell-go-cache

.PHONY: help deps test build publish \
	dev-up dev-down dev-status dev-logs dev-validate dev-smoke \
	staging-up staging-down staging-status staging-logs staging-validate

help:
	@printf '%s\n' \
		'make deps                         Install source dependencies' \
		'make test                         Run Go, React, and secret checks' \
		'make build                        Build source artifacts locally' \
		'make dev-up                       Build and start all DEV cells' \
		'make dev-down                     Stop all DEV cells' \
		'make dev-status                   Show DEV services' \
		'make dev-logs                     Follow DEV logs' \
		'make dev-validate                 Validate the DEV Compose model' \
		'make dev-smoke                    Test DEV routing and isolation' \
		'make publish [TAG=...]            Build GHCR-tagged images locally; do not push' \
		'make staging-up CELL_ID=ind1      Start one STAGING cell on Linux' \
		'make staging-down CELL_ID=ind1    Stop one STAGING cell on Linux' \
		'make staging-status CELL_ID=ind1  Show one STAGING cell' \
		'make staging-logs CELL_ID=ind1    Follow one STAGING cell logs' \
		'make staging-validate CELL_ID=ind1 Validate one STAGING cell'

deps:
	cd backend && go mod download
	npm --prefix admin-portal ci
	npm --prefix hub-portal ci
	npm --prefix orgs-portal ci

test:
	cd backend && GOCACHE=$(GOCACHE) go test ./...
	cd backend && GOCACHE=$(GOCACHE) go vet ./...
	npm --prefix admin-portal test
	npm --prefix hub-portal test
	npm --prefix orgs-portal test
	@set -eu; found=0; \
	for file in secrets/staging/*.env secrets/staging/*.wireguard.conf; do \
		[ -e "$$file" ] || continue; found=1; \
		grep -q 'ENC\[AES256_GCM' "$$file" || { echo "Refusing plaintext or invalid secret file: $$file" >&2; exit 1; }; \
	done; \
	if [ "$$found" -eq 0 ]; then echo 'No encrypted STAGING secret files are present; examples only'; fi

build:
	cd backend && GOCACHE=$(GOCACHE) go build ./cmd/...
	npm --prefix admin-portal run build
	npm --prefix hub-portal run build
	npm --prefix orgs-portal run build

dev-up:
	$(DEV_COMPOSE) up --build -d --remove-orphans

dev-down:
	$(DEV_COMPOSE) down

dev-status:
	$(DEV_COMPOSE) ps

dev-logs:
	$(DEV_COMPOSE) logs -f --tail=200

dev-validate:
	$(DEV_COMPOSE) config --quiet

dev-smoke:
	@set -eu; \
	for cell in ind1 deu1 usa1; do \
		response=$$(curl --fail --silent --show-error -H "Host: admin.$$cell.localhost" http://127.0.0.1/api/v1/cell); \
		printf '%s' "$$response" | grep -q "\"cellId\":\"$$cell\""; \
		for portal in admin hub orgs; do \
			curl --fail --silent --show-error -H "Host: $$portal.$$cell.localhost" http://127.0.0.1/ >/dev/null; \
		done; \
	done; \
	for cell in ind1 deu1 usa1; do \
		docker run --rm --network multicell-dev_mesh curlimages/curl:8.14.1 \
			--fail --silent --show-error "http://mesh-api-$$cell:8082/internal/v1/peers" >/dev/null; \
	done; \
	if docker run --rm --network multicell-dev_ind1_ingress --entrypoint sh curlimages/curl:8.14.1 \
		-c 'curl --connect-timeout 2 --silent http://mesh-api-ind1:8082/healthz >/dev/null'; then \
		echo 'Network isolation failure: an ingress-only container reached mesh-api' >&2; exit 1; \
	fi; \
	echo 'DEV smoke tests passed'

publish:
	docker build -f backend/Dockerfile.service --build-arg SERVICE=portal-api -t $(REGISTRY)/multicell-portal-api:$(TAG) backend
	docker build -f backend/Dockerfile.service --build-arg SERVICE=mesh-api -t $(REGISTRY)/multicell-mesh-api:$(TAG) backend
	docker build -f backend/Dockerfile.migrate -t $(REGISTRY)/multicell-migrate:$(TAG) backend
	docker build -f portal-shell/Dockerfile --build-arg PORTAL=admin-portal -t $(REGISTRY)/multicell-admin-portal:$(TAG) .
	docker build -f portal-shell/Dockerfile --build-arg PORTAL=hub-portal -t $(REGISTRY)/multicell-hub-portal:$(TAG) .
	docker build -f portal-shell/Dockerfile --build-arg PORTAL=orgs-portal -t $(REGISTRY)/multicell-orgs-portal:$(TAG) .
	@echo 'Images built and tagged locally. No images were pushed.'

staging-up:
	@set -eu; \
	[ -n "$(CELL_ID)" ] || { echo 'Set CELL_ID, for example: make staging-up CELL_ID=ind1' >&2; exit 2; }; \
	[ "$$(uname -s)" = Linux ] || { echo 'STAGING requires a Linux host' >&2; exit 1; }; \
	command -v sops >/dev/null; command -v wg-quick >/dev/null; command -v nft >/dev/null; \
	secret=secrets/staging/$(CELL_ID).env; wg_secret=secrets/staging/$(CELL_ID).wireguard.conf; \
	[ -f "$$secret" ] && [ -f "$$wg_secret" ] || { echo 'Missing encrypted STAGING env or WireGuard file' >&2; exit 1; }; \
	runtime=/dev/shm/multicell-staging-$(CELL_ID); install -d -m 700 "$$runtime"; \
	trap 'rm -f "$$runtime/runtime.env" "$$runtime/wg-cell.conf"' EXIT INT TERM; \
	umask 077; sops --decrypt --input-type dotenv --output-type dotenv "$$secret" > "$$runtime/runtime.env"; \
	sops --decrypt "$$wg_secret" > "$$runtime/wg-cell.conf"; chmod 600 "$$runtime"/*; \
	if ! sudo wg show wg-cell >/dev/null 2>&1; then sudo wg-quick up "$$runtime/wg-cell.conf"; fi; \
	sudo nft delete table inet multicell 2>/dev/null || true; \
	sudo nft add table inet multicell; \
	sudo nft 'add chain inet multicell input { type filter hook input priority -10; policy accept; }'; \
	sudo nft add rule inet multicell input ct state established,related accept; \
	sudo nft add rule inet multicell input iifname lo accept; \
	sudo nft add rule inet multicell input udp dport 51820 accept; \
	sudo nft add rule inet multicell input iifname wg-cell tcp dport 8082 accept; \
	sudo nft add rule inet multicell input tcp dport 8082 drop; \
	sudo nft 'add chain inet multicell forward { type filter hook forward priority -10; policy accept; }'; \
	sudo nft add rule inet multicell forward iifname br-cell-mesh oifname wg-cell ip daddr 10.80.0.0/24 tcp dport 8082 accept; \
	sudo nft add rule inet multicell forward iifname br-cell-mesh ct state established,related accept; \
	sudo nft add rule inet multicell forward iifname br-cell-mesh drop; \
	docker compose --env-file "$$runtime/runtime.env" -f $(STAGING_COMPOSE_FILE) pull; \
	docker compose --env-file "$$runtime/runtime.env" -f $(STAGING_COMPOSE_FILE) up -d --remove-orphans

staging-down:
	@set -eu; \
	[ -n "$(CELL_ID)" ] || { echo 'Set CELL_ID, for example: make staging-down CELL_ID=ind1' >&2; exit 2; }; \
	[ "$$(uname -s)" = Linux ] || { echo 'STAGING requires a Linux host' >&2; exit 1; }; \
	runtime=/dev/shm/multicell-staging-$(CELL_ID); install -d -m 700 "$$runtime"; \
	trap 'rm -f "$$runtime/runtime.env"' EXIT INT TERM; umask 077; \
	sops --decrypt --input-type dotenv --output-type dotenv secrets/staging/$(CELL_ID).env > "$$runtime/runtime.env"; \
	docker compose --env-file "$$runtime/runtime.env" -f $(STAGING_COMPOSE_FILE) down; \
	sudo ip link delete wg-cell 2>/dev/null || true; sudo nft delete table inet multicell 2>/dev/null || true

staging-status staging-logs staging-validate:
	@set -eu; \
	[ -n "$(CELL_ID)" ] || { echo 'Set CELL_ID, for example: make $@ CELL_ID=ind1' >&2; exit 2; }; \
	runtime=/dev/shm/multicell-staging-$(CELL_ID); install -d -m 700 "$$runtime"; \
	trap 'rm -f "$$runtime/runtime.env"' EXIT INT TERM; umask 077; \
	sops --decrypt --input-type dotenv --output-type dotenv secrets/staging/$(CELL_ID).env > "$$runtime/runtime.env"; \
	case '$@' in \
		staging-status) action='ps' ;; \
		staging-logs) action='logs -f --tail=200' ;; \
		staging-validate) action='config --quiet' ;; \
	esac; \
	docker compose --env-file "$$runtime/runtime.env" -f $(STAGING_COMPOSE_FILE) $$action
