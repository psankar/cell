#!/bin/sh
set -eu

for cell in ind1 deu1 usa1; do
  response=$(curl --fail --silent --show-error -H "Host: admin.$cell.localhost" http://127.0.0.1/api/v1/cell)
  printf '%s' "$response" | grep -q "\"cellId\":\"$cell\""
  for portal in admin hub orgs; do
    curl --fail --silent --show-error -H "Host: $portal.$cell.localhost" http://127.0.0.1/ >/dev/null
  done
done

for cell in ind1 deu1 usa1; do
  docker run --rm --network multicell-dev_mesh curlimages/curl:8.14.1 \
    --fail --silent --show-error "http://server2-$cell:8082/internal/v1/peers" >/dev/null
done

if docker run --rm --network multicell-dev_ind1_ingress --entrypoint sh curlimages/curl:8.14.1 \
  -c 'curl --connect-timeout 2 --silent http://server2-ind1:8082/healthz >/dev/null'; then
  echo "Network isolation failure: an ingress-only container reached server2" >&2
  exit 1
fi

echo "Development smoke tests passed"
