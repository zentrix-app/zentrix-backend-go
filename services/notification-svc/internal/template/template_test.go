package template_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zentrix-app/zentrix-backend-go/services/notification-svc/internal/template"
)

func TestRenderWalletOtp_WithOtpCode(t *testing.T) {
	data := map[string]interface{}{
		"otp_code":        "859124",
		"expired_minutes": 15,
	}

	rendered, err := template.RenderWalletOtp(data)
	require.NoError(t, err)
	require.NotNil(t, rendered)

	assert.Equal(t, "Mã xác thực OTP đăng ký ví rút tiền - Zentrix", rendered.Subject)
	assert.Contains(t, rendered.HTMLBody, "859124")
	assert.Contains(t, rendered.HTMLBody, "15 phút")
	assert.Contains(t, rendered.TextBody, "859124")
	assert.Contains(t, rendered.TextBody, "15 phút")
}

func TestRenderWalletOtp_WithOtpKeyFallback(t *testing.T) {
	data := map[string]interface{}{
		"otp": "123456",
	}

	rendered, err := template.RenderWalletOtp(data)
	require.NoError(t, err)
	require.NotNil(t, rendered)

	assert.Contains(t, rendered.HTMLBody, "123456")
	assert.Contains(t, rendered.TextBody, "123456")
	// Verify default expired_minutes is 15
	assert.Contains(t, rendered.HTMLBody, "15 phút")
	assert.Contains(t, rendered.TextBody, "15 phút")
}

func TestRenderWalletOtp_Precedence(t *testing.T) {
	data := map[string]interface{}{
		"otp_code": "999888",
		"otp":      "111222",
	}

	rendered, err := template.RenderWalletOtp(data)
	require.NoError(t, err)
	require.NotNil(t, rendered)

	assert.Contains(t, rendered.HTMLBody, "999888")
	assert.NotContains(t, rendered.HTMLBody, "111222")
	assert.Contains(t, rendered.TextBody, "999888")
	assert.NotContains(t, rendered.TextBody, "111222")
}

func TestRenderWalletOtp_MissingOtpError(t *testing.T) {
	data := map[string]interface{}{
		"expired_minutes": 10,
	}

	rendered, err := template.RenderWalletOtp(data)
	assert.Error(t, err)
	assert.Nil(t, rendered)
	assert.Contains(t, err.Error(), "missing otp code")
}

func TestRenderWalletOtp_NilDataError(t *testing.T) {
	rendered, err := template.RenderWalletOtp(nil)
	assert.Error(t, err)
	assert.Nil(t, rendered)
}

func TestRenderPayoutReceipt_Success(t *testing.T) {
	data := map[string]interface{}{
		"amount":         "500.000000",
		"fee":            "0.200000",
		"receive_amount": "499.800000",
		"wallet_address": "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed",
		"tx_hash":        "0x9c1fe2a4b88934df",
	}

	rendered, err := template.RenderPayoutReceipt(data)
	require.NoError(t, err)
	require.NotNil(t, rendered)

	assert.Equal(t, "Biên lai xác nhận rút tiền thành công - Zentrix", rendered.Subject)
	assert.Contains(t, rendered.HTMLBody, "+499.800000 USDT")
	assert.Contains(t, rendered.HTMLBody, "500.000000 USDT")
	assert.Contains(t, rendered.HTMLBody, "0.200000 USDT")
	assert.Contains(t, rendered.HTMLBody, "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed")
	assert.Contains(t, rendered.HTMLBody, "https://bscscan.com/tx/0x9c1fe2a4b88934df")
	assert.Contains(t, rendered.TextBody, "499.800000 USDT")
	assert.Contains(t, rendered.TextBody, "0x9c1fe2a4b88934df")
}

func TestRenderPayoutReceipt_NilDataError(t *testing.T) {
	rendered, err := template.RenderPayoutReceipt(nil)
	assert.Error(t, err)
	assert.Nil(t, rendered)
}

func TestRenderAdminAlert_FullData(t *testing.T) {
	data := map[string]interface{}{
		"severity":      "HIGH",
		"reason":        "unconfirmed transaction exceeded 2-hour timeout",
		"withdrawal_id": "8bbbbd44-0c2d-45db-9937-2cf349d9c240",
		"tx_hash":       "0xabcdef1234567890",
	}

	alert, err := template.RenderAdminAlert(data)
	require.NoError(t, err)
	require.NotNil(t, alert)

	// Subject check
	assert.Equal(t, "[CẢNH BÁO - HIGH] unconfirmed transaction exceeded 2-hour timeout", alert.Subject)

	// Telegram HTML check
	assert.Contains(t, alert.TelegramHTML, "🚨 <b>[ZENTRIX ADMIN ALERT]</b>")
	assert.Contains(t, alert.TelegramHTML, "<b>Mức độ:</b> <code>HIGH</code>")
	assert.Contains(t, alert.TelegramHTML, "<b>Lý do:</b> unconfirmed transaction exceeded 2-hour timeout")
	assert.Contains(t, alert.TelegramHTML, "<b>Withdrawal ID:</b> <code>8bbbbd44-0c2d-45db-9937-2cf349d9c240</code>")
	assert.Contains(t, alert.TelegramHTML, "<b>TxHash:</b> <code>0xabcdef1234567890</code>")

	// Dark Email HTML check
	assert.Contains(t, alert.HTMLBody, "🚨 ZENTRIX ADMIN ALERT")
	assert.Contains(t, alert.HTMLBody, "HIGH")
	assert.Contains(t, alert.HTMLBody, "unconfirmed transaction exceeded 2-hour timeout")
	assert.Contains(t, alert.HTMLBody, "8bbbbd44-0c2d-45db-9937-2cf349d9c240")
	assert.Contains(t, alert.HTMLBody, "https://bscscan.com/tx/0xabcdef1234567890")

	// TextBody check
	assert.Contains(t, alert.TextBody, "[CẢNH BÁO QUẢN TRỊ ZENTRIX] Mức độ: HIGH")
	assert.Contains(t, alert.TextBody, "Withdrawal ID: 8bbbbd44-0c2d-45db-9937-2cf349d9c240")
	assert.Contains(t, alert.TextBody, "TxHash: 0xabcdef1234567890")
}

func TestRenderAdminAlert_Defaults(t *testing.T) {
	// Call with empty map
	alert, err := template.RenderAdminAlert(map[string]interface{}{})
	require.NoError(t, err)
	require.NotNil(t, alert)

	assert.Contains(t, alert.Subject, "[CẢNH BÁO - HIGH]")
	assert.Contains(t, alert.TelegramHTML, "<code>HIGH</code>")
	// withdrawal_id and tx_hash are omitted if empty
	assert.False(t, strings.Contains(alert.TelegramHTML, "Withdrawal ID"))
	assert.False(t, strings.Contains(alert.TelegramHTML, "TxHash"))
}

func TestRenderAdminAlert_HTMLEscaping(t *testing.T) {
	data := map[string]interface{}{
		"severity": "CRITICAL",
		"reason":   "broker timeout <2h> & connection lost",
	}

	alert, err := template.RenderAdminAlert(data)
	require.NoError(t, err)
	require.NotNil(t, alert)

	// Verify that HTML characters in dynamic values are properly escaped
	assert.Contains(t, alert.TelegramHTML, "broker timeout &lt;2h&gt; &amp; connection lost")
	assert.Contains(t, alert.HTMLBody, "broker timeout &lt;2h&gt; &amp; connection lost")
}

func TestRenderAdminAlert_ToRenderedEmail(t *testing.T) {
	data := map[string]interface{}{
		"severity": "HIGH",
		"reason":   "test alert",
	}

	alert, err := template.RenderAdminAlert(data)
	require.NoError(t, err)

	email := alert.ToRenderedEmail()
	require.NotNil(t, email)
	assert.Equal(t, alert.Subject, email.Subject)
	assert.Equal(t, alert.HTMLBody, email.HTMLBody)
	assert.Equal(t, alert.TextBody, email.TextBody)
}
