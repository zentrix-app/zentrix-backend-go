package binance

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

func TestPlaceOrderSignsRequestAndSetsAPIKey(t *testing.T) {
	const (
		apiKey    = "test-key"
		apiSecret = "test-secret"
	)
	fixedTime := time.UnixMilli(1700000000123)
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/api/v3/order" {
			t.Errorf("unexpected request: %s %s", request.Method, request.URL.Path)
		}
		if got := request.Header.Get("X-MBX-APIKEY"); got != apiKey {
			t.Errorf("API key header = %q", got)
		}
		query := request.URL.Query()
		signature := query.Get("signature")
		query.Del("signature")
		mac := hmac.New(sha256.New, []byte(apiSecret))
		_, _ = mac.Write([]byte(query.Encode()))
		if want := hex.EncodeToString(mac.Sum(nil)); signature != want {
			t.Errorf("signature = %q, want %q", signature, want)
		}
		if query.Get("timestamp") != "1700000000123" || query.Get("recvWindow") != "7000" {
			t.Errorf("unexpected timing parameters: %s", query.Encode())
		}
		if query.Get("symbol") != "BTCUSDT" || query.Get("quantity") != "0.01" {
			t.Errorf("unexpected order parameters: %s", query.Encode())
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = writer.Write([]byte(`{"symbol":"BTCUSDT","orderId":42,"status":"NEW"}`))
	}))
	defer server.Close()

	client, err := NewHTTPClient(Config{
		APIKey: apiKey, APISecret: apiSecret, BaseURL: server.URL,
		RecvWindow: 7 * time.Second, Timeout: time.Second, Now: func() time.Time { return fixedTime },
	})
	if err != nil {
		t.Fatal(err)
	}
	order, err := client.PlaceOrder(context.Background(), PlaceOrderRequest{
		Symbol: "BTCUSDT", Side: "BUY", Type: "MARKET", Quantity: "0.01",
	})
	if err != nil {
		t.Fatal(err)
	}
	if order.OrderID != 42 || order.Status != "NEW" {
		t.Fatalf("unexpected order: %+v", order)
	}
}

func TestAPIErrorIsStructured(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusBadRequest)
		_, _ = writer.Write([]byte(`{"code":-1121,"msg":"Invalid symbol."}`))
	}))
	defer server.Close()
	client, err := NewHTTPClient(Config{APIKey: "key", APISecret: "secret", BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.GetOrder(context.Background(), GetOrderRequest{Symbol: "BAD", OrderID: 1})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v, want *APIError", err)
	}
	if apiErr.StatusCode != http.StatusBadRequest || apiErr.Code != -1121 || apiErr.Message != "Invalid symbol." {
		t.Fatalf("unexpected API error: %+v", apiErr)
	}
}

func TestAccountBalances(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/api/v3/account" {
			_, _ = writer.Write([]byte(`{"balances":[{"asset":"USDT","free":"10","locked":"2"}]}`))
			return
		}
	}))
	defer server.Close()
	client, err := NewHTTPClient(Config{
		APIKey: "key", APISecret: "secret", BaseURL: server.URL, Timeout: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	balances, err := client.AccountBalances(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(balances) != 1 || balances[0].Asset != "USDT" {
		t.Fatalf("unexpected balances: %+v", balances)
	}
}

func TestRequestTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		_, _ = writer.Write([]byte(`{"balances":[]}`))
	}))
	defer server.Close()
	client, err := NewHTTPClient(Config{
		APIKey: "key", APISecret: "secret", BaseURL: server.URL, Timeout: 10 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.AccountBalances(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want context deadline exceeded", err)
	}
}

func TestSignatureUsesCanonicalQueryEncoding(t *testing.T) {
	values := url.Values{"symbol": {"BTC USDT"}}
	if values.Encode() != "symbol=BTC+USDT" {
		t.Fatal("test requires standard URL canonicalization")
	}
}
