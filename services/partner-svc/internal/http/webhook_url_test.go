package http

import (
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

func TestWebhookURLMustBePublicHTTPS(t *testing.T) {
	h := NewHandler(nil, nil, false, logger.NewNopLogger())
	c := echo.New().NewContext(httptest.NewRequest("POST", "/", nil), httptest.NewRecorder())
	for _, raw := range []string{"", "http://93.184.216.34/x", "https://127.0.0.1/x", "https://169.254.169.254/latest", "https://postgres/x", "https://u:p@93.184.216.34/", "file:///etc/passwd"} {
		if _, err := h.checkURL(c, raw); err == nil {
			t.Errorf("%q was accepted", raw)
		}
	}
	if _, err := h.checkURL(c, "https://93.184.216.34/hook"); err != nil {
		t.Error(err)
	}
}
