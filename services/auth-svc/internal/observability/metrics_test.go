package observability

import (
	"strings"
	"testing"
)

func TestMetricsHandler(t *testing.T) {
	metrics := NewMetrics()
	metrics.IncBinanceError()
	metrics.SetOutboxPending(3)

	var output strings.Builder
	writeMetric(&output, "test_counter", "counter", 2)
	if !strings.Contains(output.String(), "test_counter 2") {
		t.Fatalf("unexpected metric output: %s", output.String())
	}
}
