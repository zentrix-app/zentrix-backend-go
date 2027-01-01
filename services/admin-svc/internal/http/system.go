package http

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/response"
)

const (
	monitoringTimeout  = 3 * time.Second
	maxMonitoringBytes = 2 << 20

	envLabelStaging = "staging"
	severityNone    = "none"

	metricBackup        = "zentrix_backup_last_success_timestamp_seconds"
	metricOffsiteBackup = "zentrix_backup_offsite_last_success_timestamp_seconds"
	metricProbe         = "probe_success"
	// One query for everything the page shows besides the alerts.
	systemQuery = `{__name__=~"` + metricBackup + `|` + metricOffsiteBackup + `|` + metricProbe + `"}`
)

// WithdrawalPolicy is what guards payouts. It is read only on purpose: a stolen admin session must not be able to raise it.
type WithdrawalPolicy struct {
	// MaxAmount is the lower of the configured cap and what the vault allows now.
	MaxAmount             decimal.Decimal `json:"max_amount" swaggertype:"string"`
	ApprovalThreshold     decimal.Decimal `json:"approval_threshold" swaggertype:"string"`
	OperatorApprovalMax   decimal.Decimal `json:"operator_approval_max" swaggertype:"string"`
	WalletCooldownSeconds int64           `json:"wallet_cooldown_seconds"`
	RequiredConfirmations int64           `json:"required_confirmations"`
}

// SystemInfo is what the running server knows about itself.
type SystemInfo struct {
	Environment string `json:"environment"`
	// Commit is empty for a local build.
	Commit      string           `json:"commit"`
	StartedAt   time.Time        `json:"started_at"`
	EmailSender string           `json:"email_sender" enums:"smtp,mock"`
	Withdrawals WithdrawalPolicy `json:"withdrawals"`
}

// MonitoringState says whether the figures of Monitoring can be trusted.
type MonitoringState string

const (
	MonitoringOK            MonitoringState = "OK"
	MonitoringNotConfigured MonitoringState = "NOT_CONFIGURED"
	MonitoringUnreachable   MonitoringState = "UNREACHABLE"
)

type SystemAlert struct {
	Name     string    `json:"name"`
	Severity string    `json:"severity"`
	Service  string    `json:"service"`
	Summary  string    `json:"summary"`
	Since    time.Time `json:"since"`
}

type ServiceProbe struct {
	Service string `json:"service"`
	Up      bool   `json:"up"`
}

// Monitoring is what Prometheus knows; the lists are empty and the times null unless State is OK.
type Monitoring struct {
	State    MonitoringState `json:"state" enums:"OK,NOT_CONFIGURED,UNREACHABLE"`
	Alerts   []SystemAlert   `json:"alerts"`
	Services []ServiceProbe  `json:"services"`
	// BackupAt is the last verified database backup on the server itself.
	BackupAt *time.Time `json:"backup_at"`
	// OffsiteBackupAt is the last copy outside the server; null means there is none.
	OffsiteBackupAt *time.Time `json:"offsite_backup_at"`
}

type SystemStatus struct {
	SystemInfo
	Monitoring Monitoring `json:"monitoring"`
}

// SystemSource supplies the system page; a nil Info reports an empty SystemInfo.
type SystemSource struct {
	Info func() SystemInfo
	// PrometheusURL is the internal address of Prometheus; empty when this environment has none.
	PrometheusURL string
}

// System godoc
// @Summary Show the state of the whole system (SUPER_ADMIN)
// @Description Running version, payout limits, and from Prometheus: firing alerts, service probes and backups. Staging alerts are left out. Nothing here can be changed through the API.
// @Tags Operations
// @Produce json
// @Security BearerAuth
// @Success 200 {object} response.ResponseModel{data=SystemStatus}
// @Failure 401 {object} response.ResponseModel "Unauthorized"
// @Failure 403 {object} response.ResponseModel "Super admin access required"
// @Router /admin/system [get]
func (h *Handler) System(c echo.Context) error {
	var s SystemStatus
	if h.system.Info != nil {
		s.SystemInfo = h.system.Info()
	}
	s.Monitoring = h.monitoring(c.Request().Context())
	return response.Success(c, http.StatusOK, "ok", s)
}

// monitoring never fails the page: the version and limits matter most when monitoring is down.
func (h *Handler) monitoring(ctx context.Context) Monitoring {
	empty := Monitoring{State: MonitoringNotConfigured, Alerts: []SystemAlert{}, Services: []ServiceProbe{}}
	if h.system.PrometheusURL == "" {
		return empty
	}
	ctx, cancel := context.WithTimeout(ctx, monitoringTimeout)
	defer cancel()
	m, err := readMonitoring(ctx, strings.TrimRight(h.system.PrometheusURL, "/"))
	if err != nil {
		h.log.WithContext(ctx).Warn("prometheus cannot be read", logger.Error(err))
		empty.State = MonitoringUnreachable
		return empty
	}
	return m
}

func readMonitoring(ctx context.Context, base string) (Monitoring, error) {
	m := Monitoring{State: MonitoringOK, Alerts: []SystemAlert{}, Services: []ServiceProbe{}}

	var alerts struct {
		Alerts []struct {
			Labels, Annotations map[string]string
			State               string
			ActiveAt            time.Time
		}
	}
	if err := getPrometheus(ctx, base+"/api/v1/alerts", &alerts); err != nil {
		return m, err
	}
	for _, a := range alerts.Alerts {
		severity := a.Labels["severity"]
		if a.State != "firing" || severity == severityNone || a.Labels["env"] == envLabelStaging {
			continue
		}
		m.Alerts = append(m.Alerts, SystemAlert{Name: a.Labels["alertname"], Severity: severity, Service: a.Labels["service"],
			Summary: a.Annotations["summary"], Since: a.ActiveAt})
	}

	var samples struct {
		Result []struct {
			Metric map[string]string
			// Value is [unix time, "number"].
			Value [2]any
		}
	}
	if err := getPrometheus(ctx, base+"/api/v1/query?query="+url.QueryEscape(systemQuery), &samples); err != nil {
		return m, err
	}
	for _, s := range samples.Result {
		if s.Metric["env"] == envLabelStaging {
			continue
		}
		text, _ := s.Value[1].(string)
		v, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return m, fmt.Errorf("sample of %s: %w", s.Metric["__name__"], err)
		}
		switch s.Metric["__name__"] {
		case metricProbe:
			m.Services = append(m.Services, ServiceProbe{Service: s.Metric["service"], Up: v == 1})
		case metricBackup:
			m.BackupAt = unixTime(v)
		case metricOffsiteBackup:
			m.OffsiteBackupAt = unixTime(v)
		}
	}
	return m, nil
}

// unixTime maps 0 to nil: the backup script writes 0 until the first success.
func unixTime(seconds float64) *time.Time {
	if seconds <= 0 {
		return nil
	}
	t := time.Unix(int64(seconds), 0).UTC()
	return &t
}

func getPrometheus(ctx context.Context, address string, data any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("prometheus answered %d", res.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(res.Body, maxMonitoringBytes)).Decode(&struct{ Data any }{data})
}
