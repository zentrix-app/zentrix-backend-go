package http

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/zentrix-app/zentrix-backend-go/services/wallet-svc/internal/service"
)

func TestRequestErrorHidesWhatTheCallerMayNotRead(t *testing.T) {
	const secret = "secret-detail"
	for _, tc := range []struct {
		err  error
		code int
		text string
	}{
		{errors.New(secret), http.StatusInternalServerError, "request failed"},
		{&pgconn.PgError{Code: "40P01", Message: secret}, http.StatusInternalServerError, "request failed"},
		{fmt.Errorf("save: %w", &pgconn.PgError{Code: "22001", Message: secret}), http.StatusBadRequest, "cannot be stored"},
		{fmt.Errorf("%w: %w", service.ErrInvalidTradeInput, &pgconn.PgError{Code: "23503", Message: secret}), http.StatusBadRequest, "cannot be stored"},
		{fmt.Errorf("%w: T-1", service.ErrTransactionConflict), http.StatusConflict, "T-1"},
		{service.ErrInvalidOtp, http.StatusBadRequest, "OTP"},
	} {
		c, rec := newTestContext(http.MethodPost, "/", nil)
		if err := requestError(c, http.StatusBadRequest, tc.err); err != nil {
			t.Fatal(err)
		}
		if body := rec.Body.String(); rec.Code != tc.code || !strings.Contains(body, tc.text) || strings.Contains(body, secret) {
			t.Errorf("%v: %d %s", tc.err, rec.Code, body)
		}
	}
}
