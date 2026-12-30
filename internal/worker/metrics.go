package worker

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// workerMetrics owns the worker-local collectors. The registry is private so a
// second worker (or a test fixture) never collides with the default registry.
// Labels deliberately exclude tenant and job IDs.
type workerMetrics struct {
	registry  *prometheus.Registry
	claimed   prometheus.Counter
	duration  prometheus.Histogram
	stages    *prometheus.HistogramVec
	failures  *prometheus.CounterVec
	reclaimed *prometheus.CounterVec
	handler   http.Handler
}

func newWorkerMetrics() *workerMetrics {
	registry := prometheus.NewRegistry()
	m := &workerMetrics{
		registry: registry,
		claimed: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "sandbox_jobs_claimed_total",
			Help: "Jobs claimed from the queue by this worker.",
		}),
		duration: prometheus.NewHistogram(prometheus.HistogramOpts{
			Name:    "sandbox_job_duration_seconds",
			Help:    "Wall-clock time spent executing a claimed job.",
			Buckets: prometheus.DefBuckets,
		}),
		stages: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "sandbox_job_stage_duration_seconds",
			Help:    "Time spent in one stage of a claimed job, by stage.",
			Buckets: prometheus.ExponentialBuckets(0.001, 2, 16),
		}, []string{"stage"}),
		failures: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "sandbox_job_failures_total",
			Help: "Completed job attempts by failure reason.",
		}, []string{"failure_reason"}),
		reclaimed: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "sandbox_leases_reclaimed_total",
			Help: "Expired leases reclaimed, by outcome: requeued or exhausted.",
		}, []string{"outcome"}),
	}
	registry.MustRegister(m.claimed, m.duration, m.stages, m.failures, m.reclaimed)
	m.handler = promhttp.HandlerFor(registry, promhttp.HandlerOpts{})
	return m
}

// MetricsHandler exposes the worker's private registry on the dedicated
// WORKER_METRICS_ADDR listener.
func (w *Worker) MetricsHandler() http.Handler {
	return w.metrics.handler
}
