-- Run by apply-roles.sh with psql 16. One transaction: no service ever sees a moment without its grants.
\getenv app_password DB_APP_PASSWORD
\getenv broker_password DB_BROKER_PASSWORD
\getenv monitor_password DB_MONITOR_PASSWORD
SET client_min_messages = warning;
BEGIN;
SELECT format('CREATE ROLE %I', r) FROM unnest(ARRAY['zentrix_app', 'zentrix_broker', 'zentrix_monitor']) r
WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = r) \gexec
ALTER ROLE zentrix_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD :'app_password';
ALTER ROLE zentrix_broker LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD :'broker_password';
ALTER ROLE zentrix_monitor LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD :'monitor_password';

REVOKE ALL ON ALL TABLES IN SCHEMA public FROM zentrix_app, zentrix_broker, zentrix_monitor;
REVOKE ALL ON ALL SEQUENCES IN SCHEMA public FROM zentrix_app, zentrix_broker, zentrix_monitor;
GRANT USAGE ON SCHEMA public TO zentrix_app, zentrix_broker, zentrix_monitor;

-- The server: all data, but no DDL, no TRUNCATE, and it cannot rewrite the audit log or the migration history.
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO zentrix_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO zentrix_app;
REVOKE UPDATE, DELETE ON admin_audit_logs FROM zentrix_app;
REVOKE INSERT, UPDATE, DELETE ON schema_migrations FROM zentrix_app;

-- broker-svc: what it ingests.
GRANT SELECT, INSERT, UPDATE, DELETE ON broker_clients, trading_accounts, broker_statement_lines, ingest_failures, outbox_messages TO zentrix_broker;
GRANT SELECT, INSERT, UPDATE ON broker_statements, statement_submissions TO zentrix_broker;
GRANT INSERT ON admin_audit_logs TO zentrix_broker;
-- Who may call it and for which broker; never password hashes, 2FA secrets or SSO secrets.
GRANT SELECT (id, email, role, status, all_tenants, sessions_revoked_at) ON admins TO zentrix_broker;
GRANT SELECT (id, code, name, status) ON tenants TO zentrix_broker;
GRANT SELECT ON admin_tenant_scopes, broker_connections, feature_flags, feature_flag_overrides, broker_settlements TO zentrix_broker;
-- Only for deleting test clients of a simulator (BROKER_TEST_CODES). UPDATE (id) is what SELECT ... FOR UPDATE asks for.
GRANT SELECT, DELETE ON tenant_users, users, transactions, commission_transactions, commission_agreements, tree_history, wallet_accounts,
    wallet_ledgers, wallet_adjustments, user_wallets, wallet_otps, withdrawals, payout_transactions, auto_withdraw_configs, kyc_profiles,
    support_tickets, support_messages, notification_preferences, user_notifications, email_logs TO zentrix_broker;
GRANT UPDATE (id) ON tenant_users, transactions TO zentrix_broker;
GRANT UPDATE (held_balance, row_version, updated_at) ON wallet_accounts TO zentrix_broker;
GRANT UPDATE (held_before, held_after) ON wallet_ledgers TO zentrix_broker;

-- postgres-exporter: statistics, no rows.
GRANT pg_monitor TO zentrix_monitor;
COMMIT;
