package observability

import (
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
)

// Metrics wraps the core telemetry collector for auth-svc.
type Metrics struct {
	*telemetry.Metrics
}

// NewMetrics creates a new auth-svc Metrics instance.
func NewMetrics() *Metrics {
	return &Metrics{
		Metrics: telemetry.NewMetrics("auth_svc"),
	}
}

// IncLoginSuccess tracks successful user authentications.
func (m *Metrics) IncLoginSuccess() {
	m.IncCounter("auth_login_success_total", "Total successful logins.")
}

// IncLoginFailure tracks failed user authentications.
func (m *Metrics) IncLoginFailure() {
	m.IncCounter("auth_login_failures_total", "Total failed logins.")
}
