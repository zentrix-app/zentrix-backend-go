#!/bin/bash
set -e

# Creates additional microservice databases if they do not exist yet.
for db in "wallet-service" "broker-service" "payout-service" "notification-service"; do
  echo "Checking database: $db"
  psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<-EOSQL
    SELECT 'CREATE DATABASE "$db"'
    WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = '$db')\gexec
EOSQL
done
