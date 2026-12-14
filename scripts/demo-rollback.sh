#!/bin/sh
# Runs examples/rollback-demo against the stack from `make up` and `make demo`. See docs/demo.md.
# It uses Go if you have it, and a container if you do not.
set -eu
[ -f .env ] || { echo "Run make up and make demo first."; exit 1; }
if command -v go >/dev/null 2>&1; then
  exec go run ./examples/rollback-demo
fi
exec docker compose --env-file .env -f deploy/compose/docker-compose.yml run --rm --build -T --no-deps rollback-demo
