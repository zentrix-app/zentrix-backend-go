#!/bin/bash
set -e

# Initializes extensions on the primary database ($POSTGRES_DB)
echo "Initializing database: $POSTGRES_DB"
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<-EOSQL
  CREATE EXTENSION IF NOT EXISTS pgcrypto;
EOSQL
