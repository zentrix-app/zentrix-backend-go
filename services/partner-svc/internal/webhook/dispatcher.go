package webhook

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/contracts"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/database"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/logger"
	"github.com/zentrix-app/zentrix-backend-go/pkg/core/telemetry"
	"github.com/zentrix-app/zentrix-backend-go/services/partner-svc/internal/repository"
)

// EventTest is the type of the event an admin sends by hand; it cannot be subscribed to.
const EventTest contracts.PartnerEventType = "webhook.test"

const (
	pollInterval = 2 * time.Second
	// claimLease must outlast sendTimeout plus recording the result, or a second worker would send the same delivery.
	claimLease    = time.Minute
	recordTimeout = 10 * time.Second
	maxParallel   = 16
	// maxPerEndpoint keeps one slow receiver from holding every slot.
	maxPerEndpoint = 2
	// deliveryRetention is how long the delivery history stays readable for admins.
	deliveryRetention = 30 * 24 * time.Hour
)

// retryDelays is the wait after each failed attempt; the attempt after the last one is final.
var retryDelays = []time.Duration{time.Minute, 5 * time.Minute, 30 * time.Minute, 2 * time.Hour, 12 * time.Hour}

// Dispatcher turns partner events into deliveries and sends the due ones. Any number of processes may run one.
type Dispatcher struct {
	repo   *repository.Repository
	log    logger.Logger
	client *http.Client

	attempts *prometheus.CounterVec
	duration *prometheus.HistogramVec

	mu   sync.Mutex
	busy map[uuid.UUID]int
	jobs int

	wake     chan struct{}
	stop     chan struct{}
	stopOnce sync.Once
	wg       sync.WaitGroup

	cancelPrune context.CancelFunc
}

// NewDispatcher allows http and internal receivers only with allowPrivate, which is for local development.
func NewDispatcher(repo *repository.Repository, allowPrivate bool, log logger.Logger) *Dispatcher {
	return &Dispatcher{repo: repo, log: log, client: newClient(allowPrivate), busy: map[uuid.UUID]int{},
		wake: make(chan struct{}, 1), stop: make(chan struct{})}
}

// WithMetrics counts the attempts and times the receivers; without it nothing is measured.
func (d *Dispatcher) WithMetrics(m *telemetry.Metrics) *Dispatcher {
	if m == nil {
		return d
	}
	d.attempts = m.GetOrCreateCounterVec(prometheus.CounterOpts{
		Name: "zentrix_partner_webhook_attempts_total",
		Help: "Webhook attempts by result (delivered, retry, given_up), without test events.",
	}, []string{"result"})
	d.duration = m.GetOrCreateHistogramVec(prometheus.HistogramOpts{
		Name:    "zentrix_partner_webhook_duration_seconds",
		Help:    "How long webhook receivers take to answer, without test events.",
		Buckets: telemetry.DurationBuckets,
	}, []string{"result"})
	for _, result := range attemptResults {
		d.attempts.WithLabelValues(result)
	}
	return d
}

// attemptResults names the status an attempt leaves its delivery in.
var attemptResults = map[string]string{
	repository.DeliveryDelivered: "delivered", repository.DeliveryPending: "retry", repository.DeliveryFailed: "given_up",
}

func (d *Dispatcher) observe(res repository.Result) {
	if d.attempts == nil {
		return
	}
	result := attemptResults[res.Status]
	d.attempts.WithLabelValues(result).Inc()
	if res.LatencyMS != nil {
		d.duration.WithLabelValues(result).Observe(float64(*res.LatencyMS) / 1000)
	}
}

// HandleEvent is the bus handler: an error makes the outbox publish the event again, which is safe because
// deliveries are unique per endpoint and event id.
func (d *Dispatcher) HandleEvent(ctx context.Context, _ string, payload []byte) error {
	var ev contracts.PartnerEvent
	if err := json.Unmarshal(payload, &ev); err != nil || ev.ID == uuid.Nil || ev.TenantID == uuid.Nil || ev.Type == "" {
		// Publishing it again cannot fix it.
		d.log.WithContext(ctx).Error("partner event dropped: malformed payload", logger.Int("bytes", len(payload)))
		return nil
	}
	if err := d.repo.Enqueue(ctx, ev, payload); err != nil {
		return err
	}
	d.signal()
	return nil
}

func (d *Dispatcher) signal() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// Start runs the sending loop and the clean-up of old deliveries until Stop or ctx ends.
func (d *Dispatcher) Start(ctx context.Context) {
	pruneCtx, cancel := context.WithCancel(ctx)
	d.cancelPrune = cancel
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		database.PruneLoop(pruneCtx, func(ctx context.Context, limit int) (int64, error) {
			return d.repo.DeleteOldDeliveries(ctx, time.Now().Add(-deliveryRetention), limit)
		}, func(err error) {
			d.log.Warn("old webhook deliveries not deleted", logger.Error(err))
		})
	}()
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		tick := time.NewTicker(pollInterval)
		defer tick.Stop()
		for {
			for d.dispatchNext(ctx) {
			}
			select {
			case <-ctx.Done():
				return
			case <-d.stop:
				return
			case <-d.wake:
			case <-tick.C:
			}
		}
	}()
}

// Stop ends the loop and waits for the attempts in flight, at most until ctx ends; an abandoned one is sent again after its lease.
func (d *Dispatcher) Stop(ctx context.Context) error {
	d.stopOnce.Do(func() { close(d.stop) })
	if d.cancelPrune != nil {
		d.cancelPrune()
	}
	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// dispatchNext claims one due delivery and sends it in the background; false means nothing is due or every slot is taken.
func (d *Dispatcher) dispatchNext(ctx context.Context) bool {
	select {
	case <-d.stop:
		return false
	case <-ctx.Done():
		return false
	default:
	}
	full, ok := d.fullEndpoints()
	if !ok {
		return false
	}
	j, err := d.repo.Claim(ctx, claimLease, full)
	if err != nil {
		d.log.WithContext(ctx).Error("claim webhook delivery failed", logger.Error(err))
		return false
	}
	if j == nil {
		return false
	}
	d.track(j.EndpointID, 1)
	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		defer d.signal()
		defer d.track(j.EndpointID, -1)
		d.attempt(ctx, j, false)
	}()
	return true
}

func (d *Dispatcher) fullEndpoints() ([]uuid.UUID, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.jobs >= maxParallel {
		return nil, false
	}
	var full []uuid.UUID
	for id, n := range d.busy {
		if n >= maxPerEndpoint {
			full = append(full, id)
		}
	}
	return full, true
}

func (d *Dispatcher) track(endpoint uuid.UUID, delta int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.jobs += delta
	if d.busy[endpoint] += delta; d.busy[endpoint] == 0 {
		delete(d.busy, endpoint)
	}
}

// attempt sends a claimed delivery once and records the result; final means no retry whatever happens.
func (d *Dispatcher) attempt(ctx context.Context, j *repository.Job, final bool) {
	ctx = logger.ContextWithRequestID(ctx, j.RequestID)
	var res repository.Result
	if secret, err := d.repo.Secret(j); err != nil {
		d.log.WithContext(ctx).Error("webhook signing secret cannot be read", logger.String("endpoint_id", j.EndpointID.String()), logger.Error(err))
		res = failed("Không đọc được khóa ký của webhook")
	} else {
		res = send(ctx, d.client, j, secret)
	}
	if res.Status == repository.DeliveryFailed && !final && j.Attempt <= len(retryDelays) {
		res.Status, res.RetryIn = repository.DeliveryPending, retryDelays[j.Attempt-1]
	}
	if !final { // only test events are final from the start
		d.observe(res)
	}
	if res.Status != repository.DeliveryDelivered {
		d.log.WithContext(ctx).Warn("webhook attempt failed", logger.String("delivery_id", j.ID.String()), logger.String("endpoint_id", j.EndpointID.String()),
			logger.String("event_id", j.EventID.String()), logger.Int("attempt", j.Attempt), logger.Bool("will_retry", res.Status == repository.DeliveryPending),
			logger.String("reason", res.Error))
	}
	// The result must be stored even when shutdown began during the call.
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordTimeout)
	defer cancel()
	if err := d.repo.Finish(rctx, j, res); err != nil {
		d.log.WithContext(ctx).Error("webhook result not recorded, it will be sent again", logger.String("delivery_id", j.ID.String()), logger.Error(err))
	}
}

// SendTest delivers a test event right away, once, and returns how it went.
func (d *Dispatcher) SendTest(ctx context.Context, admin, tenant, endpoint uuid.UUID) (*repository.Delivery, error) {
	ev := contracts.PartnerEvent{ID: uuid.New(), Type: EventTest, TenantID: tenant, OccurredAt: time.Now().UTC().Truncate(time.Second),
		Data: map[string]any{"message": "Zentrix webhook test"}}
	payload, err := json.Marshal(ev)
	if err != nil {
		return nil, err
	}
	// An admin leaving the page must not turn the test into a retried delivery.
	ctx = context.WithoutCancel(ctx)
	j, err := d.repo.CreateTest(ctx, admin, tenant, endpoint, ev, payload, claimLease)
	if err != nil {
		return nil, err
	}
	d.attempt(ctx, j, true)
	return d.repo.GetDelivery(ctx, tenant, j.ID)
}
