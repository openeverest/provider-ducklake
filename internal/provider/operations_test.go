package provider

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	"github.com/openeverest/provider-ducklake/definition"
)

type limitedListClient struct {
	client.Client
}

func (c limitedListClient) List(
	ctx context.Context,
	list client.ObjectList,
	opts ...client.ListOption,
) error {
	if err := c.Client.List(ctx, list, opts...); err != nil {
		return err
	}
	options := (&client.ListOptions{}).ApplyOptions(opts)
	if options.Limit <= 0 {
		return nil
	}
	limit := int(options.Limit)
	switch typed := list.(type) {
	case *batchv1.JobList:
		if len(typed.Items) > limit {
			typed.Items = typed.Items[:limit]
		}
	case *corev1.PodList:
		if len(typed.Items) > limit {
			typed.Items = typed.Items[:limit]
		}
	}
	return nil
}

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
		LastWrite:        observed.Format(time.RFC3339),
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

func TestLatestInventoryObservationFindsReportBeyondInitialResults(t *testing.T) {
	t.Parallel()

	desired := inventoryTestDesired()
	revision := inventoryRevision(desired)
	labels := operationLabels(desired.instanceName, operationInventory, revision)
	now := time.Now().UTC().Truncate(time.Second)
	objects := make([]runtime.Object, 0, 6)
	for i := 0; i < 5; i++ {
		objects = append(objects, &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:              "analytics-inventory-" + string(rune('a'+i)),
				Namespace:         "team-a",
				Labels:            labels,
				CreationTimestamp: metav1.NewTime(now.Add(time.Duration(i) * time.Minute)),
			},
			Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{
				Type:   batchv1.JobFailed,
				Status: corev1.ConditionTrue,
			}}},
		})
	}
	message, err := json.Marshal(inventoryReport{
		Kind:       operationInventory,
		Revision:   revision,
		ObservedAt: now.Format(time.RFC3339),
		Tables:     17,
	})
	if err != nil {
		t.Fatal(err)
	}
	latest := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "analytics-inventory-f",
			Namespace:         "team-a",
			Labels:            labels,
			CreationTimestamp: metav1.NewTime(now.Add(5 * time.Minute)),
		},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{
			Type:               batchv1.JobComplete,
			Status:             corev1.ConditionTrue,
			LastTransitionTime: metav1.NewTime(now.Add(5 * time.Minute)),
		}}},
	}
	objects = append(objects, latest)
	for i := 0; i < 5; i++ {
		objects = append(objects, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      latest.Name + "-unreported-" + string(rune('a'+i)),
				Namespace: latest.Namespace,
				Labels:    map[string]string{"job-name": latest.Name},
			},
		})
	}
	objects = append(objects, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      latest.Name + "-reported",
			Namespace: latest.Namespace,
			Labels:    map[string]string{"job-name": latest.Name},
		},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				Message: string(message),
			}},
		}}},
	})

	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		batchv1.AddToScheme, corev1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	ctx := controller.NewContext(
		t.Context(),
		limitedListClient{Client: fake.NewClientBuilder().
			WithScheme(scheme).
			WithRuntimeObjects(objects...).
			Build()},
		&corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{
			Name: desired.instanceName, Namespace: latest.Namespace,
		}},
		"ducklake",
	)

	observation, err := latestInventoryObservation(ctx, desired)
	if err != nil {
		t.Fatal(err)
	}
	report, ok := observation.Report.(*inventoryReport)
	if !ok || report.Tables != 17 {
		t.Fatalf("observation = %+v, report = %#v", observation, observation.Report)
	}
}

func TestCompatibleMaintenanceReportLooksBeyondInitialResults(t *testing.T) {
	t.Parallel()

	desired := inventoryTestDesired()
	desired.parameters.Operations.Maintenance = definition.MaintenanceSpec{
		Mode:            maintenanceModeReport,
		ExpireSnapshots: true,
	}
	floor := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	revision := maintenanceRevision(desired, floor)
	labels := operationLabels(desired.instanceName, operationMaintenance, revision)
	objects := make([]runtime.Object, 0, 7)
	for i := 0; i < 5; i++ {
		objects = append(objects, &batchv1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "analytics-maintenance-" + string(rune('a'+i)),
				Namespace: "team-a",
				Labels:    labels,
			},
		})
	}
	compatible := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "analytics-maintenance-f",
			Namespace: "team-a",
			Labels:    labels,
		},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{
			Type:   batchv1.JobComplete,
			Status: corev1.ConditionTrue,
		}}},
	}
	objects = append(objects, compatible)
	for i := 0; i < 5; i++ {
		objects = append(objects, &corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      compatible.Name + "-unreported-" + string(rune('a'+i)),
				Namespace: compatible.Namespace,
				Labels:    map[string]string{"job-name": compatible.Name},
			},
		})
	}
	message, err := json.Marshal(maintenanceReport{
		Kind:     operationMaintenance,
		Revision: revision,
		Mode:     maintenanceModeReport,
		State:    "succeeded",
	})
	if err != nil {
		t.Fatal(err)
	}
	objects = append(objects, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      compatible.Name + "-reported",
			Namespace: compatible.Namespace,
			Labels:    map[string]string{"job-name": compatible.Name},
		},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				Message: string(message),
			}},
		}}},
	})

	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		batchv1.AddToScheme, corev1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	ctx := controller.NewContext(
		t.Context(),
		limitedListClient{Client: fake.NewClientBuilder().
			WithScheme(scheme).
			WithRuntimeObjects(objects...).
			Build()},
		&corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{
			Name: desired.instanceName, Namespace: compatible.Namespace,
		}},
		"ducklake",
	)

	compatibleReport, err := compatibleMaintenanceReport(ctx, desired, floor)
	if err != nil {
		t.Fatal(err)
	}
	if !compatibleReport {
		t.Fatal("compatible report was not found beyond the initial Job and Pod results")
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
	if strings.Contains(report, "%!") {
		t.Fatalf("maintenance SQL contains formatting error: %s", report)
	}
	for _, forbidden := range []string{
		"ducklake_expire_snapshots(",
		"ducklake_merge_adjacent_files(",
	} {
		if strings.Contains(report, forbidden) {
			t.Fatalf("report SQL contains destructive function %q", forbidden)
		}
	}
	if !strings.Contains(report, "ducklake_delete_orphaned_files('lake'") ||
		!strings.Contains(report, "dry_run => true") {
		t.Fatal("orphan report did not use the extension dry-run")
	}
	if !strings.Contains(report, "pg_try_advisory_lock") {
		t.Fatal("maintenance report did not acquire the catalog concurrency lock")
	}
	if !strings.Contains(report, "revision := 'revision'") ||
		!strings.Contains(report, "mode := 'report'") ||
		!strings.Contains(report, "candidateSnapshots := (SELECT snapshots") {
		t.Fatal("maintenance report fields were not rendered in the declared order")
	}

	destructive := maintenanceSQL(
		desired, "revision", maintenanceModeDestructive, safety, true)
	if strings.Contains(destructive, "%!") {
		t.Fatalf("maintenance SQL contains formatting error: %s", destructive)
	}
	for _, required := range []string{
		"ducklake_expire_snapshots(",
		"ducklake_merge_adjacent_files(",
		"dry_run => false",
		"ducklake_delete_orphaned_files(",
		"candidateOrphanBytes",
		"deletedScheduledBytes",
		"deletedOrphanBytes",
		"reclaimedBytes",
	} {
		if !strings.Contains(destructive, required) {
			t.Fatalf("destructive SQL is missing %q", required)
		}
	}
	if strings.Contains(destructive, "maintenance_after") ||
		strings.Contains(destructive, "(SELECT total_bytes FROM maintenance_before)") {
		t.Fatal("destructive SQL derives reclaimed bytes from mutable post-state")
	}
	for _, sequence := range [][2]string{
		{"CREATE TEMP TABLE maintenance_candidate_counts", "CREATE TEMP TABLE maintenance_expired_snapshots"},
		{"CREATE TEMP TABLE maintenance_scheduled_candidates", "CREATE TEMP TABLE maintenance_scheduled_deleted"},
		{"CREATE TEMP TABLE maintenance_orphan_candidates", "CREATE TEMP TABLE maintenance_orphans_deleted"},
	} {
		before := strings.Index(destructive, sequence[0])
		after := strings.Index(destructive, sequence[1])
		if before < 0 || after < 0 || before >= after {
			t.Fatalf("SQL does not capture %q before %q", sequence[0], sequence[1])
		}
	}
	if strings.Contains(report, "SELECT * FROM ducklake_") {
		t.Fatal("raw maintenance action rows can reach command output")
	}
}

func TestOperationReportIsSingleBoundedRedactedJSON(t *testing.T) {
	t.Parallel()

	var report inventoryReport
	large := strings.Repeat("x", maxOperationReportBytes+1)
	if err := decodeOperationReport(large, &report); err == nil ||
		!strings.Contains(err.Error(), "maximum") {
		t.Fatalf("large report error = %v", err)
	}
	for _, raw := range []string{
		`{"kind":"inventory","path":"s3://private/bucket/table.parquet"}`,
		"prefix\n" + `{"kind":"inventory"}`,
		`{"kind":"inventory"} trailing`,
	} {
		if err := decodeOperationReport(raw, &inventoryReport{}); err == nil {
			t.Fatalf("accepted non-redacted or multi-value report %q", raw)
		}
	}
	for _, required := range []string{
		`mkdir -p "${HOME:-/tmp}"`,
		`raw_report="$(duckdb`,
		`wc -c`,
		`-gt 4096`,
		`awk 'NF { last = $0 }`,
		`printf '%s' "$report" > /dev/termination-log`,
	} {
		if !strings.Contains(operationRunnerScript, required) {
			t.Fatalf("runner is missing bounded-report guard %q", required)
		}
	}
	if strings.Contains(operationRunnerScript,
		`duckdb -noheader -list -bail -c "$1" > /dev/termination-log`) {
		t.Fatal("runner streams DuckDB action output directly to termination log")
	}
}

func TestOperationPodCarriesCertifiedStorageCA(t *testing.T) {
	t.Parallel()

	desired := inventoryTestDesired()
	desired.storageCABundle = []byte("certified CA")
	pod := operationPodTemplate(desired, nil, "SELECT 1")

	if len(pod.Spec.Volumes) != 2 ||
		pod.Spec.Volumes[0].Secret == nil ||
		pod.Spec.Volumes[0].Secret.SecretName != runtimeSecretName(desired.instanceName) ||
		pod.Spec.Volumes[1].EmptyDir == nil {
		t.Fatalf("operation Pod did not mount the runtime storage CA: %+v", pod.Spec.Volumes)
	}
	found := false
	for _, env := range pod.Spec.Containers[0].Env {
		if env.Name == "SSL_CERT_FILE" &&
			env.Value == "/var/run/ducklake/storage/ca.pem" {
			found = true
		}
	}
	if !found {
		t.Fatal("operation Pod does not configure the custom storage CA")
	}
	operationSQL := inventorySQLFor(desired, "revision")
	for _, expected := range []string{
		"SET ca_cert_file = '/var/run/ducklake/storage/ca.pem'",
		"SET enable_server_cert_verification = true",
	} {
		if !strings.Contains(operationSQL, expected) {
			t.Fatalf("operation SQL does not contain %q", expected)
		}
	}
}

func TestOperationPodUsesRestrictedSecurityContext(t *testing.T) {
	t.Parallel()

	pod := operationPodTemplate(inventoryTestDesired(), nil, "SELECT 1")
	if pod.Spec.SecurityContext == nil ||
		pod.Spec.SecurityContext.RunAsNonRoot == nil ||
		!*pod.Spec.SecurityContext.RunAsNonRoot ||
		pod.Spec.SecurityContext.RunAsUser != nil ||
		pod.Spec.SecurityContext.RunAsGroup != nil ||
		pod.Spec.SecurityContext.FSGroup != nil ||
		pod.Spec.SecurityContext.SeccompProfile == nil ||
		pod.Spec.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Fatalf("operation Pod security context = %#v", pod.Spec.SecurityContext)
	}
	security := pod.Spec.Containers[0].SecurityContext
	if security == nil ||
		security.AllowPrivilegeEscalation == nil ||
		*security.AllowPrivilegeEscalation ||
		security.ReadOnlyRootFilesystem == nil ||
		!*security.ReadOnlyRootFilesystem ||
		security.Capabilities == nil ||
		len(security.Capabilities.Drop) != 1 ||
		security.Capabilities.Drop[0] != "ALL" {
		t.Fatalf("operation container security context = %#v", security)
	}
	if len(pod.Spec.Containers[0].VolumeMounts) != 1 ||
		pod.Spec.Containers[0].VolumeMounts[0].Name != "tmp" ||
		pod.Spec.Containers[0].VolumeMounts[0].MountPath != "/tmp" {
		t.Fatalf("operation container temp mount = %#v", pod.Spec.Containers[0].VolumeMounts)
	}
}

func TestValidateInventoryTimesAndTrustedFreshness(t *testing.T) {
	t.Parallel()

	completedAt := time.Now().UTC().Truncate(time.Second)
	withinSkew := inventoryReport{
		Kind:       "inventory",
		ObservedAt: completedAt.Add(inventoryClockSkewTolerance).Format(time.RFC3339),
		LastWrite:  completedAt.Add(-time.Minute).Format(time.RFC3339),
	}
	if err := validateInventoryTimes(&withinSkew, completedAt); err != nil {
		t.Fatalf("within-tolerance timestamps rejected: %v", err)
	}

	for _, report := range []inventoryReport{
		{ObservedAt: "not-a-time"},
		{ObservedAt: completedAt.Add(inventoryClockSkewTolerance + time.Second).Format(time.RFC3339)},
		{
			ObservedAt: completedAt.Format(time.RFC3339),
			LastWrite:  "not-a-time",
		},
		{
			ObservedAt: completedAt.Format(time.RFC3339),
			LastWrite:  completedAt.Add(inventoryClockSkewTolerance + time.Second).Format(time.RFC3339),
		},
	} {
		if err := validateInventoryTimes(&report, completedAt); err == nil {
			t.Fatalf("accepted invalid inventory times: %+v", report)
		}
	}

	desired := inventoryTestDesired()
	oldCompletion := completedAt.Add(-2 * time.Hour)
	details := inventoryDetailsForTest(t, desired, oldCompletion, oldCompletion)
	if details["inventoryFreshness"] != "stale" ||
		details["inventoryObservedAt"] != oldCompletion.Format(time.RFC3339) {
		t.Fatalf("freshness did not use trusted completion time: %v", details)
	}

	details = inventoryDetailsForTest(t, desired, completedAt, completedAt)
	if details["inventoryFreshness"] != "fresh" {
		t.Fatalf("fresh completion marked %q", details["inventoryFreshness"])
	}
}

func inventoryTestDesired() *desiredLake {
	return &desiredLake{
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
}

func inventoryDetailsForTest(
	t *testing.T,
	desired *desiredLake,
	reportedAt time.Time,
	completedAt time.Time,
) map[string]string {
	t.Helper()
	revision := inventoryRevision(desired)
	labels := operationLabels(desired.instanceName, operationInventory, revision)
	message, err := json.Marshal(inventoryReport{
		Kind:       "inventory",
		Revision:   revision,
		ObservedAt: reportedAt.Format(time.RFC3339),
		LastWrite:  reportedAt.Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}
	job := &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "analytics-inventory-test",
			Namespace: "team-a",
			Labels:    labels,
		},
		Status: batchv1.JobStatus{Conditions: []batchv1.JobCondition{{
			Type:               batchv1.JobComplete,
			Status:             corev1.ConditionTrue,
			LastTransitionTime: metav1.NewTime(completedAt),
		}}},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      job.Name + "-pod",
			Namespace: job.Namespace,
			Labels:    map[string]string{"job-name": job.Name},
		},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
				Message: string(message),
			}},
		}}},
	}
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{batchv1.AddToScheme, corev1.AddToScheme} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	ctx := controller.NewContext(
		t.Context(),
		fake.NewClientBuilder().WithScheme(scheme).WithObjects(job, pod).Build(),
		&corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{
			Name: desired.instanceName, Namespace: job.Namespace,
		}},
		"ducklake",
	)
	details, err := inventoryStatusDetails(ctx, desired)
	if err != nil {
		t.Fatal(err)
	}
	return details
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
	desired.storageCABundle = []byte("certified CA")
	safety, err = maintenanceIsSafe(ctx, desired)
	if err != nil {
		t.Fatal(err)
	}
	if safety.Safe || safety.Reason != "StorageCustomCAUnsupported" {
		t.Fatalf("safety = %+v, want a custom-CA block", safety)
	}
	desired.storageCABundle = nil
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
