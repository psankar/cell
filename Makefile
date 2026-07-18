SHELL := /bin/sh
.DEFAULT_GOAL := help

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
		'make publish                      Build latest-tagged GHCR images locally; do not push' \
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
	cd backend && GOCACHE=/tmp/multicell-go-cache go test ./...
	cd backend && GOCACHE=/tmp/multicell-go-cache go vet ./...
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
	cd backend && GOCACHE=/tmp/multicell-go-cache go build ./cmd/...
	npm --prefix admin-portal run build
	npm --prefix hub-portal run build
	npm --prefix orgs-portal run build

dev-up:
	docker compose -f deploy/dev/compose.yml up --build -d --remove-orphans

dev-down:
	docker compose -f deploy/dev/compose.yml down

dev-status:
	docker compose -f deploy/dev/compose.yml ps

dev-logs:
	docker compose -f deploy/dev/compose.yml logs -f --tail=200

dev-validate:
	docker compose -f deploy/dev/compose.yml config --quiet

dev-smoke:
	@set -eu; \
	curl --fail --silent --show-error -H 'Host: admin.ind1.localhost' http://127.0.0.1/ >/dev/null; \
	curl --fail --silent --show-error -H 'Host: hub.ind1.localhost' http://127.0.0.1/ >/dev/null; \
	curl --fail --silent --show-error -H 'Host: orgs.ind1.localhost' http://127.0.0.1/ >/dev/null; \
	curl --fail --silent --show-error -H 'Host: admin.deu1.localhost' http://127.0.0.1/ >/dev/null; \
	curl --fail --silent --show-error -H 'Host: hub.deu1.localhost' http://127.0.0.1/ >/dev/null; \
	curl --fail --silent --show-error -H 'Host: orgs.deu1.localhost' http://127.0.0.1/ >/dev/null; \
	curl --fail --silent --show-error -H 'Host: admin.usa1.localhost' http://127.0.0.1/ >/dev/null; \
	curl --fail --silent --show-error -H 'Host: hub.usa1.localhost' http://127.0.0.1/ >/dev/null; \
	curl --fail --silent --show-error -H 'Host: orgs.usa1.localhost' http://127.0.0.1/ >/dev/null; \
	response=$$(curl --fail --silent --show-error \
		-u '11111111-1111-4111-8111-111111111111:11111111-1111-4111-8111-111111111111' \
		-H 'Host: hub.ind1.localhost' \
		-H 'Idempotency-Key: 66666666-6666-4666-8666-666666666666' -H 'Content-Type: application/json' \
		-d '{"openingId":"44444444-4444-4444-8444-222222222222","openingCellId":"deu1"}' \
		http://127.0.0.1/api/hub/apply-for-opening); \
	printf '%s' "$$response" | grep -q '66666666-6666-4666-8666-666666666666'; \
	response=$$(curl --fail --silent --show-error \
		-u '11111111-1111-4111-8111-111111111111:11111111-1111-4111-8111-111111111111' \
		-H 'Host: hub.ind1.localhost' \
		http://127.0.0.1/api/hub/get-my-application/66666666-6666-4666-8666-666666666666); \
	printf '%s' "$$response" | grep -q '44444444-4444-4444-8444-222222222222'; \
	response=$$(curl --fail --silent --show-error \
		-u '11111111-1111-4111-8111-111111111111:11111111-1111-4111-8111-111111111111' -H 'Host: hub.ind1.localhost' \
		http://127.0.0.1/api/hub/get-my-applications); \
	printf '%s' "$$response" | grep -q '44444444-4444-4444-8444-222222222222'; \
	response=$$(curl --fail --silent --show-error \
		-u '33333333-3333-4333-8333-222222222222:33333333-3333-4333-8333-222222222222' -H 'Host: orgs.deu1.localhost' \
		http://127.0.0.1/api/org/get-all-applicants/44444444-4444-4444-8444-222222222222); \
	printf '%s' "$$response" | grep -q '11111111-1111-4111-8111-111111111111'; \
	trap 'docker compose -f deploy/dev/compose.yml start mesh-api-deu1 >/dev/null' EXIT INT TERM; \
	docker compose -f deploy/dev/compose.yml stop mesh-api-deu1 >/dev/null; \
	status=$$(curl --silent --output /tmp/multicell-partition-response --write-out '%{http_code}' \
		-u '11111111-1111-4111-8111-111111111111:11111111-1111-4111-8111-111111111111' \
		-H 'Host: hub.ind1.localhost' http://127.0.0.1/api/hub/get-my-applications); \
	[ "$$status" = 503 ]; grep -q 'deu1' /tmp/multicell-partition-response; \
	docker compose -f deploy/dev/compose.yml start mesh-api-deu1 >/dev/null; trap - EXIT INT TERM; \
	! docker run --rm --network multicell-dev_ind1_ingress --entrypoint sh curlimages/curl:8.14.1 -c 'curl --connect-timeout 2 --silent http://mesh-api-ind1:8082/healthz >/dev/null'; \
	! docker run --rm --network multicell-dev_deu1_ingress --entrypoint sh curlimages/curl:8.14.1 -c 'curl --connect-timeout 2 --silent http://mesh-api-deu1:8082/healthz >/dev/null'; \
	! docker run --rm --network multicell-dev_usa1_ingress --entrypoint sh curlimages/curl:8.14.1 -c 'curl --connect-timeout 2 --silent http://mesh-api-usa1:8082/healthz >/dev/null'; \
	echo 'DEV smoke tests passed'

publish:
	docker build -f backend/Dockerfile.service --build-arg SERVICE=portal-api -t ghcr.io/vetchium/multicell-portal-api:latest backend
	docker build -f backend/Dockerfile.service --build-arg SERVICE=mesh-api -t ghcr.io/vetchium/multicell-mesh-api:latest backend
	docker build -f backend/Dockerfile.migrate -t ghcr.io/vetchium/multicell-migrate:latest backend
	docker build -f portal-shell/Dockerfile --build-arg PORTAL=admin-portal -t ghcr.io/vetchium/multicell-admin-portal:latest .
	docker build -f portal-shell/Dockerfile --build-arg PORTAL=hub-portal -t ghcr.io/vetchium/multicell-hub-portal:latest .
	docker build -f portal-shell/Dockerfile --build-arg PORTAL=orgs-portal -t ghcr.io/vetchium/multicell-orgs-portal:latest .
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
	docker compose --env-file "$$runtime/runtime.env" -f deploy/staging/compose.yml pull; \
	docker compose --env-file "$$runtime/runtime.env" -f deploy/staging/compose.yml up -d --remove-orphans

staging-down:
	@set -eu; \
	[ -n "$(CELL_ID)" ] || { echo 'Set CELL_ID, for example: make staging-down CELL_ID=ind1' >&2; exit 2; }; \
	[ "$$(uname -s)" = Linux ] || { echo 'STAGING requires a Linux host' >&2; exit 1; }; \
	runtime=/dev/shm/multicell-staging-$(CELL_ID); install -d -m 700 "$$runtime"; \
	trap 'rm -f "$$runtime/runtime.env"' EXIT INT TERM; umask 077; \
	sops --decrypt --input-type dotenv --output-type dotenv secrets/staging/$(CELL_ID).env > "$$runtime/runtime.env"; \
	docker compose --env-file "$$runtime/runtime.env" -f deploy/staging/compose.yml down; \
	sudo ip link delete wg-cell 2>/dev/null || true; sudo nft delete table inet multicell 2>/dev/null || true

staging-status:
	@set -eu; \
	[ -n "$(CELL_ID)" ] || { echo 'Set CELL_ID, for example: make staging-status CELL_ID=ind1' >&2; exit 2; }; \
	runtime=/dev/shm/multicell-staging-$(CELL_ID); install -d -m 700 "$$runtime"; \
	trap 'rm -f "$$runtime/runtime.env"' EXIT INT TERM; umask 077; \
	sops --decrypt --input-type dotenv --output-type dotenv secrets/staging/$(CELL_ID).env > "$$runtime/runtime.env"; \
	docker compose --env-file "$$runtime/runtime.env" -f deploy/staging/compose.yml ps

staging-logs:
	@set -eu; \
	[ -n "$(CELL_ID)" ] || { echo 'Set CELL_ID, for example: make staging-logs CELL_ID=ind1' >&2; exit 2; }; \
	runtime=/dev/shm/multicell-staging-$(CELL_ID); install -d -m 700 "$$runtime"; \
	trap 'rm -f "$$runtime/runtime.env"' EXIT INT TERM; umask 077; \
	sops --decrypt --input-type dotenv --output-type dotenv secrets/staging/$(CELL_ID).env > "$$runtime/runtime.env"; \
	docker compose --env-file "$$runtime/runtime.env" -f deploy/staging/compose.yml logs -f --tail=200

staging-validate:
	@set -eu; \
	[ -n "$(CELL_ID)" ] || { echo 'Set CELL_ID, for example: make staging-validate CELL_ID=ind1' >&2; exit 2; }; \
	runtime=/dev/shm/multicell-staging-$(CELL_ID); install -d -m 700 "$$runtime"; \
	trap 'rm -f "$$runtime/runtime.env"' EXIT INT TERM; umask 077; \
	sops --decrypt --input-type dotenv --output-type dotenv secrets/staging/$(CELL_ID).env > "$$runtime/runtime.env"; \
	docker compose --env-file "$$runtime/runtime.env" -f deploy/staging/compose.yml config --quiet
