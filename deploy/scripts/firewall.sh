#!/bin/sh
set -eu

command -v nft >/dev/null 2>&1 || { echo "nftables is required" >&2; exit 1; }

# This dedicated table protects host-published cell ports. Existing host policy is preserved.
nft delete table inet multicell 2>/dev/null || true
nft add table inet multicell
nft 'add chain inet multicell input { type filter hook input priority -10; policy accept; }'
nft add rule inet multicell input ct state established,related accept
nft add rule inet multicell input iifname lo accept
nft add rule inet multicell input udp dport 51820 accept
nft add rule inet multicell input iifname wg-cell tcp dport 8082 accept
nft add rule inet multicell input tcp dport 8082 drop
nft 'add chain inet multicell forward { type filter hook forward priority -10; policy accept; }'
nft add rule inet multicell forward iifname br-cell-mesh oifname wg-cell ip daddr 10.80.0.0/24 tcp dport 8082 accept
nft add rule inet multicell forward iifname br-cell-mesh ct state established,related accept
nft add rule inet multicell forward iifname br-cell-mesh drop
