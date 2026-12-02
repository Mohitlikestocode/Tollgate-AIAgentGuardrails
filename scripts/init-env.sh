#!/bin/sh
# Creates .env with random secrets the first time. It never overwrites an existing .env.
set -eu
rand() { head -c 24 /dev/urandom | od -An -tx1 | tr -d ' \n'; }
# An older .env only gets the one secret added later. Nothing else is touched.
if [ -f .env ]; then
  grep -q '^TG_JUDGE_TOKEN=' .env || echo "TG_JUDGE_TOKEN=$(rand)" >> .env
  grep -q '^TG_CLICKHOUSE_PASSWORD=' .env || echo "TG_CLICKHOUSE_PASSWORD=$(rand)" >> .env
  grep -q '^TG_CLASSIFIER_TOKEN=' .env || echo "TG_CLASSIFIER_TOKEN=$(rand)" >> .env
  grep -q '^TG_RANKER_TOKEN=' .env || echo "TG_RANKER_TOKEN=$(rand)" >> .env
  exit 0
fi
umask 077
cat > .env <<ENV
# Created by scripts/init-env.sh. These secrets are only for this machine. Do not commit this file.
POSTGRES_PASSWORD=$(rand)
TG_APP_PASSWORD=$(rand)
TG_RELAY_PASSWORD=$(rand)
TG_ADMIN_TOKEN=$(rand)
TG_COMPILER_TOKEN=$(rand)
TG_AGENT_SECRET=$(rand)
TG_JUDGE_TOKEN=$(rand)
TG_CLICKHOUSE_PASSWORD=$(rand)
TG_CLASSIFIER_TOKEN=$(rand)
TG_RANKER_TOKEN=$(rand)
ENV
echo "Created .env with new random secrets."
