#!/bin/sh
# Creates .env with random secrets the first time. It never overwrites an existing .env.
set -eu
[ -f .env ] && exit 0
rand() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }
umask 077
cat > .env <<ENV
# Created by scripts/init-env.sh. These secrets are only for this machine. Do not commit this file.
POSTGRES_PASSWORD=$(rand)
TG_APP_PASSWORD=$(rand)
TG_RELAY_PASSWORD=$(rand)
TG_ADMIN_TOKEN=$(rand)
TG_COMPILER_TOKEN=$(rand)
TG_AGENT_SECRET=$(rand)
ENV
echo "Created .env with new random secrets."
