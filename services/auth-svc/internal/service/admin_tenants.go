package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/adminaccess"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/netguard"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/dto"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/entity"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/repository"
	"github.com/zentrix-app/zentrix-backend-go/services/auth-svc/internal/sso"
)

// AAD prefixes shared with broker-svc, which decrypts these values.
const (
	webhookSecretAADPrefix  = "broker.webhook_secret:"
	statementTokenAADPrefix = "broker.statement_token:"

	// webhookPathPrefix is the broker-svc route that receives this tenant's trades.
	webhookPathPrefix = "/api/v1/brokers/webhooks/"

	// reservedTenantCode is a route of the admin UI (/tenants/new).
	reservedTenantCode = "new"

	maxTenantName  = 200
	maxSSOField    = 255
	maxURL         = 500
	maxSecret      = 4096
	webhookKeySize = 32
)

var tenantCodePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,49}$`)

type tenantAudit struct {
	Code             string `json:"code"`
	Name             string `json:"name"`
	Status           string `json:"status"`
	SSOIssuer        string `json:"sso_issuer"`
	SSOClientID      string `json:"sso_client_id"`
	HasSSOSecret     bool   `json:"has_sso_secret"`
	BillingEmail     string `json:"billing_email"`
	SSOSecretChanged bool   `json:"sso_secret_changed,omitempty"`
	SessionsRevoked  bool   `json:"sessions_revoked,omitempty"`
}

func auditTenant(t *entity.Tenant) tenantAudit {
	return tenantAudit{Code: t.Code, Name: t.Name, Status: t.Status, SSOIssuer: t.SsoIssuer,
		SSOClientID: t.SsoClientID, HasSSOSecret: t.SsoClientSecretEnc != "", BillingEmail: t.BillingEmail}
}

func tenantSSO(t *entity.Tenant) dto.TenantSSO {
	return dto.TenantSSO{Issuer: t.SsoIssuer, ClientID: t.SsoClientID, HasSecret: t.SsoClientSecretEnc != ""}
}

func tenantResponse(t *entity.Tenant) *dto.TenantResponse {
	return &dto.TenantResponse{ID: t.ID, Code: t.Code, Name: t.Name, Status: t.Status, SSO: tenantSSO(t), BillingEmail: t.BillingEmail,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
}

// ssoIssuer accepts an empty value, which removes the issuer.
func (s *AdminOps) ssoIssuer(ctx context.Context, v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	if strings.Contains(v, "?") {
		return "", adminErr(KindRule, "sso_issuer must not contain a query")
	}
	return v, s.checkURL(ctx, "sso_issuer", v, maxSSOField)
}

// cleanSecret refuses blank input, which would otherwise be trimmed to "" and clear the stored secret.
func cleanSecret(field, v string) (string, error) {
	if v != "" && strings.TrimSpace(v) == "" {
		return "", adminErr(KindRule, "%s must not be only spaces; send an empty string to clear it", field)
	}
	return cleanText(field, v, 0, maxSecret)
}

func (s *AdminOps) ssoSecret(v string) (string, error) {
	v, err := cleanSecret("sso_client_secret", v)
	if err != nil || v == "" {
		return "", err
	}
	return s.encrypt(v, string(sso.ClientSecretAAD))
}

func (s *AdminOps) CreateTenant(ctx context.Context, actor uuid.UUID, req *dto.CreateTenantRequest) (*dto.TenantResponse, error) {
	t := &entity.Tenant{ID: uuid.New(), Code: req.Code, Status: entity.TenantStatusSuspended}
	if !tenantCodePattern.MatchString(t.Code) {
		return nil, adminErr(KindInvalid, "code must match %s", tenantCodePattern)
	}
	if t.Code == reservedTenantCode {
		return nil, adminErr(KindInvalid, "code %q is reserved", t.Code)
	}
	var err error
	if t.Name, err = cleanText("name", req.Name, 1, maxTenantName); err != nil {
		return nil, err
	}
	if t.SsoClientID, err = cleanText("sso_client_id", req.SSOClientID, 0, maxSSOField); err != nil {
		return nil, err
	}
	if t.SsoIssuer, err = s.ssoIssuer(ctx, req.SSOIssuer); err != nil {
		return nil, err
	}
	if t.SsoClientSecretEnc, err = s.ssoSecret(req.SSOClientSecret); err != nil {
		return nil, s.fail(ctx, "encrypt sso secret", err)
	}

	err = s.repo.InTx(ctx, func(ctx context.Context) error {
		if err := s.repo.CreateTenant(ctx, t); err != nil {
			if errors.Is(err, repository.ErrDuplicate) {
				return adminErr(KindConflict, "tenant code %q already exists", t.Code)
			}
			return err
		}
		return s.record(ctx, adminaccess.Entry{AdminID: actor, Action: "tenant.create", Category: adminaccess.CategoryTenant,
			TenantID: tenantRef(t.ID), TargetType: "TENANT", TargetID: t.ID.String(), NewValue: auditTenant(t)})
	})
	if err != nil {
		return nil, s.fail(ctx, "create tenant", err)
	}
	return tenantResponse(t), nil
}

// cleanTenantUpdate validates the fields that are present and returns them as they are stored: trimmed, the secret encrypted.
func (s *AdminOps) cleanTenantUpdate(ctx context.Context, req dto.UpdateTenantRequest) (*dto.UpdateTenantRequest, error) {
	if req == (dto.UpdateTenantRequest{}) {
		return nil, errNothingToDo
	}
	if req.Name != nil {
		name, err := cleanText("name", *req.Name, 1, maxTenantName)
		if err != nil {
			return nil, err
		}
		req.Name = &name
	}
	if req.Status != nil {
		switch *req.Status {
		case entity.TenantStatusActive, entity.TenantStatusSuspended, entity.TenantStatusDisabled:
		default:
			return nil, adminErr(KindInvalid, "status must be ACTIVE, SUSPENDED or DISABLED")
		}
	}
	if req.BillingEmail != nil {
		email := strings.TrimSpace(*req.BillingEmail)
		if email != "" && !validEmail(email) {
			return nil, adminErr(KindInvalid, "billing_email is not valid")
		}
		req.BillingEmail = &email
	}
	if req.SSOClientID != nil {
		clientID, err := cleanText("sso_client_id", *req.SSOClientID, 0, maxSSOField)
		if err != nil {
			return nil, err
		}
		req.SSOClientID = &clientID
	}
	if req.SSOIssuer != nil {
		issuer, err := s.ssoIssuer(ctx, *req.SSOIssuer)
		if err != nil {
			return nil, err
		}
		req.SSOIssuer = &issuer
	}
	if req.SSOClientSecret != nil {
		secretEnc, err := s.ssoSecret(*req.SSOClientSecret)
		if err != nil {
			return nil, s.fail(ctx, "encrypt sso secret", err)
		}
		req.SSOClientSecret = &secretEnc
	}
	return &req, nil
}

func setIfPresent(dst, v *string) {
	if v != nil {
		*dst = *v
	}
}

func (s *AdminOps) UpdateTenant(ctx context.Context, actor, id uuid.UUID, in *dto.UpdateTenantRequest) (*dto.TenantResponse, error) {
	req, err := s.cleanTenantUpdate(ctx, *in)
	if err != nil {
		return nil, err
	}

	var t *entity.Tenant
	err = s.repo.InTx(ctx, func(ctx context.Context) error {
		var err error
		lock := repository.LockRow
		if req.SSOIssuer != nil {
			lock = repository.LockMembers
		}
		if t, err = s.repo.FindTenant(ctx, id, lock); err != nil {
			return err
		}
		before, oldClientID := auditTenant(t), t.SsoClientID
		issuerChanged := req.SSOIssuer != nil && *req.SSOIssuer != t.SsoIssuer
		if issuerChanged {
			// Members are matched by the provider's sub, which means nothing at another provider.
			hasMembers, err := s.repo.HasMembers(ctx, id)
			if err != nil {
				return err
			}
			if hasMembers {
				return adminErr(KindConflict, "sso_issuer cannot change while the tenant has members: the new provider could sign in as them")
			}
			if t.SsoClientSecretEnc != "" && req.SSOClientSecret == nil {
				return adminErr(KindRule, "changing sso_issuer needs sso_client_secret in the same request (an empty string for a public client)")
			}
		}
		setIfPresent(&t.Name, req.Name)
		setIfPresent(&t.Status, req.Status)
		setIfPresent(&t.BillingEmail, req.BillingEmail)
		setIfPresent(&t.SsoIssuer, req.SSOIssuer)
		setIfPresent(&t.SsoClientID, req.SSOClientID)
		setIfPresent(&t.SsoClientSecretEnc, req.SSOClientSecret)
		sessionsRevoked := issuerChanged || t.SsoClientID != oldClientID
		if sessionsRevoked {
			now := time.Now()
			t.SessionsRevokedAt = &now
		}
		if t.Status == entity.TenantStatusActive {
			// The secret is optional: a broker may register Zentrix as a public PKCE client.
			if t.SsoIssuer == "" || t.SsoClientID == "" {
				return adminErr(KindRule, "an ACTIVE tenant needs sso_issuer and sso_client_id")
			}
			if before.Status != entity.TenantStatusActive {
				if _, err := netguard.CheckURL(t.SsoIssuer, s.allowPrivate); err != nil {
					return adminErr(KindRule, "sso_issuer %s", err)
				}
			}
			if before.Status != entity.TenantStatusActive || before.SSOIssuer == "" || before.SSOClientID == "" {
				active, err := s.repo.LockActivations(ctx)
				if err != nil {
					return err
				}
				if others := s.auth.ssoClient.SharedWith(t.Code, active); len(others) > 0 {
					return adminErr(KindRule, "active tenant %s uses the same SSO callback: reserve a callback for one of them in AUTH_SSO_REDIRECT_URIS (code=https://...)", strings.Join(others, ", "))
				}
			}
		}
		if err := s.repo.UpdateTenant(ctx, t); err != nil {
			return err
		}
		after := auditTenant(t)
		after.SSOSecretChanged = req.SSOClientSecret != nil
		after.SessionsRevoked = sessionsRevoked
		return s.record(ctx, adminaccess.Entry{AdminID: actor, Action: "tenant.update", Category: adminaccess.CategoryTenant,
			TenantID: tenantRef(id), TargetType: "TENANT", TargetID: id.String(), OldValue: before, NewValue: after})
	})
	if err != nil {
		return nil, s.fail(ctx, "update tenant", err)
	}
	return tenantResponse(t), nil
}

func deref(v *string) string {
	if v == nil {
		return ""
	}
	return *v
}

func (s *AdminOps) connectionResponse(t *entity.Tenant, c *repository.BrokerConnection, sharedWith []string) *dto.TenantConnectionResponse {
	res := &dto.TenantConnectionResponse{
		SSO: dto.ConnectionSSO{TenantSSO: tenantSSO(t), RedirectURIs: s.auth.ssoClient.Callbacks(t.Code),
			RedirectSharedWith: append([]string{}, sharedWith...)},
		Webhook: dto.ConnectionWebhook{URLPath: webhookPathPrefix + strings.ToLower(t.Code)},
		Enabled: true,
	}
	if c != nil {
		res.Webhook.HasSecret = deref(c.WebhookSecretEnc) != ""
		res.Statement = dto.ConnectionStatement{URL: deref(c.StatementURL), HasToken: deref(c.StatementTokenEnc) != ""}
		res.Enabled = c.Enabled
		res.UpdatedAt = &c.UpdatedAt
	}
	return res
}

// callbackSharedWith returns the active tenants whose callback t would use as well.
func (s *AdminOps) callbackSharedWith(ctx context.Context, t *entity.Tenant) ([]string, error) {
	active, err := s.auth.tenantRepo.ActiveSSOCodes(ctx)
	if err != nil {
		return nil, err
	}
	return s.auth.ssoClient.SharedWith(t.Code, active), nil
}

// CheckSSO tests the saved SSO settings against the broker's provider, without signing anybody in.
func (s *AdminOps) CheckSSO(ctx context.Context, id uuid.UUID) (*dto.SSOCheckResponse, error) {
	t, err := s.repo.FindTenant(ctx, id, repository.NoLock)
	if err != nil {
		return nil, s.fail(ctx, "find tenant", err)
	}
	if t.SsoIssuer == "" || t.SsoClientID == "" {
		return nil, adminErr(KindRule, "save sso_issuer and sso_client_id before testing them")
	}
	client, err := s.auth.ssoClientOf(ctx, t)
	if err != nil {
		return nil, err
	}
	result, err := s.auth.ssoClient.Check(ctx, client)
	if err != nil {
		s.auth.logger.WithContext(ctx).Warn("sso check failed", logger.String("tenant", t.Code), logger.String("result", string(result)), logger.Error(err))
	}
	return &dto.SSOCheckResponse{Result: string(result)}, nil
}

// GetConnection gives a super admin everything; others get neither credentials that may sit in the
// statement URL nor the names of other tenants.
func (s *AdminOps) GetConnection(ctx context.Context, id uuid.UUID, super bool) (*dto.TenantConnectionResponse, error) {
	t, err := s.repo.FindTenant(ctx, id, repository.NoLock)
	if err != nil {
		return nil, s.fail(ctx, "find tenant", err)
	}
	c, err := s.repo.FindConnection(ctx, id)
	if err != nil {
		return nil, s.fail(ctx, "find broker connection", err)
	}
	if !super {
		res := s.connectionResponse(t, c, nil)
		res.Statement.URL = redactURL(res.Statement.URL)
		return res, nil
	}
	shared, err := s.callbackSharedWith(ctx, t)
	if err != nil {
		return nil, s.fail(ctx, "list active tenants", err)
	}
	return s.connectionResponse(t, c, shared), nil
}

// redactURL drops userinfo, query and fragment.
func redactURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User, u.RawQuery, u.ForceQuery, u.Fragment, u.RawFragment = nil, "", false, "", ""
	return u.String()
}

// sameOrigin treats a missing or ambiguous URL as a different origin.
func sameOrigin(a, b string) bool {
	ua, errA := url.Parse(a)
	ub, errB := url.Parse(b)
	if errA != nil || errB != nil {
		return false
	}
	oa, errA := netguard.Origin(ua)
	ob, errB := netguard.Origin(ub)
	return errA == nil && errB == nil && oa == ob
}

type connectionAudit struct {
	HasWebhookSecret bool `json:"has_webhook_secret"`
	// StatementHost only: a path or query may carry an API key.
	StatementHost         string `json:"statement_host"`
	HasStatementToken     bool   `json:"has_statement_token"`
	Enabled               bool   `json:"enabled"`
	StatementURLChanged   bool   `json:"statement_url_changed,omitempty"`
	StatementTokenChanged bool   `json:"statement_token_changed,omitempty"`
	WebhookSecretChanged  bool   `json:"webhook_secret_changed,omitempty"`
}

func auditConnection(c *repository.BrokerConnection) connectionAudit {
	a := connectionAudit{HasWebhookSecret: deref(c.WebhookSecretEnc) != "", HasStatementToken: deref(c.StatementTokenEnc) != "", Enabled: c.Enabled}
	if u, err := url.Parse(deref(c.StatementURL)); err == nil {
		a.StatementHost = u.Host
	}
	return a
}

// changeConnection applies fn to the tenant's connection under the tenant row lock and audits it.
func (s *AdminOps) changeConnection(ctx context.Context, actor, id uuid.UUID, action string, fn func(*repository.BrokerConnection) error, mark func(*connectionAudit)) (*dto.TenantConnectionResponse, error) {
	var res *dto.TenantConnectionResponse
	err := s.repo.InTx(ctx, func(ctx context.Context) error {
		t, err := s.repo.FindTenant(ctx, id, repository.LockRow)
		if err != nil {
			return err
		}
		c, err := s.repo.FindConnection(ctx, id)
		if err != nil {
			return err
		}
		var before any
		if c == nil {
			c = &repository.BrokerConnection{Enabled: true}
		} else {
			before = auditConnection(c)
		}
		if err := fn(c); err != nil {
			return err
		}
		if err := s.repo.SaveConnection(ctx, id, actor, c); err != nil {
			return err
		}
		after := auditConnection(c)
		mark(&after)
		shared, err := s.callbackSharedWith(ctx, t)
		if err != nil {
			return err
		}
		res = s.connectionResponse(t, c, shared)
		return s.record(ctx, adminaccess.Entry{AdminID: actor, Action: action, Category: adminaccess.CategoryConnection,
			TenantID: tenantRef(id), TargetType: "BROKER_CONNECTION", TargetID: id.String(), OldValue: before, NewValue: after})
	})
	if err != nil {
		return nil, s.fail(ctx, action, err)
	}
	return res, nil
}

func (s *AdminOps) UpdateConnection(ctx context.Context, actor, id uuid.UUID, req *dto.UpdateConnectionRequest) (*dto.TenantConnectionResponse, error) {
	if *req == (dto.UpdateConnectionRequest{}) {
		return nil, errNothingToDo
	}
	// nil clears the column.
	var statementURL, tokenEnc *string
	if req.StatementURL != nil {
		if v := strings.TrimSpace(*req.StatementURL); v != "" {
			if err := s.checkURL(ctx, "statement_url", v, maxURL); err != nil {
				return nil, err
			}
			statementURL = &v
		}
	}
	if req.StatementToken != nil {
		v, err := cleanSecret("statement_token", *req.StatementToken)
		if err != nil {
			return nil, err
		}
		if v != "" {
			enc, err := s.encrypt(v, statementTokenAADPrefix+id.String())
			if err != nil {
				return nil, s.fail(ctx, "encrypt statement token", err)
			}
			tokenEnc = &enc
		}
	}
	if req.StatementURL != nil && statementURL == nil && tokenEnc != nil {
		return nil, adminErr(KindRule, "statement_token needs a statement_url")
	}
	return s.changeConnection(ctx, actor, id, "connection.update", func(c *repository.BrokerConnection) error {
		if req.StatementURL != nil {
			switch {
			case statementURL == nil:
				c.StatementTokenEnc = nil
			case deref(c.StatementTokenEnc) != "" && req.StatementToken == nil && !sameOrigin(deref(c.StatementURL), *statementURL):
				return adminErr(KindRule, "moving statement_url to another server needs statement_token in the same request (an empty string for none)")
			}
			c.StatementURL = statementURL
		}
		if req.StatementToken != nil {
			c.StatementTokenEnc = tokenEnc
		}
		if req.Enabled != nil {
			c.Enabled = *req.Enabled
		}
		return nil
	}, func(a *connectionAudit) {
		a.StatementURLChanged, a.StatementTokenChanged = req.StatementURL != nil, req.StatementToken != nil
	})
}

// RotateWebhookSecret replaces the secret at once; the plain value is only ever returned here.
func (s *AdminOps) RotateWebhookSecret(ctx context.Context, actor, id uuid.UUID) (*dto.WebhookSecretResponse, error) {
	raw := make([]byte, webhookKeySize)
	if _, err := rand.Read(raw); err != nil {
		return nil, ErrInternal
	}
	secret := hex.EncodeToString(raw)
	enc, err := s.encrypt(secret, webhookSecretAADPrefix+id.String())
	if err != nil {
		return nil, s.fail(ctx, "encrypt webhook secret", err)
	}
	if _, err := s.changeConnection(ctx, actor, id, "connection.webhook_secret.rotate",
		func(c *repository.BrokerConnection) error { c.WebhookSecretEnc = &enc; return nil },
		func(a *connectionAudit) { a.WebhookSecretChanged = true }); err != nil {
		return nil, err
	}
	return &dto.WebhookSecretResponse{WebhookSecret: secret}, nil
}
