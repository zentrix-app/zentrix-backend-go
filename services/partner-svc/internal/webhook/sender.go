// Package webhook signs partner events and delivers them to the brokers' own systems.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/netguard"
	"github.com/zentrix-app/zentrix-backend-go/services/partner-svc/internal/repository"
)

const (
	HeaderTimestamp = "X-Zentrix-Timestamp"
	HeaderSignature = "X-Zentrix-Signature"
	HeaderEventID   = "X-Zentrix-Event-Id"

	sendTimeout = 10 * time.Second
	// maxDrain lets a short answer free its connection for reuse; the content itself is ignored.
	maxDrain = 64 << 10
)

// Sign returns the X-Zentrix-Signature value: the receiver computes the same HMAC-SHA256 over timestamp + "." + raw body.
func Sign(secret, timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func newClient(allowPrivate bool) *http.Client {
	c := netguard.NewHTTPClient(sendTimeout, allowPrivate)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}

// send posts one signed attempt; only a 2xx answer counts as delivered.
func send(ctx context.Context, client *http.Client, j *repository.Job, secret string) repository.Result {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, j.URL, bytes.NewReader(j.Payload))
	if err != nil {
		return failed("Địa chỉ webhook không hợp lệ")
	}
	started := time.Now()
	ts := strconv.FormatInt(started.Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Zentrix-Webhooks/1.0")
	req.Header.Set(HeaderTimestamp, ts)
	req.Header.Set(HeaderSignature, Sign(secret, ts, j.Payload))
	req.Header.Set(HeaderEventID, j.EventID.String())

	resp, err := client.Do(req)
	latency := int(time.Since(started).Milliseconds())
	if err != nil {
		res := failed(transportError(err))
		res.LatencyMS = &latency
		return res
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.CopyN(io.Discard, resp.Body, maxDrain)
	res := repository.Result{Status: repository.DeliveryDelivered, HTTPStatus: &resp.StatusCode, LatencyMS: &latency}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		res.Status, res.Error = repository.DeliveryFailed, fmt.Sprintf("Máy chủ nhận trả về mã %d", resp.StatusCode)
	}
	return res
}

func failed(reason string) repository.Result {
	return repository.Result{Status: repository.DeliveryFailed, Error: reason}
}

// transportError names the failure without the raw error, which repeats the URL and any token in it.
func transportError(err error) string {
	var ue *url.Error
	switch {
	case errors.Is(err, netguard.ErrBlockedAddress):
		return "Địa chỉ webhook trỏ vào mạng nội bộ nên bị chặn"
	case errors.As(err, &ue) && ue.Timeout():
		return "Máy chủ nhận không trả lời trong 10 giây"
	}
	return "Không kết nối được tới máy chủ nhận"
}
