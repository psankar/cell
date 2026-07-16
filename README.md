# Multi-cell platform

This repository runs three isolated cells: `ind1`, `deu1`, and `usa1`. Each cell has PostgreSQL, a portal-facing `portal-api`, a WireGuard-only `mesh-api`, and the Admin, Hub, and Organizations React portals.

There are exactly two environments:

- `DEV`: three cells on Docker Desktop or Docker Engine, built from this source tree.
- `STAGING`: one production-like cell per Linux VM, pulled from prebuilt container images.

The root `Makefile` is the only command interface. There are no deployment shell scripts and no root JavaScript package; every portal owns its `package.json` and lockfile.

## Network boundaries

```mermaid
flowchart LR
    Internet -->|80/443| Traefik
    Traefik --> Admin[Admin Portal]
    Traefik --> Hub[Hub Portal]
    Traefik --> Orgs[Organizations Portal]
    Traefik -->|same-origin /api| PortalAPI[portal-api]
    PortalAPI --> DB[(PostgreSQL)]
    MeshAPI[mesh-api] --> DB
    PortalAPI -->|cross-cell request| WG[Cell mesh]
    MeshAPI -->|WireGuard subnet TCP 8082| WG
    WG --> Remote[mesh-api in another cell]
```

For cell `ind1`, STAGING maps Admin to `ind1.example.net`, Hub to `ind1.example.com`, and Organizations to `ind1.example.org`. Each portal calls only same-origin `/api`; Traefik sends that path to the local `portal-api`. PostgreSQL and `portal-api` publish no host ports. `mesh-api` binds only to the VM's WireGuard address, and nftables permits cross-cell traffic only to TCP 8082 on the WireGuard subnet.

## Prerequisites

DEV requires Docker with Compose v2 and Make on Linux or macOS. Local source checks additionally require Go 1.25 and Node.js 22.

STAGING requires a Linux VM with Docker Compose v2, Make, SOPS, an age identity, WireGuard tools, and nftables. The VM must accept 80/TCP, 443/TCP, and 51820/UDP. Portal DNS records and WireGuard peer endpoints must resolve to the correct VMs.

## DEV

Start all cells and build their images:

```sh
make dev-up
```

Examples are available at <http://admin.ind1.localhost>, <http://hub.deu1.localhost>, and <http://orgs.usa1.localhost>.

```sh
make dev-status
make dev-logs
make dev-validate
make dev-smoke
make dev-down
```

DEV emulates the WireGuard mesh with a private Docker network. It preserves the important boundaries: portals are ingress-only, each database is backend-only, and internal APIs are on the API mesh.

Each fresh DEV database is initialized from the single `backend/migrations/001_init.sql` file and receives one native test hub user, organization, organization user, and opening:

| Cell | Hub user | Organization | Organization user | Opening |
|---|---|---|---|---|
| `ind1` | `11111111-1111-4111-8111-111111111111` | `22222222-2222-4222-8222-111111111111` | `33333333-3333-4333-8333-111111111111` | `44444444-4444-4444-8444-111111111111` |
| `deu1` | `11111111-1111-4111-8111-222222222222` | `22222222-2222-4222-8222-222222222222` | `33333333-3333-4333-8333-222222222222` | `44444444-4444-4444-8444-222222222222` |
| `usa1` | `11111111-1111-4111-8111-333333333333` | `22222222-2222-4222-8222-333333333333` | `33333333-3333-4333-8333-333333333333` | `44444444-4444-4444-8444-333333333333` |

For the temporary Basic authentication scheme, each user UUID is also its password. STAGING explicitly runs the same schema with test seeding disabled.

Source-only workflows are:

```sh
make deps
make test
make build
```

## Build deployment images

`make publish` builds all six deployment images locally with the explicit `ghcr.io/vetchium` registry and `latest` tag. Despite the target name, it intentionally does not push them.

```sh
make publish
```

This creates `multicell-portal-api`, `multicell-mesh-api`, `multicell-migrate`, `multicell-admin-portal`, `multicell-hub-portal`, and `multicell-orgs-portal`. STAGING never compiles source and its Compose file contains no `build:` entries.

## Configure a STAGING cell

1. Copy `.sops.yaml.example` to `.sops.yaml` and replace the age recipient.
2. Copy `secrets/staging/ind1.env.example` to a temporary location. Set the cell ID, database password and matching URL, `CELL_ROUTES` entries (`cell_id=http://wireguard-address:8082`), a long random mesh shared secret, domains, ACME email, registry, and immutable image tag.
3. Encrypt it directly to the expected path:

   ```sh
   sops --encrypt --input-type dotenv --output-type dotenv /secure/tmp/ind1.env > secrets/staging/ind1.env
   ```

4. Copy `secrets/staging/ind1.wireguard.conf.example` to a temporary location. Set the private key and every peer's public key, address, and endpoint, then encrypt it:

   ```sh
   sops --encrypt /secure/tmp/ind1.wireguard.conf > secrets/staging/ind1.wireguard.conf
   ```

5. Securely remove both plaintext temporary files. Repeat with filenames matching each `CELL_ID`.

Only SOPS-encrypted runtime files belong in the repository. The Makefile decrypts them with mode `0600` under `/dev/shm/multicell-staging-<cell>` and removes the plaintext when the command exits. Docker passes selected values as process environment variables; secrets are never copied into images.

Use a URL-safe PostgreSQL password (`A-Z`, `a-z`, `0-9`, `.`, `_`, `~`, or `-`) because it appears in `DATABASE_URL`. The example uses Let's Encrypt's production ACME endpoint so the production-like portals receive browser-trusted certificates. Use the staging ACME endpoint while testing certificate issuance if desired.

## STAGING

Authenticate the Linux VM to GHCR, install the deployment repository, and run:

```sh
make staging-validate CELL_ID=ind1
make staging-up CELL_ID=ind1
```

`staging-up` decrypts configuration, starts `wg-cell`, installs the dedicated `inet multicell` nftables table, pulls the pinned images, runs migrations, and starts the cell. It may request `sudo` for WireGuard and nftables.

```sh
make staging-status CELL_ID=ind1
make staging-logs CELL_ID=ind1
make staging-down CELL_ID=ind1
```

Traefik performs HTTP-01 validation and redirects HTTP to HTTPS. Keep `postgres_data` and `traefik_acme` backed up, monitor certificate expiry and WireGuard handshakes, and test database restores regularly.

## API endpoints

The temporary authentication scheme is HTTP Basic: the username is the local user UUID and the password is the same UUID. This placeholder must be replaced before production, but database-backed authorization is still enforced.

- `POST /api/hub/apply-for-opening` requires hub-user authentication, a UUID `Idempotency-Key` header, and `{ "openingId": "...", "openingCellId": "deu1" }`.
- `GET /api/hub/get-my-applications` requires hub-user authentication. It returns a complete result or `503` with `unreachableCells`; it never silently returns a partial list.
- `GET /api/org/get-all-applicants/{opening_id}` requires an org user belonging to the opening's organization.

`mesh-api` hosts authenticated `/internal/v1/applications/*` prepare, commit, rollback, and batch-read endpoints. It remains reachable only through cell backend networks and the WireGuard mesh. `/healthz`, `/readyz`, and `/metrics` remain operational endpoints on both APIs.

## Federated ownership and transactions

Every opening and its authoritative application rows live in the opening's native cell. The hub user's home cell stores only `application_id`, `hub_user_id`, and `opening_cell_id` in `remote_applications`; it does not copy the opening ID or application data. `hub_user_id` is the minimum index needed to answer "my applications" without scanning references belonging to every user.

No global database is required for these flows because the caller supplies `openingCellId`. `CELL_ROUTES` is deployment routing configuration, not business data. If a future discovery service is added, it needs only cell network coordinates—not opening IDs.

A same-cell application uses one ordinary PostgreSQL transaction. A cross-cell application uses PostgreSQL prepared transactions:

1. Cell A durably records a coordinator row keyed by the UUID idempotency key.
2. Cell B prepares the authoritative `applications` insert after validating that the opening is open.
3. Cell A prepares the minimal `remote_applications` reference.
4. Cell A durably records `commit`. This is the irrevocable decision point.
5. Cell A asks Cell B to commit, commits its local prepared transaction, and marks the coordinator complete.

Before a durable commit decision, recovery presumes abort and rolls back both participants. After it, recovery can only commit both participants. A background recovery loop retries unfinished decisions after crashes or partitions. PostgreSQL is configured with `max_prepared_transactions=100`; operators must alert on old rows in `pg_prepared_xacts` and incomplete `application_transactions` records because prepared transactions retain locks.

The destination's unique constraint on `(opening_id, hub_user_id)` prevents duplicate applications. The caller must reuse the same `Idempotency-Key` when retrying an uncertain request. A response saying commit recovery is pending means the commit decision is already durable and the key must not be replaced.
