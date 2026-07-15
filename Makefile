.PHONY: dev-up dev-down dev-status dev-logs dev-smoke validate test build images

dev-up:
	./cell dev up

dev-down:
	./cell dev down

dev-status:
	./cell dev status

dev-logs:
	./cell dev logs

dev-smoke:
	./cell dev smoke

validate:
	./deploy/scripts/check-secrets.sh
	./cell dev validate

test:
	GOCACHE=/tmp/multicell-go-cache go test ./...
	npm test

build:
	GOCACHE=/tmp/multicell-go-cache go build ./cmd/...
	npm run build

images:
	@test -n "$(REGISTRY)" || (echo "REGISTRY is required" && exit 1)
	@test -n "$(TAG)" || (echo "TAG is required" && exit 1)
	./cell images "$(REGISTRY)" "$(TAG)"
