#!/bin/sh
set -eu

found=0
for file in secrets/staging/*.env secrets/prod/*.env; do
  [ -e "$file" ] || continue
  found=1
  if ! grep -q 'ENC\[AES256_GCM' "$file"; then
    echo "Refusing plaintext or invalid secret file: $file" >&2
    exit 1
  fi
done

if [ "$found" -eq 0 ]; then
  echo "No encrypted deployment secret files are present; examples only"
fi
