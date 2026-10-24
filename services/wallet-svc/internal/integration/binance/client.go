package binance

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	ProductionBaseURL = "https://api.binance.com"
	TestnetBaseURL    = "https://testnet.binance.vision"
)

type Client interface {
	PlaceOrder(ctx context.Context, request PlaceOrderRequest) (*Order, error)
	CancelOrder(ctx context.Context, request CancelOrderRequest) (*Order, error)
	GetOrder(ctx context.Context, request GetOrderRequest) (*Order, error)
	AccountBalances(ctx context.Context) ([]Balance, error)
}

type Config struct {
	APIKey     string
	APISecret  string
	BaseURL    string
	RecvWindow time.Duration
	Timeout    time.Duration
	HTTPClient *http.Client
	Now        func() time.Time
}

type HTTPClient struct {
	apiKey     string
	apiSecret  string
	baseURL    string
	recvWindow int64
	timeout    time.Duration
	httpClient *http.Client
	now        func() time.Time
}

func NewHTTPClient(config Config) (*HTTPClient, error) {
	if config.APIKey == "" || config.APISecret == "" {
		return nil, errors.New("binance API key and secret are required")
	}
	if config.BaseURL == "" {
		config.BaseURL = ProductionBaseURL
	}
	parsed, err := url.Parse(config.BaseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("invalid Binance base URL %q", config.BaseURL)
	}
	if config.RecvWindow == 0 {
		config.RecvWindow = 5 * time.Second
	}
	if config.Timeout == 0 {
		config.Timeout = 10 * time.Second
	}
	if config.RecvWindow < 0 || config.Timeout < 0 {
		return nil, errors.New("Binance recvWindow and timeout must be positive")
	}
	if config.HTTPClient == nil {
		config.HTTPClient = http.DefaultClient
	}
	if config.Now == nil {
		config.Now = time.Now
	}
	return &HTTPClient{
		apiKey:     config.APIKey,
		apiSecret:  config.APISecret,
		baseURL:    strings.TrimRight(config.BaseURL, "/"),
		recvWindow: config.RecvWindow.Milliseconds(),
		timeout:    config.Timeout,
		httpClient: config.HTTPClient,
		now:        config.Now,
	}, nil
}

type PlaceOrderRequest struct {
	Symbol           string
	Side             string
	Type             string
	TimeInForce      string
	Quantity         string
	QuoteOrderQty    string
	Price            string
	NewClientOrderID string
}

type CancelOrderRequest struct {
	Symbol           string
	OrderID          int64
	OriginalClientID string
	NewClientOrderID string
}

type GetOrderRequest struct {
	Symbol           string
	OrderID          int64
	OriginalClientID string
}

type Order struct {
	Symbol             string `json:"symbol"`
	OrderID            int64  `json:"orderId"`
	ClientOrderID      string `json:"clientOrderId"`
	Price              string `json:"price"`
	OriginalQuantity   string `json:"origQty"`
	ExecutedQuantity   string `json:"executedQty"`
	CumulativeQuoteQty string `json:"cummulativeQuoteQty"`
	Status             string `json:"status"`
	TimeInForce        string `json:"timeInForce"`
	Type               string `json:"type"`
	Side               string `json:"side"`
	TransactionTime    int64  `json:"transactTime"`
}

type Balance struct {
	Asset  string `json:"asset"`
	Free   string `json:"free"`
	Locked string `json:"locked"`
}

type APIError struct {
	StatusCode int
	Code       int    `json:"code"`
	Message    string `json:"msg"`
	Body       string `json:"-"`
}

func (e *APIError) Error() string {
	return fmt.Sprintf("Binance API error (HTTP %d, code %d): %s", e.StatusCode, e.Code, e.Message)
}

func (c *HTTPClient) PlaceOrder(ctx context.Context, request PlaceOrderRequest) (*Order, error) {
	values := url.Values{
		"symbol": {request.Symbol},
		"side":   {request.Side},
		"type":   {request.Type},
	}
	setOptional(values, "timeInForce", request.TimeInForce)
	setOptional(values, "quantity", request.Quantity)
	setOptional(values, "quoteOrderQty", request.QuoteOrderQty)
	setOptional(values, "price", request.Price)
	setOptional(values, "newClientOrderId", request.NewClientOrderID)
	var order Order
	if err := c.signedRequest(ctx, http.MethodPost, "/api/v3/order", values, &order); err != nil {
		return nil, err
	}
	return &order, nil
}

func (c *HTTPClient) CancelOrder(ctx context.Context, request CancelOrderRequest) (*Order, error) {
	values := url.Values{"symbol": {request.Symbol}}
	setOrderIdentifier(values, request.OrderID, request.OriginalClientID)
	setOptional(values, "newClientOrderId", request.NewClientOrderID)
	var order Order
	if err := c.signedRequest(ctx, http.MethodDelete, "/api/v3/order", values, &order); err != nil {
		return nil, err
	}
	return &order, nil
}

func (c *HTTPClient) GetOrder(ctx context.Context, request GetOrderRequest) (*Order, error) {
	values := url.Values{"symbol": {request.Symbol}}
	setOrderIdentifier(values, request.OrderID, request.OriginalClientID)
	var order Order
	if err := c.signedRequest(ctx, http.MethodGet, "/api/v3/order", values, &order); err != nil {
		return nil, err
	}
	return &order, nil
}

func (c *HTTPClient) AccountBalances(ctx context.Context) ([]Balance, error) {
	var response struct {
		Balances []Balance `json:"balances"`
	}
	if err := c.signedRequest(ctx, http.MethodGet, "/api/v3/account", nil, &response); err != nil {
		return nil, err
	}
	return response.Balances, nil
}

func (c *HTTPClient) signedRequest(ctx context.Context, method, path string, values url.Values, result any) error {
	if values == nil {
		values = make(url.Values)
	}
	values.Set("timestamp", strconv.FormatInt(c.now().UnixMilli(), 10))
	values.Set("recvWindow", strconv.FormatInt(c.recvWindow, 10))
	query := values.Encode()
	mac := hmac.New(sha256.New, []byte(c.apiSecret))
	_, _ = mac.Write([]byte(query))
	values.Set("signature", hex.EncodeToString(mac.Sum(nil)))

	requestCtx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestCtx, method, c.baseURL+path+"?"+values.Encode(), nil)
	if err != nil {
		return fmt.Errorf("build Binance request: %w", err)
	}
	request.Header.Set("X-MBX-APIKEY", c.apiKey)
	response, err := c.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("execute Binance request: %w", err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read Binance response: %w", err)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		apiErr := &APIError{StatusCode: response.StatusCode, Body: string(body)}
		if err := json.Unmarshal(body, apiErr); err != nil {
			apiErr.Message = strings.TrimSpace(string(body))
		}
		return apiErr
	}
	if err := json.Unmarshal(body, result); err != nil {
		return fmt.Errorf("decode Binance response: %w", err)
	}
	return nil
}

func setOptional(values url.Values, key, value string) {
	if value != "" {
		values.Set(key, value)
	}
}

func setOrderIdentifier(values url.Values, orderID int64, clientID string) {
	if orderID != 0 {
		values.Set("orderId", strconv.FormatInt(orderID, 10))
	}
	setOptional(values, "origClientOrderId", clientID)
}
