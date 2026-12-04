package provider

import (
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"k8s.io/apimachinery/pkg/types"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"

	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
)

var getProviderMetrics = sync.OnceValue(func() *providerMetrics {
	metrics := &providerMetrics{
		initialized: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "ducklake_instance_initialized",
			Help: "Whether the active DuckLake initialization revision completed.",
		}, []string{"namespace", "instance"}),
		available: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "ducklake_instance_available",
			Help: "Whether the provider has verified a connection contract for the Instance.",
		}, []string{"namespace", "instance"}),
		lastVerified: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "ducklake_instance_last_verified_unix",
			Help: "Unix timestamp of the last completed catalog and data-path verification.",
		}, []string{"namespace", "instance"}),
		info: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "ducklake_instance_info",
			Help: "Selected DuckLake instance compatibility information.",
		}, []string{"namespace", "instance", "revision", "duckdb_version"}),
	}
	ctrlmetrics.Registry.MustRegister(
		metrics.initialized,
		metrics.available,
		metrics.lastVerified,
		metrics.info,
	)
	return metrics
})

type providerMetrics struct {
	initialized  *prometheus.GaugeVec
	available    *prometheus.GaugeVec
	lastVerified *prometheus.GaugeVec
	info         *prometheus.GaugeVec
}

func observeInstance(c *controller.Context, desired *desiredLake, ready bool, verifiedAt int64) {
	metrics := getProviderMetrics()
	labels := prometheus.Labels{"namespace": c.Namespace(), "instance": c.Name()}
	if ready {
		metrics.initialized.With(labels).Set(1)
		metrics.available.With(labels).Set(1)
		metrics.lastVerified.With(labels).Set(float64(verifiedAt))
	} else {
		metrics.initialized.With(labels).Set(0)
		metrics.available.With(labels).Set(0)
	}
	metrics.info.DeletePartialMatch(prometheus.Labels{
		"namespace": c.Namespace(),
		"instance":  c.Name(),
	})
	metrics.info.With(prometheus.Labels{
		"namespace":      c.Namespace(),
		"instance":       c.Name(),
		"revision":       initializationRevision(desired),
		"duckdb_version": desired.ducklakeVersion,
	}).Set(1)
}

func forgetInstanceMetrics(c *controller.Context) {
	metrics := getProviderMetrics()
	key := types.NamespacedName{Namespace: c.Namespace(), Name: c.Name()}
	labels := prometheus.Labels{"namespace": key.Namespace, "instance": key.Name}
	metrics.initialized.Delete(labels)
	metrics.available.Delete(labels)
	metrics.lastVerified.Delete(labels)
	metrics.info.DeletePartialMatch(labels)
}
