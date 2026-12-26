package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/api"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/featureflag"
)

// KYC statuses; NONE is a member without a row.
const (
	KYCNone     = "NONE"
	KYCPending  = "PENDING"
	KYCApproved = "APPROVED"
	KYCRejected = "REJECTED"
)

// Document kinds.
const (
	DocIDFront = "ID_FRONT"
	DocIDBack  = "ID_BACK"
	DocSelfie  = "SELFIE"
)

// Each ciphertext is bound to its field and member, so a value copied to another column or row cannot be opened.
func fieldAAD(field string, member uuid.UUID) []byte {
	return []byte("kyc:" + field + ":" + member.String())
}

func docField(kind string) string { return "document:" + kind }

func (r *Repository) seal(member uuid.UUID, field string, plain []byte) (string, error) {
	if r.cipher == nil {
		return "", errNoCipher
	}
	return r.cipher.EncryptWithAAD(plain, fieldAAD(field, member))
}

func (r *Repository) open(member uuid.UUID, field, enc string) ([]byte, error) {
	if r.cipher == nil {
		return nil, errNoCipher
	}
	plain, err := r.cipher.DecryptWithAAD(enc, fieldAAD(field, member))
	if err != nil {
		return nil, fmt.Errorf("open kyc %s: %w", field, err)
	}
	return plain, nil
}

// KYCStatus is what a member sees of their own check.
type KYCStatus struct {
	Status       string     `json:"status"`
	Required     bool       `json:"required"`
	SubmittedAt  *time.Time `json:"submitted_at"`
	RejectReason string     `json:"reject_reason"`
}

func (r *Repository) KYCStatus(ctx context.Context, tenant, member uuid.UUID) (*KYCStatus, error) {
	out := &KYCStatus{Status: KYCNone}
	var err error
	if out.Required, err = featureflag.Enabled(ctx, r.db, featureflag.KYCRequired, tenant); err != nil {
		return nil, err
	}
	err = r.db.QueryRow(ctx, `SELECT status, submitted_at, reject_reason FROM kyc_profiles WHERE tenant_user_id = $1 AND tenant_id = $2`, member, tenant).
		Scan(&out.Status, &out.SubmittedAt, &out.RejectReason)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("read kyc status: %w", err)
	}
	return out, nil
}

// Document is one image as uploaded.
type Document struct {
	Kind string
	Mime string
	Data []byte
}

// Submission is a complete identity form; it must never be logged.
type Submission struct {
	FullName  string
	BirthDate string
	Country   string
	IDType    string
	IDNumber  string
	Documents []Document
}

// Submit stores a first submission, or replaces a rejected one; any other state is refused.
func (r *Repository) Submit(ctx context.Context, tenant, member uuid.UUID, s Submission) error {
	enc := map[string]string{}
	for field, v := range map[string]string{"full_name": s.FullName, "birth_date": s.BirthDate, "id_number": s.IDNumber} {
		var err error
		if enc[field], err = r.seal(member, field, []byte(v)); err != nil {
			return err
		}
	}
	docs := make([]string, len(s.Documents))
	for i, d := range s.Documents {
		var err error
		if docs[i], err = r.seal(member, docField(d.Kind), d.Data); err != nil {
			return err
		}
	}
	return r.inTx(ctx, func(ctx context.Context) error {
		// The conflict row is locked first, so of two submissions at once only one is stored.
		tag, err := r.q(ctx).Exec(ctx, `
			INSERT INTO kyc_profiles (tenant_user_id, tenant_id, status, full_name_enc, birth_date_enc, country, id_type, id_number_enc)
			VALUES ($1, $2, 'PENDING', $3, $4, $5, $6, $7)
			ON CONFLICT (tenant_user_id) DO UPDATE
			SET status = 'PENDING', full_name_enc = EXCLUDED.full_name_enc, birth_date_enc = EXCLUDED.birth_date_enc, country = EXCLUDED.country,
			    id_type = EXCLUDED.id_type, id_number_enc = EXCLUDED.id_number_enc, submitted_at = NOW(), reviewed_by = NULL, reviewed_at = NULL, reject_reason = ''
			WHERE kyc_profiles.status = 'REJECTED'`,
			member, tenant, enc["full_name"], enc["birth_date"], s.Country, s.IDType, enc["id_number"])
		if err != nil {
			return fmt.Errorf("store kyc profile: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return errKYCState
		}
		if _, err := r.q(ctx).Exec(ctx, `DELETE FROM kyc_documents WHERE tenant_user_id = $1`, member); err != nil {
			return fmt.Errorf("replace kyc documents: %w", err)
		}
		for i, d := range s.Documents {
			if _, err := r.q(ctx).Exec(ctx, `INSERT INTO kyc_documents (tenant_user_id, kind, mime, data_enc) VALUES ($1, $2, $3, $4)`,
				member, d.Kind, d.Mime, docs[i]); err != nil {
				return fmt.Errorf("store kyc document: %w", err)
			}
		}
		return nil
	})
}

// KYCRow is a profile without any identity value.
type KYCRow struct {
	TenantUserID uuid.UUID  `json:"tenant_user_id"`
	TenantID     uuid.UUID  `json:"tenant_id"`
	TenantCode   string     `json:"tenant_code"`
	MemberName   string     `json:"member_name"`
	MemberEmail  string     `json:"member_email"`
	Status       string     `json:"status"`
	Country      string     `json:"country"`
	IDType       string     `json:"id_type"`
	SubmittedAt  time.Time  `json:"submitted_at"`
	ReviewedAt   *time.Time `json:"reviewed_at"`
}

const queryKYC = `SELECT k.tenant_user_id, k.tenant_id, t.code, ` + memberName + `, COALESCE(tu.contact_email, u.email), k.status, k.country, k.id_type, k.submitted_at, k.reviewed_at
	FROM kyc_profiles k JOIN tenants t ON t.id = k.tenant_id JOIN tenant_users tu ON tu.id = k.tenant_user_id JOIN users u ON u.id = tu.user_id`

func scanKYC(row pgx.CollectableRow) (KYCRow, error) {
	var k KYCRow
	err := row.Scan(&k.TenantUserID, &k.TenantID, &k.TenantCode, &k.MemberName, &k.MemberEmail, &k.Status, &k.Country, &k.IDType, &k.SubmittedAt, &k.ReviewedAt)
	return k, err
}

// ListKYC puts waiting profiles first, the longest wait on top, then the newest reviewed ones.
func (r *Repository) ListKYC(ctx context.Context, f Filter) ([]KYCRow, int64, error) {
	const where = ` WHERE ($1::uuid[] IS NULL OR k.tenant_id = ANY($1::uuid[])) AND ($2 = '' OR k.status = $2)`
	list, err := collect(ctx, r, queryKYC+where+`
		ORDER BY k.status <> 'PENDING', CASE WHEN k.status = 'PENDING' THEN k.submitted_at END, k.submitted_at DESC, k.tenant_user_id
		LIMIT $3 OFFSET $4`, []any{f.Tenants, f.Status, f.Limit, f.Offset}, scanKYC)
	if err != nil {
		return nil, 0, err
	}
	var total int64
	err = r.db.QueryRow(ctx, `SELECT COUNT(*) FROM kyc_profiles k`+where, f.Tenants, f.Status).Scan(&total)
	return list, total, err
}

// KYCTenant returns the tenant a profile belongs to, for the caller's scope check.
func (r *Repository) KYCTenant(ctx context.Context, member uuid.UUID) (uuid.UUID, error) {
	id, err := one(ctx, r, `SELECT tenant_id FROM kyc_profiles WHERE tenant_user_id = $1`, []any{member}, pgx.RowTo[uuid.UUID])
	if err != nil {
		return uuid.Nil, err
	}
	return *id, nil
}

// KYCDetail is the decrypted profile; it must never be logged.
type KYCDetail struct {
	KYCRow
	FullName        string   `json:"full_name"`
	BirthDate       string   `json:"birth_date"`
	IDNumber        string   `json:"id_number"`
	RejectReason    string   `json:"reject_reason"`
	ReviewedByEmail *string  `json:"reviewed_by_email"`
	Documents       []string `json:"documents"`
}

// ViewKYC decrypts a profile; nobody reads one without an audit entry.
func (r *Repository) ViewKYC(ctx context.Context, admin, member uuid.UUID) (*KYCDetail, error) {
	out := &KYCDetail{}
	err := r.inTx(ctx, func(ctx context.Context) error {
		row, err := one(ctx, r, queryKYC+` WHERE k.tenant_user_id = $1 FOR SHARE OF k`, []any{member}, scanKYC)
		if err != nil {
			return err
		}
		out.KYCRow = *row
		var name, birth, number string
		if err := r.q(ctx).QueryRow(ctx, `
			SELECT k.full_name_enc, k.birth_date_enc, k.id_number_enc, k.reject_reason, (SELECT a.email FROM admins a WHERE a.id = k.reviewed_by),
			       ARRAY(SELECT d.kind::text FROM kyc_documents d WHERE d.tenant_user_id = k.tenant_user_id ORDER BY array_position(ARRAY['ID_FRONT', 'ID_BACK', 'SELFIE'], d.kind::text))
			FROM kyc_profiles k WHERE k.tenant_user_id = $1`, member).
			Scan(&name, &birth, &number, &out.RejectReason, &out.ReviewedByEmail, &out.Documents); err != nil {
			return fmt.Errorf("read kyc profile: %w", err)
		}
		for _, f := range []struct {
			field, enc string
			dst        *string
		}{{"full_name", name, &out.FullName}, {"birth_date", birth, &out.BirthDate}, {"id_number", number, &out.IDNumber}} {
			plain, err := r.open(member, f.field, f.enc)
			if err != nil {
				return err
			}
			*f.dst = string(plain)
		}
		return r.audit(ctx, admin, row.TenantID, "kyc.view", adminaccess.CategoryKYC, "KYC_PROFILE", member, nil, nil)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ViewDocument decrypts one image, with an audit entry of its own.
func (r *Repository) ViewDocument(ctx context.Context, admin, member uuid.UUID, kind string) (*Document, error) {
	out := &Document{Kind: kind}
	err := r.inTx(ctx, func(ctx context.Context) error {
		var tenant uuid.UUID
		var enc string
		err := r.q(ctx).QueryRow(ctx, `SELECT k.tenant_id, d.mime, d.data_enc FROM kyc_documents d JOIN kyc_profiles k ON k.tenant_user_id = d.tenant_user_id
			WHERE d.tenant_user_id = $1 AND d.kind = $2`, member, kind).Scan(&tenant, &out.Mime, &enc)
		if errors.Is(err, pgx.ErrNoRows) {
			return api.ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read kyc document: %w", err)
		}
		if out.Data, err = r.open(member, docField(kind), enc); err != nil {
			return err
		}
		return r.audit(ctx, admin, tenant, "kyc.document.view", adminaccess.CategoryKYC, "KYC_PROFILE", member, nil, map[string]any{"kind": kind})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ReviewKYC decides the waiting submission sent at submittedAt and tells the member; one replaced since the admin opened it
// is refused. An empty reason approves. The reason stays on the profile only: it is free text about identity papers,
// so neither the audit log nor the notice repeats it.
func (r *Repository) ReviewKYC(ctx context.Context, admin, member uuid.UUID, submittedAt time.Time, reason string) (*KYCRow, error) {
	var out *KYCRow
	status, action := KYCApproved, "kyc.approve"
	title, message := "Hồ sơ KYC đã được duyệt", "Hồ sơ định danh của bạn đã được duyệt."
	if reason != "" {
		status, action = KYCRejected, "kyc.reject"
		title, message = "Hồ sơ KYC chưa được duyệt", "Hồ sơ định danh của bạn chưa được duyệt. Mở mục KYC để xem lý do và gửi lại."
	}
	err := r.inTx(ctx, func(ctx context.Context) error {
		tag, err := r.q(ctx).Exec(ctx, `UPDATE kyc_profiles SET status = $2, reject_reason = $3, reviewed_by = $4, reviewed_at = NOW()
			WHERE tenant_user_id = $1 AND status = 'PENDING' AND submitted_at = $5`, member, status, reason, admin, submittedAt)
		if err != nil {
			return fmt.Errorf("review kyc profile: %w", err)
		}
		if out, err = one(ctx, r, queryKYC+` WHERE k.tenant_user_id = $1`, []any{member}, scanKYC); err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return errKYCState
		}
		if err := r.notify(ctx, contracts.MemberNotice{TenantID: out.TenantID, TenantUserID: member, Kind: contracts.NoticeKYC, Title: title, Message: message}); err != nil {
			return err
		}
		return r.audit(ctx, admin, out.TenantID, action, adminaccess.CategoryKYC, "KYC_PROFILE", member,
			map[string]any{"status": KYCPending}, map[string]any{"status": status})
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
