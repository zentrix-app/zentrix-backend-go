-- Off: withdrawals do not ask for an identity check until an admin turns it on.
INSERT INTO feature_flags (key, name, description, enabled) VALUES
    ('kyc_required', 'Bắt buộc KYC', 'Chỉ thành viên đã được duyệt hồ sơ KYC mới rút được tiền.', FALSE)
ON CONFLICT (key) DO NOTHING;
