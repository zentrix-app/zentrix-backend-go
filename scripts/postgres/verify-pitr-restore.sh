#!/usr/bin/env sh
# Restore a physical backup into a disposable, isolated PostgreSQL instance.
# Run as an unprivileged OS user with the same PostgreSQL major version.
set -eu

umask 077

: "${BACKUP_DIR:?set BACKUP_DIR to a pg_basebackup directory}"
: "${WAL_ARCHIVE_DIR:?set WAL_ARCHIVE_DIR to the WAL archive}"
: "${VERIFY_ROOT:?set VERIFY_ROOT to disposable storage}"
: "${VERIFY_PORT:=55432}"
: "${RECOVERY_TARGET_TIME:=}"
: "${VERIFY_TIMEOUT_SECONDS:=300}"
: "${KEEP_VERIFY_DATA:=0}"

for command in pg_ctl pg_isready psql pg_verifybackup; do
  command -v "$command" >/dev/null 2>&1 || {
    echo "required command not found: $command" >&2
    exit 127
  }
done

[ -f "$BACKUP_DIR/backup_manifest" ] || {
  echo "backup_manifest not found in BACKUP_DIR" >&2
  exit 2
}
[ -d "$WAL_ARCHIVE_DIR" ] || {
  echo "WAL_ARCHIVE_DIR is not a directory" >&2
  exit 2
}
if [ -d "$BACKUP_DIR/pg_tblspc" ] &&
   find "$BACKUP_DIR/pg_tblspc" -type l -print -quit | grep -q .; then
  echo "external tablespaces are not supported by this isolated verifier" >&2
  exit 2
fi

# Keep restore_command generation unambiguous and resistant to shell injection.
case "$WAL_ARCHIVE_DIR" in
  *[!A-Za-z0-9_./:-]*) echo "WAL_ARCHIVE_DIR contains unsupported characters" >&2; exit 2 ;;
esac
case "$RECOVERY_TARGET_TIME" in
  *[!0-9TtZz+.:,\ -]*) echo "RECOVERY_TARGET_TIME contains unsupported characters" >&2; exit 2 ;;
esac
case "$VERIFY_PORT:$VERIFY_TIMEOUT_SECONDS" in
  *[!0-9:]*|:*|*:) echo "VERIFY_PORT and VERIFY_TIMEOUT_SECONDS must be integers" >&2; exit 2 ;;
esac

mkdir -p "$VERIFY_ROOT"
work_dir="$(mktemp -d "$VERIFY_ROOT/restore-verify.XXXXXX")"
data_dir="$work_dir/data"
socket_dir="$work_dir/socket"
mkdir "$data_dir" "$socket_dir"
started=0

cleanup() {
  if [ "$started" -eq 1 ]; then
    pg_ctl -D "$data_dir" -m immediate -w stop >/dev/null 2>&1 || true
  fi
  if [ "$KEEP_VERIFY_DATA" != "1" ]; then
    rm -rf "$work_dir"
  else
    echo "verification data retained at: $work_dir"
  fi
}
trap cleanup EXIT HUP INT TERM

pg_verifybackup "$BACKUP_DIR"
cp -a "$BACKUP_DIR/." "$data_dir/"
chmod 700 "$data_dir"

cat >>"$data_dir/postgresql.auto.conf" <<EOF
restore_command = 'cp "$WAL_ARCHIVE_DIR/%f" "%p"'
recovery_target_action = 'pause'
EOF
if [ -n "$RECOVERY_TARGET_TIME" ]; then
  printf "recovery_target_time = '%s'\n" "$RECOVERY_TARGET_TIME" \
    >>"$data_dir/postgresql.auto.conf"
fi
touch "$data_dir/recovery.signal"

pg_ctl -D "$data_dir" \
  -o "-p $VERIFY_PORT -k $socket_dir -c listen_addresses=''" \
  -w start
started=1

pg_isready -h "$socket_dir" -p "$VERIFY_PORT" -d postgres
if [ -n "$RECOVERY_TARGET_TIME" ]; then
  elapsed=0
  while [ "$elapsed" -lt "$VERIFY_TIMEOUT_SECONDS" ]; do
    paused="$(psql -X -Aqt -h "$socket_dir" -p "$VERIFY_PORT" -d postgres \
      -v ON_ERROR_STOP=1 -c "SELECT pg_is_wal_replay_paused()")"
    [ "$paused" = "t" ] && break
    sleep 1
    elapsed=$((elapsed + 1))
  done
  if [ "$elapsed" -ge "$VERIFY_TIMEOUT_SECONDS" ]; then
    echo "recovery target was not reached before verification timeout" >&2
    exit 1
  fi
fi
psql -X -h "$socket_dir" -p "$VERIFY_PORT" -d postgres \
  -v ON_ERROR_STOP=1 \
  -c "SELECT current_timestamp AS verified_at,
             pg_is_in_recovery() AS recovery_mode,
             current_setting('server_version') AS server_version;"
psql -X -h "$socket_dir" -p "$VERIFY_PORT" -d postgres \
  -v ON_ERROR_STOP=1 \
  -c "SELECT datname FROM pg_database WHERE datallowconn ORDER BY datname;"

echo "PITR restore verification succeeded"
