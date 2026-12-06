package provider

import (
	"testing"
	"time"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/openeverest/provider-ducklake/definition"
)

func TestBuildRecoveryDetails(t *testing.T) {
	t.Parallel()

	earliest := metav1.NewTime(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	latest := metav1.NewTime(time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC))
	catalog := &corev1alpha1.Instance{
		Status: corev1alpha1.InstanceStatus{
			Backup: &corev1alpha1.InstanceBackupStatus{
				Storages: []corev1alpha1.InstanceBackupStorageStatus{
					{
						Name: "catalog-s3",
						PITR: &corev1alpha1.InstanceBackupStoragePITRStatus{
							State:                  corev1alpha1.PITRStateAvailable,
							EarliestRestorableTime: &earliest,
							LatestRestorableTime:   &latest,
						},
					},
				},
			},
		},
	}

	t.Run("available", func(t *testing.T) {
		desired := recoveryTestDesired(storageSupportMatrix[backendSeaweedFS])
		details := buildRecoveryDetails(desired, catalog)

		assertRecoveryDetail(t, details, "recoveryContractVersion", "v1")
		assertRecoveryDetail(t, details, "recoveryMode", "catalog-pitr-plus-retained-objects")
		assertRecoveryDetail(t, details, "recoveryState", "configured")
		assertRecoveryDetail(t, details, "recoveryReason", "ContractValid")
		assertRecoveryDetail(t, details, "recoveryCatalogStorage", "catalog-s3")
		assertRecoveryDetail(t, details, "recoveryEarliestTime", "2026-12-01T10:00:00Z")
		assertRecoveryDetail(t, details, "recoveryLatestTime", "2026-12-05T10:00:00Z")
		assertRecoveryDetail(t, details, "recoveryObjectRetention", "provider-retain-all")
	})

	t.Run("direct cluster is unsupported", func(t *testing.T) {
		desired := recoveryTestDesired(storageSupportMatrix[backendSeaweedFS])
		desired.parameters.Catalog.InstanceRef = ""
		desired.parameters.Catalog.Cluster = "catalog"

		details := buildRecoveryDetails(desired, catalog)
		assertRecoveryDetail(t, details, "recoveryState", "unsupported")
		assertRecoveryDetail(t, details, "recoveryReason", "CatalogInstanceRefRequired")
	})

	t.Run("unverified storage is unsupported", func(t *testing.T) {
		desired := recoveryTestDesired(storageSupportMatrix[backendOther])
		details := buildRecoveryDetails(desired, catalog)

		assertRecoveryDetail(t, details, "recoveryState", "unsupported")
		assertRecoveryDetail(t, details, "recoveryReason", "ObjectRecoveryUnverified")
	})

	t.Run("missing catalog PITR is unavailable", func(t *testing.T) {
		desired := recoveryTestDesired(storageSupportMatrix[backendSeaweedFS])
		catalogWithoutPITR := catalog.DeepCopy()
		catalogWithoutPITR.Status.Backup.Storages[0].PITR.State = corev1alpha1.PITRStateUnavailable

		details := buildRecoveryDetails(desired, catalogWithoutPITR)
		assertRecoveryDetail(t, details, "recoveryState", "unavailable")
		assertRecoveryDetail(t, details, "recoveryReason", "CatalogPITRUnavailable")
	})
}

func TestCatalogRecoveryWindowSelectsOldestContiguousWindow(t *testing.T) {
	t.Parallel()

	early := metav1.NewTime(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	later := metav1.NewTime(time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC))
	latest := metav1.NewTime(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC))
	catalog := &corev1alpha1.Instance{
		Status: corev1alpha1.InstanceStatus{
			Backup: &corev1alpha1.InstanceBackupStatus{
				Storages: []corev1alpha1.InstanceBackupStorageStatus{
					{
						Name: "recent",
						PITR: &corev1alpha1.InstanceBackupStoragePITRStatus{
							State:                  corev1alpha1.PITRStateAvailable,
							EarliestRestorableTime: &later,
							LatestRestorableTime:   &latest,
						},
					},
					{
						Name: "oldest",
						PITR: &corev1alpha1.InstanceBackupStoragePITRStatus{
							State:                  corev1alpha1.PITRStateAvailable,
							EarliestRestorableTime: &early,
							LatestRestorableTime:   &latest,
						},
					},
				},
			},
		},
	}

	window, ok := catalogRecoveryWindow(catalog)
	if !ok {
		t.Fatal("recovery window not found")
	}
	if window.storage != "oldest" {
		t.Fatalf("storage = %q, want oldest", window.storage)
	}
}

func TestRecoveryDetailsReadsReferencedCatalogInstance(t *testing.T) {
	t.Parallel()

	earliest := metav1.NewTime(time.Now().UTC().Add(-time.Hour).Truncate(time.Second))
	latest := metav1.NewTime(time.Now().UTC().Truncate(time.Second))
	current := instanceWithParameters(`{"catalog":{"instanceRef":"postgres"},"storage":{"name":"lake"}}`)
	current.Name = "lakehouse"
	current.Namespace = "data"
	catalog := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "postgres", Namespace: "data"},
		Status: corev1alpha1.InstanceStatus{
			Backup: &corev1alpha1.InstanceBackupStatus{
				Storages: []corev1alpha1.InstanceBackupStorageStatus{{
					Name: "catalog-s3",
					PITR: &corev1alpha1.InstanceBackupStoragePITRStatus{
						State:                  corev1alpha1.PITRStateAvailable,
						EarliestRestorableTime: &earliest,
						LatestRestorableTime:   &latest,
					},
				}},
			},
		},
	}
	scheme := runtime.NewScheme()
	if err := corev1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	ctx := controller.NewContext(
		t.Context(),
		fake.NewClientBuilder().WithScheme(scheme).WithObjects(catalog).Build(),
		current,
		"ducklake",
	)

	details, err := recoveryDetails(ctx, recoveryTestDesired(storageSupportMatrix[backendSeaweedFS]))
	if err != nil {
		t.Fatal(err)
	}
	assertRecoveryDetail(t, details, "recoveryState", "configured")
	assertRecoveryDetail(t, details, "recoveryCatalogStorage", "catalog-s3")
}

func recoveryTestDesired(backend storageCapabilities) *desiredLake {
	return &desiredLake{
		parameters: definition.Parameters{
			Catalog: definition.CatalogReference{InstanceRef: "postgres"},
		},
		storageBackend: backend,
	}
}

func assertRecoveryDetail(t *testing.T, details map[string]string, key, want string) {
	t.Helper()
	if got := details[key]; got != want {
		t.Fatalf("%s = %q, want %q", key, got, want)
	}
}
