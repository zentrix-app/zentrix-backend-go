-- Local login for the admin app; members, trades and balances come only from the broker (broker-sim).
INSERT INTO admins (id, email, password_hash, role, status)
VALUES ('90000000-0000-0000-0000-000000000001', 'admin@sim.local', '$2a$10$jEhJwk1Wiwua6uDQlUXygucRK.H71Ht1KegBTiRCf8pa5VOxlQoKa', 'SUPER_ADMIN', 'ACTIVE')
ON CONFLICT DO NOTHING;
