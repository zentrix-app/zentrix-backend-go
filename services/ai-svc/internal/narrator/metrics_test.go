package narrator

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
)

func TestClaude_CountsCallsAndTokens(t *testing.T) {
	const reply = `{"id":"m","type":"message","role":"assistant","model":"m","stop_reason":%STOP%,"content":[{"type":"text","text":"{\"answer\":\"You earned %N% USD.\"}"}],"usage":{"input_tokens":100,"output_tokens":20}}`
	status, body := http.StatusOK, ""
	release := make(chan struct{})
	hang := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hang {
			<-release
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	defer close(release)

	metrics := telemetry.NewMetrics("ai_test")
	c := New("test-key", "", srv.URL, 5*time.Second).WithMetrics(metrics)
	chat := func(ctx context.Context) error {
		_, err := c.Chat(ctx, "en", map[string]any{"income": decimal.NewFromInt(12)}, "draft", "q", nil)
		return err
	}
	answer := func(stop, n string) string {
		return strings.NewReplacer("%STOP%", stop, "%N%", n).Replace(reply)
	}

	body = answer(`"end_turn"`, "12")
	if err := chat(context.Background()); err != nil {
		t.Fatal(err)
	}
	body = answer(`"end_turn"`, "99") // not in the facts
	_ = chat(context.Background())
	body = answer(`"max_tokens"`, "12")
	_ = chat(context.Background())
	status, body = http.StatusBadRequest, `{"type":"error","error":{"type":"invalid_request_error","message":"no"}}`
	_ = chat(context.Background())
	hang = true
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	time.AfterFunc(50*time.Millisecond, cancel)
	_ = chat(ctx)

	families, err := metrics.Registry().Gather()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, f := range families {
		for _, s := range f.GetMetric() {
			key := f.GetName()
			for _, l := range s.GetLabel() {
				key += "/" + l.GetValue()
			}
			got[key] = s.GetCounter().GetValue() + float64(s.GetHistogram().GetSampleCount())
		}
	}
	for key, want := range map[string]float64{
		"zentrix_ai_model_calls_total/ok/chat":       1,
		"zentrix_ai_model_calls_total/unusable/chat": 2,
		"zentrix_ai_model_calls_total/error/chat":    1,
		"zentrix_ai_model_calls_total/canceled/chat": 1,
		"zentrix_ai_model_calls_total/ok/briefing":   0,
		"zentrix_ai_model_duration_seconds/chat":     5,
		// Refused answers are billed too.
		"zentrix_ai_model_tokens_total/input":  300,
		"zentrix_ai_model_tokens_total/output": 60,
	} {
		if v, ok := got[key]; !ok || v != want {
			t.Errorf("%s = %v (present: %v), want %v", key, v, ok, want)
		}
	}
}
