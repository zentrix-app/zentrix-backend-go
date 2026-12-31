-- The F1 a trade was split under, also when his share was zero. NULL: no F1, the F0 kept everything. A recall repeats its trade's.
ALTER TABLE transactions ADD COLUMN f1_tenant_user_id UUID REFERENCES tenant_users(id);
