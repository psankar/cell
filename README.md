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
    PortalAPI -->|WireGuard subnet TCP 8082| WG[Cell mesh]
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

Source-only workflows are:

```sh
make deps
make test
make build
```

## Build deployment images

`make publish` builds and tags all six deployment images locally. Despite the target name, it intentionally does not push them yet.

```sh
make publish TAG=2026.07.16-1
```

The default registry is `ghcr.io/vetchium` and the default tag is the current 12-character Git commit. Override either when needed:

```sh
make publish REGISTRY=ghcr.io/vetchium TAG=2026.07.16-1
```

This creates `multicell-portal-api`, `multicell-mesh-api`, `multicell-migrate`, `multicell-admin-portal`, `multicell-hub-portal`, and `multicell-orgs-portal`. STAGING never compiles source and its Compose file contains no `build:` entries.

## Configure a STAGING cell

1. Copy `.sops.yaml.example` to `.sops.yaml` and replace the age recipient.
2. Copy `secrets/staging/ind1.env.example` to a temporary location. Set the cell ID, database password and matching URL, remote `mesh-api` WireGuard URLs, domains, ACME email, registry, and immutable image tag.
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

`portal-api` provides `/healthz`, `/readyz`, `/metrics`, and `/api/v1/cell`. `mesh-api` provides `/healthz`, `/readyz`, `/metrics`, `/internal/v1/info`, and `/internal/v1/peers` only on internal networks.

WireGuard authenticates cell hosts, not application users. Add application-level authorization before introducing sensitive business endpoints.
