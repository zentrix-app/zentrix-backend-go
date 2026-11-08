#!/usr/bin/env sh
# Create a verified physical PostgreSQL base backup suitable for PITR.
# Authentication must come from PGPASSFILE, .pgpass, or the runtime secret store.
set -eu

umask 077

: "${PGHOST:?set PGHOST}"
: "${PGPORT:=5432}"
: "${PGUSER:?set PGUSER to a replication-capable role}"
: "${BACKUP_ROOT:?set BACKUP_ROOT to a dedicated backup directory}"
: "${RETENTION_DAYS:=14}"

case "$RETENTION_DAYS" in
  ''|*[!0-9]*) echo "RETENTION_DAYS must be a non-negative integer" >&2; exit 2 ;;
esac
case "$PGPORT" in
  ''|*[!0-9]*) echo "PGPORT must be an integer" >&2; exit 2 ;;
esac

for command in psql pg_basebackup pg_verifybackup; do
  command -v "$command" >/dev/null 2>&1 || {
    echo "required command not found: $command" >&2
    exit 127
  }
done

archive_mode="$(psql -X -Aqt -d postgres -v ON_ERROR_STOP=1 -c "SHOW archive_mode")"
wal_level="$(psql -X -Aqt -d postgres -v ON_ERROR_STOP=1 -c "SHOW wal_level")"
archive_command="$(psql -X -Aqt -d postgres -v ON_ERROR_STOP=1 -c "SHOW archive_command")"
archive_library="$(psql -X -Aqt -d postgres -v ON_ERROR_STOP=1 \
  -c "SELECT COALESCE(current_setting('archive_library', true), '')")"

if [ "$archive_mode" != "on" ] && [ "$archive_mode" != "always" ]; then
  echo "PITR is not ready: archive_mode is $archive_mode" >&2
  exit 1
fi
if [ "$wal_level" = "minimal" ]; then
  echo "PITR is not ready: wal_level is minimal" >&2
  exit 1
fi
if { [ -z "$archive_command" ] || [ "$archive_command" = "(disabled)" ]; } &&
   [ -z "$archive_library" ]; then
  echo "PITR is not ready: no archive_command or archive_library is configured" >&2
  exit 1
fi

mkdir -p "$BACKUP_ROOT"
stamp="$(date -u +%Y%m%dT%H%M%SZ)"
partial="$BACKUP_ROOT/.partial-$stamp-$$"
destination="$BACKUP_ROOT/base-$stamp"

cleanup() {
  if [ -n "${partial:-}" ] && [ -d "$partial" ]; then
    rm -rf "$partial"
  fi
}
trap cleanup EXIT HUP INT TERM

mkdir "$partial"
pg_basebackup \
  --host="$PGHOST" \
  --port="$PGPORT" \
  --username="$PGUSER" \
  --pgdata="$partial" \
  --format=plain \
  --checkpoint=fast \
  --wal-method=stream \
  --manifest-checksums=SHA256 \
  --progress

pg_verifybackup "$partial"
touch "$partial/.zentrix-pitr-backup"
mv "$partial" "$destination"
partial=

# Delete only directories created by this script and older than the policy.
find "$BACKUP_ROOT" -mindepth 2 -maxdepth 2 \
  -name .zentrix-pitr-backup -type f -mtime "+$RETENTION_DAYS" \
  -exec sh -c 'for marker do rm -rf "$(dirname "$marker")"; done' sh {} +

echo "verified base backup created: $destination"
