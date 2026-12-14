#!/bin/sh
# Sets up the demo on top of `make up`:
#   1. applies the example rules and publishes them to prod, watched only (observe mode)
#   2. makes an SDK key and writes the gateway's config
#   3. starts the gateway
# Needs Docker. It runs the tg CLI with Go if you have it, and in a container if you do not.
set -eu

[ -f .env ] || { echo "Run make up first."; exit 1; }
. ./.env
API="http://127.0.0.1:${POLICY_API_PORT:-8080}"
GW_DIR=deploy/compose/gateway
export TG_URL="$API" TG_TOKEN="$TG_ADMIN_TOKEN"
if command -v go >/dev/null 2>&1; then
  tg() { go run ./cli/cmd/tg "$@"; }
  POLICIES=examples/policies
else
  tg() { docker compose --env-file .env -f deploy/compose/docker-compose.yml run --rm --build -T --no-deps tg "$@"; }
  POLICIES=/policies
fi

echo "1/4  Applying the example rules..."
tg policy apply "$POLICIES"
echo "2/4  Publishing to support/prod. Every rule starts watched only, so nothing is blocked yet."
tg publish -project support -env prod

echo "3/4  Making an SDK key for the gateway..."
OUT=$(tg keys create -project support -env prod -name demo-gateway)
KEY=$(echo "$OUT" | sed -n 's/.*TG_SDK_KEY=\(.*\)/\1/p')
TENANT=$(echo "$OUT" | sed -n 's/.*tenant id: *\(.*\)/\1/p')
ENVID=$(echo "$OUT" | sed -n 's/.*environment id: *\(.*\)/\1/p')
[ -n "$KEY" ] && [ -n "$TENANT" ] && [ -n "$ENVID" ] || { echo "Could not read the key from: $OUT"; exit 1; }

mkdir -p "$GW_DIR"
umask 077
printf 'TG_SDK_KEY=%s\n' "$KEY" > "$GW_DIR/gateway.env"
# The key comes back inside JSON with \n escapes. printf %b turns them into real line breaks on every platform.
PEM=$(curl -fsS "http://127.0.0.1:${COMPILER_PORT:-8081}/v1/public-key" | sed -n 's/.*"publicKeyPem":"\([^"]*\)".*/\1/p')
[ -n "$PEM" ] || { echo "Could not read the compiler's public key. Is the compiler running?"; exit 1; }
printf '%b' "$PEM" > "$GW_DIR/compiler-public.pem"
cat > "$GW_DIR/gateway.json" <<JSON
{
  "listen": "0.0.0.0:8083",
  "relayUrl": "http://relay:8082",
  "tenantId": "$TENANT",
  "environmentId": "$ENVID",
  "publicKeyFile": "/etc/tollgate/compiler-public.pem",
  "cachePath": "/data/bundle-cache.json",
  "servers": {
    "toolbox": {
      "url": "http://toolbox:9000/mcp",
      "toolGroups": { "records.delete": ["destructive"] }
    }
  }
}
JSON
# The gateway runs as its own user and reads these two. Neither holds a secret; the key stays in gateway.env.
chmod 644 "$GW_DIR/compiler-public.pem" "$GW_DIR/gateway.json"

echo "4/4  Starting the gateway..."
docker compose --env-file .env -f deploy/compose/docker-compose.yml --profile gateway up -d --wait gateway

cat <<DONE

Ready. Agents use the gateway at http://127.0.0.1:${GATEWAY_PORT:-8083}/mcp/toolbox

See a mistaken rule change caught and undone:
  sh scripts/demo-rollback.sh

The rest needs Go.

Try the example agent (it watches first, nothing is blocked):
  go run ./examples/agent

Then turn enforcement on and run it again:
  go run ./cli/cmd/tg publish -project support -env prod -enforce pii-outbound-email,pii-in-results,refund-limit,no-secrets-from-web
  go run ./examples/agent

Watch the decisions as they happen:
  go run ./cli/cmd/tg tail -project support -env prod

(set TG_URL=$API and TG_TOKEN from .env first, or run: . ./.env && export TG_URL=$API TG_TOKEN=\$TG_ADMIN_TOKEN)
DONE
