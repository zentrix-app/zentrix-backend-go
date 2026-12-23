package repository

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/entity"
)

type NotificationRepository interface {
	// ReceivedAmount is what this member received from their own withdrawal; pgx.ErrNoRows when it is not theirs.
	ReceivedAmount(ctx context.Context, tenantID, tenantUserID, withdrawalID uuid.UUID) (string, error)
	Create(ctx context.Context, notif *entity.UserNotification) error
	ListByUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]*entity.UserNotification, error)
	MarkAsRead(ctx context.Context, tenantID, tenantUserID, id uuid.UUID) error
	MarkAllAsRead(ctx context.Context, tenantID, tenantUserID uuid.UUID) error
}

type notificationRepository struct {
	db database.DBTX
}

func NewNotificationRepository(db database.DBTX) NotificationRepository {
	return &notificationRepository{db: db}
}

func (r *notificationRepository) ReceivedAmount(ctx context.Context, tenantID, tenantUserID, withdrawalID uuid.UUID) (string, error) {
	var amount string
	err := database.ResolveExecutor(ctx, r.db, nil).QueryRow(ctx,
		`SELECT trim_scale(receive_amount)::text FROM withdrawals WHERE id = $1 AND tenant_id = $2 AND tenant_user_id = $3`,
		withdrawalID, tenantID, tenantUserID).Scan(&amount)
	return amount, err
}

func (r *notificationRepository) Create(ctx context.Context, n *entity.UserNotification) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	if n.ID == uuid.Nil {
		n.ID = uuid.New()
	}
	if n.CreatedAt.IsZero() {
		n.CreatedAt = time.Now().UTC()
	}
	if n.Status == "" {
		n.Status = "UNREAD"
	}
	if n.Channel == "" {
		n.Channel = "IN_APP"
	}
	metaJSON, _ := json.Marshal(n.Metadata)
	query := `
		INSERT INTO user_notifications (id, tenant_id, tenant_user_id, topic, title, message, channel, metadata, status, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10);
	`
	_, err := executor.Exec(ctx, query, n.ID, n.TenantID, n.TenantUserID, n.Topic, n.Title, n.Message, n.Channel, metaJSON, n.Status, n.CreatedAt)
	return err
}

func (r *notificationRepository) ListByUser(ctx context.Context, tenantID, tenantUserID uuid.UUID, limit, offset int) ([]*entity.UserNotification, error) {
	if limit <= 0 {
		limit = 20
	}
	executor := database.ResolveExecutor(ctx, r.db, nil)
	query := `
		SELECT id, tenant_id, tenant_user_id, topic, title, message, channel, metadata, status, created_at, read_at
		FROM user_notifications
		WHERE tenant_id = $1 AND tenant_user_id = $2
		ORDER BY created_at DESC
		LIMIT $3 OFFSET $4;
	`
	rows, err := executor.Query(ctx, query, tenantID, tenantUserID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	list := make([]*entity.UserNotification, 0)
	for rows.Next() {
		var n entity.UserNotification
		var metaBytes []byte
		if err := rows.Scan(&n.ID, &n.TenantID, &n.TenantUserID, &n.Topic, &n.Title, &n.Message, &n.Channel, &metaBytes, &n.Status, &n.CreatedAt, &n.ReadAt); err != nil {
			return nil, err
		}
		if len(metaBytes) > 0 {
			_ = json.Unmarshal(metaBytes, &n.Metadata)
		}
		list = append(list, &n)
	}
	return list, rows.Err()
}

func (r *notificationRepository) MarkAsRead(ctx context.Context, tenantID, tenantUserID, id uuid.UUID) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	now := time.Now().UTC()
	query := `
		UPDATE user_notifications
		SET status = 'READ', read_at = $1
		WHERE id = $2 AND tenant_id = $3 AND tenant_user_id = $4;
	`
	_, err := executor.Exec(ctx, query, now, id, tenantID, tenantUserID)
	return err
}

func (r *notificationRepository) MarkAllAsRead(ctx context.Context, tenantID, tenantUserID uuid.UUID) error {
	executor := database.ResolveExecutor(ctx, r.db, nil)
	now := time.Now().UTC()
	query := `
		UPDATE user_notifications
		SET status = 'READ', read_at = $1
		WHERE tenant_id = $2 AND tenant_user_id = $3 AND status = 'UNREAD';
	`
	_, err := executor.Exec(ctx, query, now, tenantID, tenantUserID)
	return err
}
