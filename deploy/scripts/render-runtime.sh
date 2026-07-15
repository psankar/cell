#!/bin/sh
set -eu

environment=${1:?environment is required}
cell_id=${2:?cell id is required}
root=${3:?repository root is required}
runtime_dir=${4:?runtime directory is required}
inventory="$root/config/cells.csv"
encrypted_secrets="$root/secrets/$environment/$cell_id.env"

command -v sops >/dev/null 2>&1 || { echo "sops is required" >&2; exit 1; }
[ -f "$inventory" ] || { echo "Missing $inventory; copy and edit config/cells.csv.example" >&2; exit 1; }
[ -f "$encrypted_secrets" ] || { echo "Missing encrypted secrets: $encrypted_secrets" >&2; exit 1; }

line=$(awk -F, -v id="$cell_id" '$1 == id {print; exit}' "$inventory")
[ -n "$line" ] || { echo "Cell $cell_id is not present in $inventory" >&2; exit 1; }
IFS=, read -r found_cell wg_address wg_endpoint wg_public_key admin_host hub_host orgs_host <<EOF
$line
EOF

case "$wg_endpoint:$wg_public_key" in
  *example.invalid*|*REPLACE_WITH*) echo "Inventory contains placeholder WireGuard values for $cell_id" >&2; exit 1 ;;
esac

mkdir -p "$runtime_dir"
chmod 700 "$runtime_dir"
runtime_env="$runtime_dir/runtime.env"
umask 077
sops --decrypt --input-type dotenv --output-type dotenv "$encrypted_secrets" > "$runtime_env"

postgres_password=$(awk -F= '$1 == "POSTGRES_PASSWORD" {sub(/^[^=]*=/, ""); print; exit}' "$runtime_env")
[ -n "$postgres_password" ] || { echo "POSTGRES_PASSWORD is missing" >&2; exit 1; }
case "$postgres_password" in *[!A-Za-z0-9._~-]*) echo "POSTGRES_PASSWORD must be URL-safe" >&2; exit 1 ;; esac

peer_urls=""
while IFS=, read -r peer_id peer_address _rest; do
  case "$peer_id" in ""|\#*) continue ;; esac
  [ "$peer_id" = "$cell_id" ] && continue
  peer_ip=${peer_address%/*}
  [ -n "$peer_urls" ] && peer_urls="$peer_urls,"
  peer_urls="${peer_urls}http://${peer_ip}:8082"
done < "$inventory"

case "$environment" in
  prod) acme_ca="https://acme-v02.api.letsencrypt.org/directory" ;;
  staging) acme_ca="https://acme-staging-v02.api.letsencrypt.org/directory" ;;
  *) echo "Only staging and prod are supported" >&2; exit 1 ;;
esac

cat >> "$runtime_env" <<EOF
APP_ENV=$environment
CELL_ID=$cell_id
COMPOSE_PROJECT_NAME=multicell-$environment-$cell_id
WG_LISTEN_ADDRESS=${wg_address%/*}
DATABASE_URL=postgres://cell:${postgres_password}@postgres:5432/cell?sslmode=disable
INTERNAL_SERVER2_URLS=$peer_urls
ADMIN_HOST=$admin_host
HUB_HOST=$hub_host
ORGS_HOST=$orgs_host
ACME_CA_SERVER=$acme_ca
TRAEFIK_DYNAMIC_FILE=$runtime_dir/traefik-dynamic.yml
EOF

cat > "$runtime_dir/traefik-dynamic.yml" <<EOF
http:
  middlewares:
    security-headers:
      headers:
        contentTypeNosniff: true
        referrerPolicy: no-referrer
        stsSeconds: 31536000
        stsIncludeSubdomains: true
    compression:
      compress: {}
  routers:
    api:
      rule: "(Host(\`$admin_host\`) || Host(\`$hub_host\`) || Host(\`$orgs_host\`)) && PathPrefix(\`/api\`)"
      priority: 100
      entryPoints: [websecure]
      middlewares: [security-headers, compression]
      service: server1
      tls: { certResolver: letsencrypt }
    admin:
      rule: "Host(\`$admin_host\`)"
      entryPoints: [websecure]
      middlewares: [security-headers, compression]
      service: admin-portal
      tls: { certResolver: letsencrypt }
    hub:
      rule: "Host(\`$hub_host\`)"
      entryPoints: [websecure]
      middlewares: [security-headers, compression]
      service: hub-portal
      tls: { certResolver: letsencrypt }
    orgs:
      rule: "Host(\`$orgs_host\`)"
      entryPoints: [websecure]
      middlewares: [security-headers, compression]
      service: orgs-portal
      tls: { certResolver: letsencrypt }
  services:
    server1:
      loadBalancer: { servers: [{ url: "http://server1:8081" }] }
    admin-portal:
      loadBalancer: { servers: [{ url: "http://admin-portal:8080" }] }
    hub-portal:
      loadBalancer: { servers: [{ url: "http://hub-portal:8080" }] }
    orgs-portal:
      loadBalancer: { servers: [{ url: "http://orgs-portal:8080" }] }
EOF

printf '%s\n' "$runtime_env"
