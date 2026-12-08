package provider

import (
	"sync"
	"time"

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
		inventoryFresh: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "ducklake_inventory_fresh",
			Help: "Whether the latest bounded DuckLake inventory report is within its configured freshness window.",
		}, []string{"namespace", "instance"}),
		inventoryTables: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "ducklake_inventory_tables",
			Help: "Tables reported by the latest DuckLake metadata inventory.",
		}, []string{"namespace", "instance"}),
		inventorySnapshots: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "ducklake_inventory_snapshots",
			Help: "Snapshots reported by the latest DuckLake metadata inventory.",
		}, []string{"namespace", "instance"}),
		inventoryFiles: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "ducklake_inventory_files",
			Help: "Files reported by the latest DuckLake metadata inventory.",
		}, []string{"namespace", "instance", "kind"}),
		inventoryBytes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "ducklake_inventory_bytes",
			Help: "Bytes reported by the latest DuckLake metadata inventory.",
		}, []string{"namespace", "instance", "kind"}),
		maintenanceReclaimedBytes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "ducklake_maintenance_reclaimed_bytes",
			Help: "Bytes conservatively reclaimed by the latest successful DuckLake maintenance run.",
		}, []string{"namespace", "instance"}),
		maintenanceFailed: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "ducklake_maintenance_failed",
			Help: "Whether the latest DuckLake maintenance Job failed.",
		}, []string{"namespace", "instance"}),
		maintenanceLastRun: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "ducklake_maintenance_last_run_unix",
			Help: "Unix timestamp of the latest successful DuckLake maintenance report or action.",
		}, []string{"namespace", "instance"}),
	}
	ctrlmetrics.Registry.MustRegister(
		metrics.initialized,
		metrics.available,
		metrics.lastVerified,
		metrics.info,
		metrics.inventoryFresh,
		metrics.inventoryTables,
		metrics.inventorySnapshots,
		metrics.inventoryFiles,
		metrics.inventoryBytes,
		metrics.maintenanceReclaimedBytes,
		metrics.maintenanceFailed,
		metrics.maintenanceLastRun,
	)
	return metrics
})

type providerMetrics struct {
	initialized               *prometheus.GaugeVec
	available                 *prometheus.GaugeVec
	lastVerified              *prometheus.GaugeVec
	info                      *prometheus.GaugeVec
	inventoryFresh            *prometheus.GaugeVec
	inventoryTables           *prometheus.GaugeVec
	inventorySnapshots        *prometheus.GaugeVec
	inventoryFiles            *prometheus.GaugeVec
	inventoryBytes            *prometheus.GaugeVec
	maintenanceReclaimedBytes *prometheus.GaugeVec
	maintenanceFailed         *prometheus.GaugeVec
	maintenanceLastRun        *prometheus.GaugeVec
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
	metrics.inventoryFresh.Delete(labels)
	metrics.inventoryTables.Delete(labels)
	metrics.inventorySnapshots.Delete(labels)
	metrics.inventoryFiles.DeletePartialMatch(labels)
	metrics.inventoryBytes.DeletePartialMatch(labels)
	metrics.maintenanceReclaimedBytes.Delete(labels)
	metrics.maintenanceFailed.Delete(labels)
	metrics.maintenanceLastRun.Delete(labels)
}

func observeInventory(c *controller.Context, report *inventoryReport, freshness string) {
	metrics := getProviderMetrics()
	labels := prometheus.Labels{"namespace": c.Namespace(), "instance": c.Name()}
	fresh := 0.0
	if freshness == "fresh" {
		fresh = 1
	}

	metrics.inventoryFresh.With(labels).Set(fresh)
	metrics.inventoryTables.With(labels).Set(float64(report.Tables))
	metrics.inventorySnapshots.With(labels).Set(float64(report.Snapshots))
	metrics.inventoryFiles.With(prometheus.Labels{
		"namespace": c.Namespace(), "instance": c.Name(), "kind": "data",
	}).Set(float64(report.DataFiles))
	metrics.inventoryFiles.With(prometheus.Labels{
		"namespace": c.Namespace(), "instance": c.Name(), "kind": "delete",
	}).Set(float64(report.DeleteFiles))
	metrics.inventoryBytes.With(prometheus.Labels{
		"namespace": c.Namespace(), "instance": c.Name(), "kind": "data",
	}).Set(float64(report.DataBytes))
	metrics.inventoryBytes.With(prometheus.Labels{
		"namespace": c.Namespace(), "instance": c.Name(), "kind": "delete",
	}).Set(float64(report.DeleteBytes))
}

func observeInventoryFreshness(c *controller.Context, fresh bool) {
	metrics := getProviderMetrics()
	value := 0.0
	if fresh {
		value = 1
	}
	metrics.inventoryFresh.With(prometheus.Labels{
		"namespace": c.Namespace(),
		"instance":  c.Name(),
	}).Set(value)
}

func observeMaintenance(
	c *controller.Context,
	report *maintenanceReport,
	failed bool,
	_ string,
) {
	metrics := getProviderMetrics()
	labels := prometheus.Labels{"namespace": c.Namespace(), "instance": c.Name()}
	if failed {
		metrics.maintenanceFailed.With(labels).Set(1)
		return
	}
	metrics.maintenanceFailed.With(labels).Set(0)
	if report == nil {
		return
	}
	metrics.maintenanceReclaimedBytes.With(labels).Set(float64(report.ReclaimedBytes))
	if observed, err := time.Parse(time.RFC3339, report.ObservedAt); err == nil {
		metrics.maintenanceLastRun.With(labels).Set(float64(observed.Unix()))
	}
}
