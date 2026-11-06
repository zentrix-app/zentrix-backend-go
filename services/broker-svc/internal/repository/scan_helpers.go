package repository

import (
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/entity"
)

// scanTradingAccount scans a single row into an entity.TradingAccount.
// It maps direct and wrapped pgx.ErrNoRows to ErrTradingAccountNotFound.
func scanTradingAccount(s rowScanner) (*entity.TradingAccount, error) {
	if s == nil {
		return nil, errors.New("rowScanner cannot be nil")
	}

	var acc entity.TradingAccount
	if err := s.Scan(
		&acc.ID,
		&acc.TenantID,
		&acc.TenantUserID,
		&acc.ExternalClientID,
		&acc.AccountNumber,
		&acc.Platform,
		&acc.AccountType,
		&acc.Currency,
		&acc.Status,
		&acc.CreatedAt,
		&acc.UpdatedAt,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTradingAccountNotFound
		}
		return nil, err
	}

	return &acc, nil
}

// scanBrokerClient scans a single row into an entity.BrokerClient.
// It maps direct and wrapped pgx.ErrNoRows to ErrBrokerClientNotFound.
func scanBrokerClient(s rowScanner) (*entity.BrokerClient, error) {
	if s == nil {
		return nil, errors.New("rowScanner cannot be nil")
	}

	var c entity.BrokerClient
	if err := s.Scan(
		&c.TenantID,
		&c.ExternalClientID,
		&c.IsPartner,
		&c.PartnerCode,
		&c.ReportedAt,
		&c.CreatedAt,
		&c.UpdatedAt,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrBrokerClientNotFound
		}
		return nil, err
	}

	return &c, nil
}

// scanBrokerStatement scans a single row into an entity.StatementRecord.
// It maps direct and wrapped pgx.ErrNoRows to ErrBrokerStatementNotFound.
func scanBrokerStatement(s rowScanner) (*entity.StatementRecord, error) {
	if s == nil {
		return nil, errors.New("rowScanner cannot be nil")
	}

	var rec entity.StatementRecord
	if err := s.Scan(
		&rec.ID,
		&rec.TenantID,
		&rec.StatementDate,
		&rec.Source,
		&rec.Status,
		&rec.LinesTotal,
		&rec.LinesAccepted,
		&rec.LinesRejected,
		&rec.Error,
		&rec.ReceivedAt,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrBrokerStatementNotFound
		}
		return nil, err
	}

	return &rec, nil
}

// scanPartnerView scans a single row into an entity.PartnerView.
// It maps direct and wrapped pgx.ErrNoRows to ErrBrokerClientNotFound.
func scanPartnerView(s rowScanner) (*entity.PartnerView, error) {
	if s == nil {
		return nil, errors.New("rowScanner cannot be nil")
	}

	var p entity.PartnerView
	if err := s.Scan(
		&p.ClientID,
		&p.PartnerCode,
		&p.ReportedAt,
		&p.TenantUserID,
		&p.UserID,
		&p.Role,
		&p.Linked,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrBrokerClientNotFound
		}
		return nil, err
	}

	return &p, nil
}

// scanTenantUser scans a single row into an entity.TenantUser.
// It maps direct and wrapped pgx.ErrNoRows to ErrTenantUserNotFound.
func scanTenantUser(s rowScanner) (*entity.TenantUser, error) {
	if s == nil {
		return nil, errors.New("rowScanner cannot be nil")
	}

	var u entity.TenantUser
	if err := s.Scan(
		&u.ID,
		&u.TenantID,
		&u.UserID,
		&u.ExternalUserUUID,
		&u.Role,
		&u.ReferralCode,
		&u.ParentTenantUserID,
		&u.TreePath,
		&u.LinkedAt,
		&u.Status,
		&u.CreatedAt,
		&u.UpdatedAt,
	); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrTenantUserNotFound
		}
		return nil, err
	}

	return &u, nil
}
