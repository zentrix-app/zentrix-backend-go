package template_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

// ============================================================================
// ADVERSARIAL STRESS TESTS: template.RenderAdminAlert
// ============================================================================

func TestAdversarial_RenderAdminAlert_XSSPayloads(t *testing.T) {
	xssPayloads := []string{
		`<script>alert('xss')</script>`,
		`<img src=x onerror=alert(1)>`,
		`"><svg/onload=alert(document.domain)>`,
		`<iframe src="javascript:alert(1)"></iframe>`,
		`<a href="javascript:alert(1)">click</a>`,
		`<b>unclosed tag`,
		`" onclick="alert(1)" data-x="`,
		`' OR '1'='1`,
		`<style>body{display:none;}</style>`,
		`&lt;script&gt;alert(1)&lt;/script&gt;`,
		`\x3cscript\x3ealert(1)\x3c/script\x3e`,
		`<<SCRIPT>alert("XSS");//<</SCRIPT>`,
		`<2h> & connection lost`,
	}

	for i, payload := range xssPayloads {
		t.Run(fmt.Sprintf("payload_%d", i), func(t *testing.T) {
			data := map[string]interface{}{
				"severity":      payload,
				"reason":        payload,
				"withdrawal_id": payload,
				"tx_hash":       payload,
			}

			alert, err := template.RenderAdminAlert(data)
			require.NoError(t, err, "RenderAdminAlert must never fail on malicious input")
			require.NotNil(t, alert)

			// 1. Verify Email HTMLBody does NOT contain unescaped raw dangerous HTML tags
			assert.NotContains(t, alert.HTMLBody, "<script>")
			assert.NotContains(t, alert.HTMLBody, "<img src=x")
			assert.NotContains(t, alert.HTMLBody, "<svg/onload")
			assert.NotContains(t, alert.HTMLBody, "<iframe")
			assert.NotContains(t, alert.HTMLBody, `onclick="alert(1)"`)

			// 2. Verify TelegramHTML does NOT contain raw dangerous tags or unescaped angle brackets in dynamic text
			assert.NotContains(t, alert.TelegramHTML, "<script>")
			assert.NotContains(t, alert.TelegramHTML, "<img src=x")
			assert.NotContains(t, alert.TelegramHTML, "<svg/onload")
			assert.NotContains(t, alert.TelegramHTML, "<iframe")

			// Check that angle brackets in payload are safely escaped as entities in TelegramHTML
			if strings.Contains(payload, "<") {
				assert.NotContains(t, alert.TelegramHTML, payload, "raw unescaped payload containing < must not appear directly in TelegramHTML")
			}

			// 3. Verify link attribute href="https://bscscan.com/tx/{{.tx_hash}}" is properly quoted/escaped
			assert.NotContains(t, alert.HTMLBody, `href="https://bscscan.com/tx/"><svg`)
		})
	}
}

func TestAdversarial_RenderAdminAlert_NilAndMalformedInputs(t *testing.T) {
	t.Run("nil_map", func(t *testing.T) {
		alert, err := template.RenderAdminAlert(nil)
		require.NoError(t, err)
		require.NotNil(t, alert)
		assert.Contains(t, alert.Subject, "[CẢNH BÁO - HIGH]")
		assert.Contains(t, alert.TelegramHTML, "<code>HIGH</code>")
	})

	t.Run("empty_map", func(t *testing.T) {
		alert, err := template.RenderAdminAlert(map[string]interface{}{})
		require.NoError(t, err)
		require.NotNil(t, alert)
		assert.Contains(t, alert.Subject, "[CẢNH BÁO - HIGH]")
	})

	t.Run("nil_and_typed_nil_values", func(t *testing.T) {
		var nilStrPtr *string
		var nilByteSlice []byte

		data := map[string]interface{}{
			"severity":      nil,
			"reason":        nil,
			"message":       nil,
			"withdrawal_id": nilStrPtr,
			"tx_hash":       nilByteSlice,
		}

		alert, err := template.RenderAdminAlert(data)
		require.NoError(t, err, "must not panic or error on nil values")
		require.NotNil(t, alert)
		assert.Contains(t, alert.Subject, "HIGH")
	})

	t.Run("non_string_types_coercion", func(t *testing.T) {
		data := map[string]interface{}{
			"severity":      12345, // int instead of string -> defaults to HIGH
			"reason":        true,  // bool instead of string -> defaults to default reason
			"withdrawal_id": 99887766,
			"tx_hash":       0x1a2b3c,
		}

		alert, err := template.RenderAdminAlert(data)
		require.NoError(t, err)
		require.NotNil(t, alert)

		assert.Contains(t, alert.Subject, "HIGH")
		assert.Contains(t, alert.TelegramHTML, "99887766")
		assert.Contains(t, alert.TelegramHTML, "1715004") // 0x1a2b3c in decimal
	})

	t.Run("nested_structures_as_fields", func(t *testing.T) {
		data := map[string]interface{}{
			"severity": "CRITICAL",
			"reason":   "Database failover",
			"withdrawal_id": map[string]interface{}{
				"uuid": "nested-id",
			},
			"tx_hash": []string{"tx1", "tx2"},
		}

		alert, err := template.RenderAdminAlert(data)
		require.NoError(t, err)
		require.NotNil(t, alert)
		assert.Contains(t, alert.TelegramHTML, "nested-id")
	})
}

func TestAdversarial_RenderAdminAlert_ExtremePayloads(t *testing.T) {
	hugeString := strings.Repeat("A", 100*1024) // 100 KB string

	data := map[string]interface{}{
		"severity":      "HIGH",
		"reason":        hugeString,
		"withdrawal_id": "test-uuid",
		"tx_hash":       "0x123",
	}

	alert, err := template.RenderAdminAlert(data)
	require.NoError(t, err)
	require.NotNil(t, alert)
	assert.Contains(t, alert.HTMLBody, hugeString)
	assert.Contains(t, alert.TelegramHTML, hugeString)
}

func TestAdversarial_RenderAdminAlert_UnicodeAndEmoji(t *testing.T) {
	unicodePayload := "🔥 警告! 🚨 Cảnh báo đặc biệt: 💥 0xĐồng_Nai 💸 1,000,000₫ \u202Ereversed"

	data := map[string]interface{}{
		"severity":      "EMERGENCY",
		"reason":        unicodePayload,
		"withdrawal_id": "ví-01",
		"tx_hash":       "0x000",
	}

	alert, err := template.RenderAdminAlert(data)
	require.NoError(t, err)
	require.NotNil(t, alert)
	assert.Contains(t, alert.HTMLBody, "Cảnh báo đặc biệt")
	assert.Contains(t, alert.TelegramHTML, "EMERGENCY")
}

// ============================================================================
// ADVERSARIAL STRESS TESTS: template.RenderWalletOtp
// ============================================================================

func TestAdversarial_RenderWalletOtp_TypesAndBoundaries(t *testing.T) {
	t.Run("numeric_integer_otp", func(t *testing.T) {
		data := map[string]interface{}{
			"otp_code": 654321,
		}
		rendered, err := template.RenderWalletOtp(data)
		require.NoError(t, err)
		require.NotNil(t, rendered)
		assert.Contains(t, rendered.HTMLBody, "654321")
		assert.Contains(t, rendered.TextBody, "654321")
	})

	t.Run("int64_otp_fallback_key", func(t *testing.T) {
		data := map[string]interface{}{
			"otp": int64(888999),
		}
		rendered, err := template.RenderWalletOtp(data)
		require.NoError(t, err)
		require.NotNil(t, rendered)
		assert.Contains(t, rendered.HTMLBody, "888999")
		assert.Contains(t, rendered.TextBody, "888999")
	})

	t.Run("empty_string_otp_returns_error", func(t *testing.T) {
		data := map[string]interface{}{
			"otp_code": "",
		}
		rendered, err := template.RenderWalletOtp(data)
		assert.Error(t, err)
		assert.Nil(t, rendered)
		assert.Contains(t, err.Error(), "missing otp code")
	})

	t.Run("nil_otp_value_returns_error", func(t *testing.T) {
		data := map[string]interface{}{
			"otp_code": nil,
			"otp":      nil,
		}
		rendered, err := template.RenderWalletOtp(data)
		assert.Error(t, err)
		assert.Nil(t, rendered)
	})

	t.Run("empty_map_returns_error", func(t *testing.T) {
		rendered, err := template.RenderWalletOtp(map[string]interface{}{})
		assert.Error(t, err)
		assert.Nil(t, rendered)
	})

	t.Run("xss_in_otp_and_expired_minutes", func(t *testing.T) {
		data := map[string]interface{}{
			"otp_code":        `<script>alert('otp')</script>`,
			"expired_minutes": `"><img src=x onerror=alert(1)>`,
		}
		rendered, err := template.RenderWalletOtp(data)
		require.NoError(t, err)
		require.NotNil(t, rendered)

		// Ensure HTML is escaped and no script/img injected
		assert.NotContains(t, rendered.HTMLBody, "<script>")
		assert.NotContains(t, rendered.HTMLBody, "<img src=x")
		assert.Contains(t, rendered.HTMLBody, "&lt;script&gt;alert(&#39;otp&#39;)&lt;/script&gt;")
	})
}

// ============================================================================
// ADVERSARIAL STRESS TESTS: template.RenderPayoutReceipt
// ============================================================================

func TestAdversarial_RenderPayoutReceipt_XSSAndMissingFields(t *testing.T) {
	t.Run("empty_map_does_not_panic", func(t *testing.T) {
		rendered, err := template.RenderPayoutReceipt(map[string]interface{}{})
		require.NoError(t, err, "empty map should render without panic")
		require.NotNil(t, rendered)
		assert.Contains(t, rendered.HTMLBody, "ZENTRIX PAYOUT")
	})

	t.Run("xss_in_tx_hash_and_wallet", func(t *testing.T) {
		data := map[string]interface{}{
			"amount":         "100.000000",
			"fee":            "0.200000",
			"receive_amount": "99.800000",
			"wallet_address": `<script>alert('wallet')</script>`,
			"tx_hash":        `"><script>alert('tx')</script>`,
		}

		rendered, err := template.RenderPayoutReceipt(data)
		require.NoError(t, err)
		require.NotNil(t, rendered)

		// Must not contain unescaped tags
		assert.NotContains(t, rendered.HTMLBody, "<script>")
		assert.NotContains(t, rendered.HTMLBody, `href="https://bscscan.com/tx/"><script>`)
	})

	t.Run("nil_values_for_numeric_fields", func(t *testing.T) {
		data := map[string]interface{}{
			"amount":         nil,
			"fee":            nil,
			"receive_amount": nil,
			"wallet_address": nil,
			"tx_hash":        nil,
		}

		rendered, err := template.RenderPayoutReceipt(data)
		require.NoError(t, err)
		require.NotNil(t, rendered)
		assert.Contains(t, rendered.TextBody, "<nil>")
	})
}
