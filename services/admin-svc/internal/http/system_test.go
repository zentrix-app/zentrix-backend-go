package http

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
)

const alertsBody = `{"status":"success","data":{"alerts":[
 {"labels":{"alertname":"BackupStale","severity":"critical","service":"postgres-backup","env":"host"},"annotations":{"summary":"stale"},"state":"firing","activeAt":"2027-01-01T01:02:03Z"},
 {"labels":{"alertname":"Watchdog","severity":"none"},"annotations":{},"state":"firing","activeAt":"2027-01-01T01:02:03Z"},
 {"labels":{"alertname":"NotYet","severity":"warning"},"annotations":{},"state":"pending","activeAt":"2027-01-01T01:02:03Z"},
 {"labels":{"alertname":"StagingDown","severity":"critical","env":"staging"},"annotations":{},"state":"firing","activeAt":"2027-01-01T01:02:03Z"}]}}`

const samplesBody = `{"status":"success","data":{"resultType":"vector","result":[
 {"metric":{"__name__":"probe_success","service":"zentrix-broker-svc","env":"production"},"value":[1798790400.1,"1"]},
 {"metric":{"__name__":"probe_success","service":"zentrix-api-public","env":"production"},"value":[1798790400.1,"0"]},
 {"metric":{"__name__":"probe_success","service":"zentrix-broker-svc-staging","env":"staging"},"value":[1798790400.1,"0"]},
 {"metric":{"__name__":"zentrix_backup_last_success_timestamp_seconds","env":"host"},"value":[1798790400.1,"1798761600"]}]}}`

func systemStatus(t *testing.T, prometheus string) SystemStatus {
	t.Helper()
	h := &Handler{log: logger.NewNopLogger(), system: SystemSource{
		Info: func() SystemInfo { return SystemInfo{Commit: "abc"} }, PrometheusURL: prometheus}}
	c := ctx("")
	if err := h.System(c); err != nil {
		t.Fatal(err)
	}
	rec := c.Response().Writer.(*httptest.ResponseRecorder)
	var body struct{ Data SystemStatus }
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("status %d, err %v", rec.Code, err)
	}
	if body.Data.Commit != "abc" || body.Data.Monitoring.Alerts == nil || body.Data.Monitoring.Services == nil {
		t.Fatalf("status = %s", rec.Body)
	}
	return body.Data
}

func TestSystemReadsPrometheus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/alerts" {
			_, _ = w.Write([]byte(alertsBody))
			return
		}
		_, _ = w.Write([]byte(samplesBody))
	}))
	defer srv.Close()
	m := systemStatus(t, srv.URL+"/").Monitoring
	if m.State != MonitoringOK || len(m.Alerts) != 1 || m.Alerts[0].Name != "BackupStale" || m.Alerts[0].Summary != "stale" || m.Alerts[0].Since.IsZero() {
		t.Errorf("only the production alert that fires should be listed: %+v", m)
	}
	if len(m.Services) != 2 || !m.Services[0].Up || m.Services[1].Up {
		t.Errorf("services = %+v", m.Services)
	}
	if m.BackupAt == nil || m.BackupAt.Unix() != 1798761600 || m.OffsiteBackupAt != nil {
		t.Errorf("backup = %v offsite = %v", m.BackupAt, m.OffsiteBackupAt)
	}
}

// An unreadable Prometheus must not look like a healthy system, nor hide the version.
func TestSystemWithoutMonitoring(t *testing.T) {
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer failing.Close()
	garbage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) }))
	defer garbage.Close()
	for address, want := range map[string]MonitoringState{
		"": MonitoringNotConfigured, failing.URL: MonitoringUnreachable, garbage.URL: MonitoringUnreachable, "http://127.0.0.1:1": MonitoringUnreachable,
	} {
		if got := systemStatus(t, address).Monitoring.State; got != want {
			t.Errorf("%q: state = %s, want %s", address, got, want)
		}
	}
}
