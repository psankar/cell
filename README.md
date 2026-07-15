# Multi-cell platform

This repository is a working three-cell starter for `ind1`, `deu1`, and `usa1`. Each cell contains PostgreSQL, public-facing `server1`, WireGuard-only `server2`, and the Admin, Hub, and Organizations React portals.

Production portal requests use these routes:

- `<cell>.example.net` → Admin Portal
- `<cell>.example.com` → Hub Portal
- `<cell>.example.org` → Organizations Portal
- `/api/*` on each portal host → that cell's `server1`

`server1` has no separately published port. `server2` is bound only to the cell's `10.80.0.x` WireGuard address. PostgreSQL has no host port.

## Architecture

```mermaid
flowchart LR
    Internet -->|80/443| Traefik
    Traefik --> Admin[Admin Portal]
    Traefik --> Hub[Hub Portal]
    Traefik --> Orgs[Organizations Portal]
    Traefik -->|same-origin /api| S1[server1]
    S1 --> DB[(PostgreSQL)]
    S2[server2] --> DB
    S1 -->|10.80.0.0/24:8082| WG[WireGuard full mesh]
    S2 -->|10.80.0.0/24:8082| WG
    WG --> Other[server2 in other cells]
```

The public ingress, per-cell backend, and cross-cell mesh are separate networks. Portal containers have no route to `server2` or PostgreSQL. Production API egress is filtered by nftables so the mesh bridge can reach only TCP port 8082 on the WireGuard subnet.

## Prerequisites

Development requires Docker Engine with Compose v2. Staging and production hosts additionally require Linux, WireGuard tools, nftables, SOPS, an age private key, and ports 80/TCP, 443/TCP, and 51820/UDP available.

For local Go or React work, use Go 1.25 and Node 22. The containers pin their own toolchains.

## Development

Start all three cells with one command:

```sh
./cell dev up
```

Open any of these examples:

- <http://admin.ind1.localhost>
- <http://hub.deu1.localhost>
- <http://orgs.usa1.localhost>

Other commands:

```sh
./cell dev status
./cell dev logs
./cell dev validate
./cell dev smoke
./cell dev down
```

Development deliberately uses Docker network emulation rather than privileged WireGuard containers. The isolation shape remains the same: one ingress and backend network per cell, plus an API-only mesh network. The checked-in development password is never used outside the development Compose file.

Run source checks with:

```sh
make test
make build
```

## Build immutable deployment images

CI or a trusted build host builds all six images without changing staging or production hosts:

```sh
./cell images registry.example.net/team 2026.07.15-1
docker push registry.example.net/team/multicell-server1:2026.07.15-1
# Push the matching multicell-server2, multicell-migrate, and three portal images as well.
```

Use an immutable release tag. Never use `latest` for a deployment.

## Configure a cell

1. Copy `config/cells.csv.example` to the ignored/local `config/cells.csv` path and replace every WireGuard endpoint and public key. Commit the completed inventory if public keys and hostnames are not considered sensitive by your organization.
2. Generate each cell's WireGuard key pair with `wg genkey | tee private.key | wg pubkey`. Put only the public key in the inventory.
3. Copy `.sops.yaml.example` to `.sops.yaml` and set the organization's age recipient.
4. Create a plaintext file from `secrets/<environment>/ind1.env.example`, replace every value, then encrypt it:

   ```sh
   sops --encrypt --input-type dotenv --output-type dotenv plaintext.env > secrets/prod/ind1.env
   ```

5. Securely delete `plaintext.env`. Never commit it. Repeat for each cell and environment.
6. Point the three portal DNS records at the cell host. Point each `*-vpn` endpoint at the same host or another routable WireGuard endpoint.

The PostgreSQL password must contain only URL-safe characters because it is embedded in a connection URL. Runtime plaintext is decrypted into `/dev/shm`, consumed by Compose, and removed after the command. Selected variables become process environment variables; secrets are never copied into images or source-controlled plaintext.

## Staging and production

On the target cell host, install the repository's deployment bundle and authenticate Docker to the image registry. Then run one command:

```sh
CELL_ID=ind1 ./cell staging up
CELL_ID=ind1 ./cell prod up
```

Staging uses Let's Encrypt's staging CA; production uses the production CA. Traefik performs HTTP-01 validation and redirects HTTP to HTTPS. Ensure public DNS is correct before `prod up` to avoid issuance failures and rate limits.

Operational commands use the same interface:

```sh
CELL_ID=ind1 ./cell prod status
CELL_ID=ind1 ./cell prod logs
CELL_ID=ind1 ./cell prod validate
CELL_ID=ind1 ./cell prod down
```

`up` configures `wg-cell`, installs the dedicated nftables rules, pulls prebuilt images, runs migrations, and starts the services. It may request `sudo` for WireGuard and nftables. It does not compile source.

## API endpoints

`server1`:

- `GET /healthz`
- `GET /readyz`
- `GET /metrics`
- `GET /api/v1/cell`

`server2`, reachable only inside a cell backend or over WireGuard:

- `GET /healthz`
- `GET /readyz`
- `GET /metrics`
- `GET /internal/v1/info`
- `GET /internal/v1/peers`

WireGuard authenticates cell hosts, but application-level authorization is still required before adding sensitive business endpoints. Do not treat possession of network access as user authorization.

## Production notes

- Back up each cell's `postgres_data` volume and test restores regularly.
- Persist and back up Traefik's `traefik_acme` volume to avoid unnecessary certificate reissuance.
- Rotate database credentials with a planned PostgreSQL role update; changing only the SOPS file does not change the existing database role.
- Monitor `/readyz`, `/metrics`, certificate expiry, WireGuard handshakes, PostgreSQL storage, and migration job results.
- The nftables script owns only the `inet multicell` table and preserves the host's other firewall policy. Integrate equivalent rules into your host firewall manager if it rewrites nftables.
