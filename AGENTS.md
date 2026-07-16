# Agent instructions

These instructions apply to the entire repository and to AI coding tools including Codex.

## Required invariants

- Preserve the cell boundary. PostgreSQL must never publish a host port.
- Never attach a portal to a backend or mesh network.
- Never expose `mesh-api` through Traefik or a public host address. STAGING may bind it only to `WG_LISTEN_ADDRESS:8082`.
- Keep `portal-api` behind the same-origin `/api` routes unless a reviewed requirement explicitly adds a public API domain.
- Cross-cell traffic must target TCP 8082 on the WireGuard subnet. Do not add broad API-container internet egress.
- Do not mount `/var/run/docker.sock` into Traefik. Routing uses the file provider.
- Never commit plaintext secrets, private keys, generated WireGuard configurations, or decrypted runtime environments.
- STAGING must use prebuilt artifacts. Do not add `build:` sections to `deploy/staging/compose.yml`.
- Database schema changes must be forward migrations in `backend/migrations/`; do not edit an already deployed migration.

## Repository map

- `backend/cmd/portal-api`: portal-facing API
- `backend/cmd/mesh-api`: WireGuard-only internal API
- `backend/cmd/migrate`: ordered SQL migration runner
- `backend/internal/platform`: shared runtime, HTTP, logging, and database code
- `backend/migrations`: forward-only database migrations
- `backend/go.mod`: backend Go module boundary
- `admin-portal`, `hub-portal`, `orgs-portal`: top-level React applications
- `portal-shell`: shared portal UI and portal container runtime
- `deploy/dev`: three-cell local emulation
- `deploy/staging`: one-cell, prebuilt-image STAGING Compose definition
- `Makefile`: the only command interface for source checks, DEV, STAGING, and image publishing
- `secrets/staging`: SOPS-encrypted per-cell runtime and WireGuard configuration

## Before finishing a change

Run:

```sh
make test
make dev-validate
make dev-smoke
```

For deployment or Dockerfile changes, also build the affected images. Confirm with `docker compose config` that portals have ingress only, PostgreSQL has backend only, and no public port maps to PostgreSQL or `portal-api`.

Use Go's standard library where practical, structured `slog` logging, bounded network timeouts, graceful shutdown, and explicit environment validation. React code must call only same-origin `/api` paths.
