#!/usr/bin/env bash
# Exits 0 only when a push run of ci.yml succeeded for commit $1, waiting for a run in progress.
# Pull request runs do not count: they may skip the Postgres tests.
# Needs GH_TOKEN (actions: read) and GITHUB_REPOSITORY.
set -euo pipefail

sha="${1:?usage: require_green_ci.sh COMMIT_SHA}"
max_wait="${CI_MAX_WAIT_SECONDS:-1200}"
# A pushed tag starts CI and the deploy together, so the CI run may not be listed yet
start_wait="${CI_START_WAIT_SECONDS:-90}"
interval="${CI_POLL_SECONDS:-20}"

SECONDS=0
while true; do
  runs="$(gh api "repos/${GITHUB_REPOSITORY}/actions/workflows/ci.yml/runs?head_sha=${sha}&event=push&per_page=100" \
    --jq '.workflow_runs[] | "\(if .status == "completed" then .conclusion else "pending" end) \(.html_url)"')"

  if grep '^success ' <<<"$runs"; then
    echo "CI passed for ${sha}."
    exit 0
  fi

  if grep -q '^pending ' <<<"$runs"; then
    limit="$max_wait"
  elif [ -z "$runs" ]; then
    limit="$start_wait"
  else
    echo "::error::CI did not pass for ${sha}. Fix it or re-run it, then deploy again."
    echo "$runs"
    exit 1
  fi

  if [ "$SECONDS" -ge "$limit" ]; then
    if [ -z "$runs" ]; then
      echo "::error::No CI run for ${sha}. Docs-only pushes skip CI; push a v* tag to run CI and deploy."
    else
      echo "::error::CI is still running for ${sha} after ${max_wait}s. Deploy again when it finishes."
      echo "$runs"
    fi
    exit 1
  fi

  echo "Waiting for CI on ${sha} (${SECONDS}s)..."
  sleep "$interval"
done
