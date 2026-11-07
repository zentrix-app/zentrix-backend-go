package template_test

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

// TestStress_Template_ParallelRendering_200Goroutines tests 200 concurrent goroutines
// rendering all three templates simultaneously with different payloads.
func TestStress_Template_ParallelRendering_200Goroutines(t *testing.T) {
	const concurrency = 200
	var wg sync.WaitGroup
	startBarrier := make(chan struct{})
	var successCount int64
	var errCount int64

	for i := 0; i < concurrency; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startBarrier

			// 1. Render Wallet OTP
			otpData := map[string]interface{}{
				"otp_code":        fmt.Sprintf("%06d", idx),
				"expired_minutes": 15,
			}
			renderedOtp, err := template.RenderWalletOtp(otpData)
			if err != nil || renderedOtp == nil {
				atomic.AddInt64(&errCount, 1)
				return
			}

			// 2. Render Payout Receipt
			payoutData := map[string]interface{}{
				"receive_amount": "99.800000",
				"amount":         "100.000000",
				"fee":            "0.200000",
				"wallet_address": fmt.Sprintf("0x71C...%04d", idx),
				"tx_hash":        fmt.Sprintf("0xabc...%04d", idx),
			}
			renderedPayout, err := template.RenderPayoutReceipt(payoutData)
			if err != nil || renderedPayout == nil {
				atomic.AddInt64(&errCount, 1)
				return
			}

			// 3. Render Admin Alert
			alertData := map[string]interface{}{
				"severity":      "HIGH",
				"reason":        fmt.Sprintf("Broker simulator timeout #%d", idx),
				"withdrawal_id": fmt.Sprintf("wd-%d", idx),
				"tx_hash":       fmt.Sprintf("tx-%d", idx),
			}
			renderedAlert, err := template.RenderAdminAlert(alertData)
			if err != nil || renderedAlert == nil {
				atomic.AddInt64(&errCount, 1)
				return
			}

			atomic.AddInt64(&successCount, 1)
		}()
	}

	close(startBarrier)
	wg.Wait()

	assert.Equal(t, int64(0), errCount, "all template renderings should succeed under concurrency")
	assert.Equal(t, int64(concurrency), successCount)
}

// TestAdversarial_Template_XSS_HTMLEscaping asserts that arbitrary HTML/JS injection payloads
// in dynamic parameters are strictly HTML-escaped across all templates and channels.
func TestAdversarial_Template_XSS_HTMLEscaping(t *testing.T) {
	xssPayload := `<script>alert("XSS-ATTACK")</script><img src=x onerror=alert(1)>`

	t.Run("Wallet OTP XSS Escaping", func(t *testing.T) {
		rendered, err := template.RenderWalletOtp(map[string]interface{}{
			"otp_code":        xssPayload,
			"expired_minutes": 15,
		})
		require.NoError(t, err)
		assert.NotContains(t, rendered.HTMLBody, "<script>")
		assert.Contains(t, rendered.HTMLBody, "&lt;script&gt;")
		assert.Contains(t, rendered.HTMLBody, "&lt;img src=x onerror=alert(1)&gt;")
	})

	t.Run("Payout Receipt XSS Escaping", func(t *testing.T) {
		rendered, err := template.RenderPayoutReceipt(map[string]interface{}{
			"receive_amount": "100.00",
			"amount":         "100.20",
			"fee":            "0.20",
			"wallet_address": xssPayload,
			"tx_hash":        `"><script>alert(2)</script>`,
		})
		require.NoError(t, err)
		assert.NotContains(t, rendered.HTMLBody, "<script>alert(2)</script>")
		assert.Contains(t, rendered.HTMLBody, "&lt;script&gt;alert(&#34;XSS-ATTACK&#34;)&lt;/script&gt;")
	})

	t.Run("Admin Alert Email and Telegram XSS Escaping", func(t *testing.T) {
		rendered, err := template.RenderAdminAlert(map[string]interface{}{
			"severity":      `CRITICAL<script>`,
			"reason":        `Unconfirmed tx <2h> & connection lost`,
			"withdrawal_id": `wd-123<img onerror=alert(3)>`,
			"tx_hash":       `0xabc<script>`,
		})
		require.NoError(t, err)

		// Email HTML should escape raw HTML tags in parameters
		assert.NotContains(t, rendered.HTMLBody, "<script>")
		assert.Contains(t, rendered.HTMLBody, "&lt;script&gt;")
		assert.Contains(t, rendered.HTMLBody, "Unconfirmed tx &lt;2h&gt; &amp; connection lost")

		// Telegram HTML should preserve authorized markup like <b>, <code> while escaping dangerous entities
		assert.Contains(t, rendered.TelegramHTML, "<b>Mức độ:</b>")
		assert.Contains(t, rendered.TelegramHTML, "<code>CRITICAL&lt;script&gt;</code>")
		assert.Contains(t, rendered.TelegramHTML, "Unconfirmed tx &lt;2h&gt; &amp; connection lost")
		assert.NotContains(t, rendered.TelegramHTML, `<img onerror=alert(3)>`)
		assert.Contains(t, rendered.TelegramHTML, `&lt;img onerror=alert(3)&gt;`)
	})
}

// TestAdversarial_Template_TypesAndEdgeCases verifies flexible type coercion and nil safety.
func TestAdversarial_Template_TypesAndEdgeCases(t *testing.T) {
	t.Run("RenderWalletOtp with integer OTP code", func(t *testing.T) {
		rendered, err := template.RenderWalletOtp(map[string]interface{}{
			"otp_code": 888999, // int type
		})
		require.NoError(t, err)
		assert.Contains(t, rendered.HTMLBody, "888999")
		assert.Contains(t, rendered.TextBody, "888999")
	})

	t.Run("RenderWalletOtp with float OTP code in fallback key", func(t *testing.T) {
		rendered, err := template.RenderWalletOtp(map[string]interface{}{
			"otp": 123456,
		})
		require.NoError(t, err)
		assert.Contains(t, rendered.HTMLBody, "123456")
		assert.Contains(t, rendered.TextBody, "123456")
	})

	t.Run("RenderWalletOtp nil data returns error", func(t *testing.T) {
		rendered, err := template.RenderWalletOtp(nil)
		assert.Error(t, err)
		assert.Nil(t, rendered)
		assert.Contains(t, err.Error(), "data cannot be nil")
	})

	t.Run("RenderPayoutReceipt nil data returns error", func(t *testing.T) {
		rendered, err := template.RenderPayoutReceipt(nil)
		assert.Error(t, err)
		assert.Nil(t, rendered)
		assert.Contains(t, err.Error(), "data cannot be nil")
	})

	t.Run("RenderAdminAlert nil data gracefully returns default alert", func(t *testing.T) {
		rendered, err := template.RenderAdminAlert(nil)
		require.NoError(t, err)
		require.NotNil(t, rendered)
		assert.Contains(t, rendered.Subject, "HIGH")
		assert.Contains(t, rendered.HTMLBody, "Hệ thống phát hiện sự cố cần kiểm tra")
		assert.Contains(t, rendered.TelegramHTML, "HIGH")
	})

	t.Run("RenderAdminAlert message fallback when reason is omitted", func(t *testing.T) {
		rendered, err := template.RenderAdminAlert(map[string]interface{}{
			"message": "Custom message fallback",
		})
		require.NoError(t, err)
		assert.Contains(t, rendered.Subject, "Custom message fallback")
		assert.Contains(t, rendered.TelegramHTML, "Custom message fallback")
	})

	t.Run("RenderedAlert nil receiver safety on ToRenderedEmail", func(t *testing.T) {
		var alert *template.RenderedAlert = nil
		email := alert.ToRenderedEmail()
		assert.Nil(t, email, "nil RenderedAlert.ToRenderedEmail must safely return nil without panic")
	})

	t.Run("RenderAdminAlert with integer IDs", func(t *testing.T) {
		rendered, err := template.RenderAdminAlert(map[string]interface{}{
			"severity":      "LOW",
			"reason":        "Database backup complete",
			"withdrawal_id": 12345, // int
			"tx_hash":       99999, // int
		})
		require.NoError(t, err)
		assert.True(t, strings.Contains(rendered.TelegramHTML, "12345"))
		assert.True(t, strings.Contains(rendered.TelegramHTML, "99999"))
	})
}
