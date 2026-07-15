# Agent instructions

These instructions apply to the entire repository and to AI coding tools including Codex.

## Required invariants

- Preserve the cell boundary. PostgreSQL must never publish a host port.
- Never attach a portal to a backend or mesh network.
- Never expose `server2` through Traefik or a public host address. Production may bind it only to `WG_LISTEN_ADDRESS:8082`.
- Keep `server1` behind the same-origin `/api` routes unless a reviewed requirement explicitly adds a public API domain.
- Cross-cell traffic must target TCP 8082 on the WireGuard subnet. Do not add broad API-container internet egress.
- Do not mount `/var/run/docker.sock` into Traefik. Routing uses the file provider.
- Never commit plaintext secrets, private keys, generated WireGuard configurations, or decrypted runtime environments.
- Staging and production must use prebuilt artifacts. Do not add `build:` sections to `deploy/runtime/compose.yml`.
- Database schema changes must be forward migrations in `migrations/`; do not edit an already deployed migration.

## Repository map

- `cmd/server1`: portal-facing API
- `cmd/server2`: WireGuard-only internal API
- `cmd/migrate`: ordered SQL migration runner
- `internal/platform`: shared runtime, HTTP, logging, and database code
- `apps/*-portal`: the three React entry points
- `apps/portal-shell`: shared portal UI
- `deploy/dev`: three-cell local emulation
- `deploy/runtime`: one-cell staging/production Compose definition
- `deploy/scripts`: secret rendering, WireGuard, and firewall setup
- `config/cells.csv.example`: public cell inventory format

## Before finishing a change

Run:

```sh
GOCACHE=/tmp/multicell-go-cache go test ./...
npm test
./deploy/scripts/check-secrets.sh
./cell dev validate
./cell dev smoke
```

For deployment or Dockerfile changes, also build the affected images. Confirm with `docker compose config` that portals have ingress only, PostgreSQL has backend only, and no public port maps to PostgreSQL or `server1`.

Use Go's standard library where practical, structured `slog` logging, bounded network timeouts, graceful shutdown, and explicit environment validation. React code must call only same-origin `/api` paths.
