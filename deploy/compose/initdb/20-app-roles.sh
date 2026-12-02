#!/bin/sh
# Dev only. Creates the database roles Tollgate runs as, with passwords taken from the environment.
#
#   tollgate_app    owns the schema and is what policy-api connects as. It is not a superuser, so
#                   row-level security applies to it.
#   tg_relay        the relay's narrow role (migration 0003, ADR 0011). It cannot log in.
#   tollgate_relay  the relay's login. A member of tg_relay. The app role must never be one.
#
# In production, create these yourself with your own passwords and a secret store.
set -eu

psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<SQL
CREATE ROLE tollgate_app LOGIN PASSWORD '${TG_APP_PASSWORD:?set TG_APP_PASSWORD}' NOSUPERUSER NOBYPASSRLS;
CREATE ROLE tollgate_relay LOGIN PASSWORD '${TG_RELAY_PASSWORD:?set TG_RELAY_PASSWORD}' NOSUPERUSER NOBYPASSRLS;
DO \$\$ BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'tg_relay') THEN
    CREATE ROLE tg_relay NOLOGIN NOSUPERUSER NOBYPASSRLS;
  END IF;
END \$\$;
GRANT tg_relay TO tollgate_relay;
ALTER DATABASE ${POSTGRES_DB} OWNER TO tollgate_app;
SQL
