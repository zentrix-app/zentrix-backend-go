#!/usr/bin/env bash
# Encrypts a database dump and uploads it to Cloudflare R2.
# Only the public key lives on the server, so neither the server nor the bucket can decrypt what was uploaded.
set -euo pipefail

dump_file="${1:?usage: backup-offsite.sh DUMP_FILE}"
: "${BACKUP_R2_ENDPOINT:?}" "${BACKUP_R2_BUCKET:?}" "${BACKUP_R2_ACCESS_KEY_ID:?}" "${BACKUP_R2_SECRET_ACCESS_KEY:?}"
public_key="${BACKUP_GPG_PUBLIC_KEY_FILE:-.keys/backup_public.asc}"
rclone_image="rclone/rclone:1.76.1@sha256:62dae32d3bf7a5d665b6bdb184ae8a154f94a4ef3481de0172d9f25768166134"

[[ -s "${dump_file}" ]] || { echo "Dump is missing or empty: ${dump_file}" >&2; exit 1; }
[[ -s "${public_key}" ]] || { echo "Backup public key is missing: ${public_key}" >&2; exit 1; }

umask 077
work_dir="$(mktemp -d)"
trap 'rm -rf "${work_dir}"' EXIT
mkdir "${work_dir}/gnupg" "${work_dir}/out"
encrypted="$(basename "${dump_file}").gpg"

# pg_dump's custom format is already compressed
gpg --homedir "${work_dir}/gnupg" --batch --quiet --trust-model always --compress-algo none \
    --recipient-file "${public_key}" --output "${work_dir}/out/${encrypted}" --encrypt "${dump_file}"

export RCLONE_CONFIG_R2_TYPE=s3 RCLONE_CONFIG_R2_PROVIDER=Cloudflare RCLONE_CONFIG_R2_REGION=auto
# A token limited to objects cannot check or create the bucket
export RCLONE_CONFIG_R2_NO_CHECK_BUCKET=true
export RCLONE_CONFIG_R2_ENDPOINT="${BACKUP_R2_ENDPOINT}"
export RCLONE_CONFIG_R2_ACCESS_KEY_ID="${BACKUP_R2_ACCESS_KEY_ID}"
export RCLONE_CONFIG_R2_SECRET_ACCESS_KEY="${BACKUP_R2_SECRET_ACCESS_KEY}"

# rclone compares checksums after the upload. Secrets are passed by name, so they never appear in a process list.
timeout --kill-after=10 180 docker run --rm --user "$(id -u):$(id -g)" \
    -e RCLONE_CONFIG_R2_TYPE -e RCLONE_CONFIG_R2_PROVIDER -e RCLONE_CONFIG_R2_REGION -e RCLONE_CONFIG_R2_NO_CHECK_BUCKET \
    -e RCLONE_CONFIG_R2_ENDPOINT -e RCLONE_CONFIG_R2_ACCESS_KEY_ID -e RCLONE_CONFIG_R2_SECRET_ACCESS_KEY \
    -v "${work_dir}/out:/backup:ro" "${rclone_image}" \
    copyto "/backup/${encrypted}" "r2:${BACKUP_R2_BUCKET}/production/${encrypted}" \
    --config /dev/null --contimeout 15s --retries 3 --low-level-retries 2 --stats 0
