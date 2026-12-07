package provider

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/openeverest/provider-ducklake/definition"
)

func TestInventoryStatusPublishesBoundedStaleReport(t *testing.T) {
	t.Parallel()

	observed := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	desired := &desiredLake{
		instanceName: "analytics",
		parameters: definition.Parameters{
			Operations: definition.Operations{
				Inventory: definition.InventorySpec{MaxAgeSeconds: 3600},
			},
		},
		image:            "duckdb/duckdb:1.5.6",
		ducklakeVersion:  "1.5.6",
		metadataSchema:   "ducklake_analytics",
		database:         "ducklake_analytics",
		cluster:          "catalog",
		dataPath:         "s3://lake/analytics/",
		storageSecretRef: "storage",
	}
	revision := inventoryRevision(desired)
	labels := operationLabels("analytics", operationInventory, revision)
	message, err := json.Marshal(inventoryReport{
		Kind:             "inventory",
		ObservedAt:       observed.Format(time.RFC3339),
		Tables:           2,
		Snapshots:        9,
		DataFiles:        12,
		DeleteFiles:      3,
		DataBytes:        4096,
		DeleteBytes:      512,
		LastWrite:        observed.Add(time.Hour).Format(time.RFC3339),
		CatalogReachable: true,
		StorageReachable: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	complete := batchv1.JobCondition{
		Type:               batchv1.JobComplete,
		Status:             corev1.ConditionTrue,
		LastTransitionTime: metav1.NewTime(observed.Add(time.Minute)),
	}
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "analytics-inventory-123456",
			Namespace:         "team-a",
			Labels:            labels,
			CreationTimestamp: metav1.NewTime(observed),
		},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{complete}},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      job.Name + "-pod",
			Namespace: "team-a",
			Labels:    map[string]string{"job-name": job.Name},
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{{
				State: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{Message: string(message)},
				},
			}},
		},
	}
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		batchv1.AddToScheme, corev1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	instance := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "analytics", Namespace: "team-a"},
	}
	ctx := controller.NewContext(
		t.Context(),
		fake.NewClientBuilder().WithScheme(scheme).WithObjects(job, pod).Build(),
		instance,
		"ducklake",
	)

	details, err := inventoryStatusDetails(ctx, desired)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"inventoryState":       "available",
		"inventoryFreshness":   "stale",
		"inventoryTables":      "2",
		"inventorySnapshots":   "9",
		"inventoryDataFiles":   "12",
		"inventoryDeleteFiles": "3",
		"inventoryDataBytes":   "4096",
		"inventoryDeleteBytes": "512",
		"catalogReachable":     "verified",
		"storageReachable":     "verified",
	} {
		if got := details[key]; got != want {
			t.Fatalf("%s = %q, want %q", key, got, want)
		}
	}
}

func TestMaintenanceSQLKeepsDestructiveFunctionsOutOfReport(t *testing.T) {
	t.Parallel()

	desired := &desiredLake{
		parameters: definition.Parameters{
			Operations: definition.Operations{
				Maintenance: definition.MaintenanceSpec{
					ExpireSnapshots: true,
					Compact:         true,
					CleanupOrphans:  true,
				},
			},
		},
	}
	safety := maintenanceSafety{
		Safe:          true,
		RecoveryFloor: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
	}
	report := maintenanceSQL(desired, "revision", maintenanceModeReport, safety, true)
	for _, forbidden := range []string{
		"ducklake_expire_snapshots(",
		"ducklake_merge_adjacent_files(",
	} {
		if strings.Contains(report, forbidden) {
			t.Fatalf("report SQL contains destructive function %q", forbidden)
		}
	}
	if !strings.Contains(report, "ducklake_cleanup_old_files('lake'") ||
		!strings.Contains(report, "dry_run => true") {
		t.Fatal("orphan report did not use the extension dry-run")
	}
	if !strings.Contains(report, "pg_try_advisory_xact_lock") {
		t.Fatal("maintenance report did not acquire the catalog concurrency lock")
	}
	if !strings.Contains(report, "revision := 'revision'") ||
		!strings.Contains(report, "mode := 'report'") ||
		!strings.Contains(report, "candidateSnapshots := (SELECT count(*)") {
		t.Fatal("maintenance report fields were not rendered in the declared order")
	}

	destructive := maintenanceSQL(
		desired, "revision", maintenanceModeDestructive, safety, true)
	for _, required := range []string{
		"ducklake_expire_snapshots(",
		"ducklake_merge_adjacent_files(",
		"dry_run => false",
		"reclaimedBytes",
	} {
		if !strings.Contains(destructive, required) {
			t.Fatalf("destructive SQL is missing %q", required)
		}
	}
}

func TestMaintenanceSafetyRequiresRecoveryAndVerifiedCapabilities(t *testing.T) {
	t.Parallel()

	desired := &desiredLake{
		instanceName: "analytics",
		parameters: definition.Parameters{
			Catalog: definition.CatalogReference{InstanceRef: "postgres"},
		},
		storageBackend:  storageSupportMatrix[backendOther],
		credentialClass: storageCredentialMaintenance,
	}
	instance := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "analytics", Namespace: "team-a"},
	}
	scheme := runtime.NewScheme()
	if err := corev1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	ctx := controller.NewContext(
		t.Context(),
		fake.NewClientBuilder().WithScheme(scheme).Build(),
		instance,
		"ducklake",
	)
	safety, err := maintenanceIsSafe(ctx, desired)
	if err != nil {
		t.Fatal(err)
	}
	if safety.Safe || safety.Reason != "StorageCapabilityUnverified" {
		t.Fatalf("safety = %+v, want an unverified-capability block", safety)
	}

	desired.storageBackend = storageSupportMatrix[backendSeaweedFS]
	safety, err = maintenanceIsSafe(ctx, desired)
	if err != nil {
		t.Fatal(err)
	}
	if safety.Safe || safety.Reason != "CatalogInstanceUnavailable" {
		t.Fatalf("safety = %+v, want a missing-recovery-window block", safety)
	}
}

func TestValidateMaintenanceRequiresOptInAndSafeCredential(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name   string
		params string
		want   int
	}{
		{
			name: "enabled without action",
			params: `{"catalog":{"instanceRef":"postgres"},"storage":{"name":"lake"},
			  "operations":{"maintenance":{"mode":"report"}}}`,
			want: 1,
		},
		{
			name: "invalid mode",
			params: `{"catalog":{"instanceRef":"postgres"},"storage":{"name":"lake"},
			  "operations":{"maintenance":{"mode":"automatic","compact":true}}}`,
			want: 1,
		},
		{
			name: "destructive read only",
			params: `{"catalog":{"instanceRef":"postgres"},"storage":{"name":"lake",
			  "credentialClass":"read-only","credentialSecretRef":"scoped"},
			  "operations":{"maintenance":{"mode":"destructive","compact":true}}}`,
			want: 1,
		},
		{
			name: "report defaults are valid",
			params: `{"catalog":{"instanceRef":"postgres"},"storage":{"name":"lake"},
			  "operations":{"maintenance":{"mode":"report","compact":true}}}`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := (&Provider{}).Validate(controller.ValidationInput{
				Instance: instanceWithParameters(tt.params),
			})
			if got := len(result.Errors); got != tt.want {
				t.Fatalf("validation errors = %d, want %d: %v", got, tt.want, result.Errors)
			}
		})
	}
}
