#!/usr/bin/env bash
# Creates the database roles of the services and grants them what they need. Runs after every migration, so a new table
# is never left without grants. The superuser stays for migrations, backups and the operator.
#
#   apply-roles.sh <postgres container>      # needs DB_APP_PASSWORD, DB_BROKER_PASSWORD and DB_MONITOR_PASSWORD
set -euo pipefail

container="${1:?usage: apply-roles.sh POSTGRES_CONTAINER}"
if [[ -z "${DB_APP_PASSWORD:-}" && -z "${DB_BROKER_PASSWORD:-}" && -z "${DB_MONITOR_PASSWORD:-}" ]]; then
    echo "DB_APP_PASSWORD, DB_BROKER_PASSWORD and DB_MONITOR_PASSWORD are not set: the services keep using the superuser." >&2
    exit 0
fi
: "${DB_APP_PASSWORD:?}" "${DB_BROKER_PASSWORD:?}" "${DB_MONITOR_PASSWORD:?}"
export DB_APP_PASSWORD DB_BROKER_PASSWORD DB_MONITOR_PASSWORD

# Passwords are passed by name, so they never appear in a process list.
docker exec -i -e DB_APP_PASSWORD -e DB_BROKER_PASSWORD -e DB_MONITOR_PASSWORD "${container}" \
    sh -c 'exec psql -X -q -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB"' < "$(dirname "${BASH_SOURCE[0]}")/roles.sql"
echo "Database roles are up to date in ${container}."
