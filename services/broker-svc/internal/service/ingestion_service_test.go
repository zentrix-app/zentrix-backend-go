package service_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/domain"
	"github.com/zentrix-app/zentrix-backend-go/services/broker-svc/internal/service"
)

type mockPublisher struct {
	published []string
}

func (m *mockPublisher) Publish(ctx context.Context, topic string, key string, payload []byte) error {
	m.published = append(m.published, string(payload))
	return nil
}

func (m *mockPublisher) Close() error { return nil }

func TestIngestionService_IngestTrades(t *testing.T) {
	pub := &mockPublisher{}
	svc := service.NewIngestionService(nil, pub, "trades-ingestion", "trades-clawback", nil)

	trades := []domain.RawBrokerTrade{
		{
			AccountNumber:  "51234567",
			TicketID:       "tx-001",
			Symbol:         "XAUUSD",
			Lots:           decimal.NewFromFloat(1.0),
			CloseTime:      time.Now().UTC(),
			RebateAmount:   decimal.NewFromFloat(10.0),
			RebateCurrency: "USD",
		},
		{
			AccountNumber:  "51234567",
			TicketID:       "tx-002",
			Symbol:         "EURUSD",
			Lots:           decimal.NewFromFloat(0.5),
			CloseTime:      time.Now().UTC(),
			RebateAmount:   decimal.NewFromFloat(-2.0), // Clawback
			RebateCurrency: "USD",
		},
	}

	summary, err := svc.IngestTrades(context.Background(), uuid.New(), trades)
	if err != nil {
		t.Fatalf("expected no error, got: %v", err)
	}

	if summary.TotalProcessed != 2 || summary.TotalPublished != 2 {
		t.Errorf("expected 2 processed and 2 published, got: %+v", summary)
	}

	if len(pub.published) != 2 {
		t.Errorf("expected 2 published messages in Kafka, got: %d", len(pub.published))
	}
}
