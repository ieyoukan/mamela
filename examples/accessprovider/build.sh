#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../.."
test "$(go env GOVERSION)" = go1.27.3
for item in iam:iam-grant acl:pool-grant; do
  dir="examples/${item%:*}"
  out="$dir/pome"
  GOOS=wasip1 GOARCH=wasm go build -trimpath -buildvcs=false -o "$out/provider.wasm" "./$dir"
  cat > "$out/mamela-provider.toml" <<TOML
provider = "${item#*:}"
version = "0.1.0"
program = "provider.wasm"
sha256 = "$(shasum -a 256 "$out/provider.wasm" | cut -d' ' -f1)"

[catalogs]
${item%:*} = "catalogs/${item%:*}.json"
TOML
  go run ./cmd/mamela provider pome "$out"
done
