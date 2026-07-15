#!/bin/sh
set -eu

cell_id=${1:?cell id is required}
inventory=${2:?inventory path is required}
runtime_env=${3:?runtime env path is required}
output=${4:?output path is required}

private_key=$(awk -F= '$1 == "WIREGUARD_PRIVATE_KEY" {sub(/^[^=]*=/, ""); print; exit}' "$runtime_env")
[ -n "$private_key" ] || { echo "WIREGUARD_PRIVATE_KEY is missing" >&2; exit 1; }
own_line=$(awk -F, -v id="$cell_id" '$1 == id {print; exit}' "$inventory")
IFS=, read -r _ own_address _rest <<EOF
$own_line
EOF

umask 077
cat > "$output" <<EOF
[Interface]
PrivateKey = $private_key
Address = $own_address
ListenPort = 51820
EOF

while IFS=, read -r peer_id peer_address peer_endpoint peer_public_key _rest; do
  case "$peer_id" in ""|\#*) continue ;; esac
  [ "$peer_id" = "$cell_id" ] && continue
  cat >> "$output" <<EOF

# $peer_id
[Peer]
PublicKey = $peer_public_key
AllowedIPs = $peer_address
Endpoint = $peer_endpoint
PersistentKeepalive = 25
EOF
done < "$inventory"
