package provider

import (
	"encoding/json"
	"testing"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/openeverest/provider-ducklake/definition"
)

func TestEnsureDelegatedBackup(t *testing.T) {
	t.Parallel()

	scheme := recoveryTestScheme(t)
	parent := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "lake-backup",
			Namespace: "team-a",
			UID:       types.UID("backup-uid"),
		},
		Spec: backupv1alpha1.BackupSpec{
			StorageRef: commonv1alpha1.ObjectRef{Name: "catalog-s3"},
		},
	}
	lake := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "lake", Namespace: "team-a"},
	}
	client := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(parent).
		Build()
	ctx := controller.NewContext(t.Context(), client, lake, "ducklake")
	manifest := recoveryManifestFixture()

	delegated, err := ensureDelegatedBackup(ctx, parent, manifest)
	if err != nil {
		t.Fatal(err)
	}
	if delegated.Spec.Origin.InstanceRef == nil ||
		delegated.Spec.Origin.InstanceRef.Name != "postgres" {
		t.Fatalf("delegated origin = %+v", delegated.Spec.Origin)
	}
	if delegated.Spec.ClassRef.Name != "postgres-backups" {
		t.Fatalf("delegated class = %q", delegated.Spec.ClassRef.Name)
	}
	if delegated.Spec.StorageRef.Name != "catalog-s3" {
		t.Fatalf("delegated storage = %q", delegated.Spec.StorageRef.Name)
	}
	if len(delegated.OwnerReferences) != 1 ||
		delegated.OwnerReferences[0].Name != parent.Name {
		t.Fatalf("delegated owners = %+v", delegated.OwnerReferences)
	}
}

func TestProviderShipsRecoveryBackupClass(t *testing.T) {
	t.Parallel()

	classes := New().ShippedBackupClasses()
	if len(classes) != 1 {
		t.Fatalf("shipped BackupClasses = %d, want 1", len(classes))
	}
	class := classes[0]
	if class.Name != "ducklake" ||
		class.Spec.ProviderManaged == nil ||
		!class.Spec.ProviderManaged.SupportsPITR {
		t.Fatalf("shipped BackupClass = %+v", class)
	}
}

func TestCleanupBackupRetainsDelegatedBackupAndManifest(t *testing.T) {
	t.Parallel()

	owner := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "lake-backup",
			Namespace: "team-a",
			UID:       types.UID("backup-uid"),
		},
		Spec: backupv1alpha1.BackupSpec{
			DeletionPolicy: backupv1alpha1.BackupDeletionPolicyRetain,
		},
	}
	isController := true
	ref := metav1.OwnerReference{
		APIVersion: backupv1alpha1.GroupVersion.String(),
		Kind:       "Backup",
		Name:       owner.Name,
		UID:        owner.UID,
		Controller: &isController,
	}
	delegated := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{
			Name:            delegatedBackupName(owner.Name),
			Namespace:       owner.Namespace,
			OwnerReferences: []metav1.OwnerReference{ref},
		},
	}
	manifest := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:            recoveryManifestSecretName(owner.Name),
			Namespace:       owner.Namespace,
			OwnerReferences: []metav1.OwnerReference{ref},
		},
	}
	client := fake.NewClientBuilder().
		WithScheme(recoveryTestScheme(t)).
		WithObjects(delegated, manifest).
		Build()
	ctx := controller.NewContext(
		t.Context(), client, &corev1alpha1.Instance{
			ObjectMeta: metav1.ObjectMeta{
				Name: "lake", Namespace: owner.Namespace,
			},
		}, "ducklake")

	done, err := (&Provider{}).CleanupBackup(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if !done {
		t.Fatal("retained cleanup did not finish")
	}
	retainedBackup := &backupv1alpha1.Backup{}
	if err := client.Get(t.Context(), types.NamespacedName{
		Name: delegated.Name, Namespace: delegated.Namespace,
	}, retainedBackup); err != nil {
		t.Fatal(err)
	}
	if len(retainedBackup.OwnerReferences) != 0 ||
		retainedBackup.Spec.DeletionPolicy !=
			backupv1alpha1.BackupDeletionPolicyRetain {
		t.Fatalf("retained delegated Backup = %+v", retainedBackup)
	}
	retainedManifest := &corev1.Secret{}
	if err := client.Get(t.Context(), types.NamespacedName{
		Name: manifest.Name, Namespace: manifest.Namespace,
	}, retainedManifest); err != nil {
		t.Fatal(err)
	}
	if len(retainedManifest.OwnerReferences) != 0 {
		t.Fatalf("retained manifest owners = %+v", retainedManifest.OwnerReferences)
	}
}

func TestSyncRestoreCreatesRecoveredCatalogInstance(t *testing.T) {
	t.Parallel()

	scheme := recoveryTestScheme(t)
	target := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "restored-lake",
			Namespace: "team-a",
			UID:       types.UID("lake-uid"),
		},
		Spec: corev1alpha1.InstanceSpec{
			DataSource: &backupv1alpha1.DataSource{
				Type: backupv1alpha1.DataSourceTypeBackup,
				Backup: &backupv1alpha1.DataSourceBackup{
					BackupRef: commonv1alpha1.ObjectRef{Name: "lake-backup"},
				},
			},
		},
	}
	sourceBackup := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "lake-backup", Namespace: "team-a"},
		Spec: backupv1alpha1.BackupSpec{
			Origin: backupv1alpha1.BackupOrigin{
				Type: backupv1alpha1.BackupOriginTypeInstance,
				InstanceRef: &commonv1alpha1.ObjectRef{
					Name: "source-lake",
				},
			},
		},
		Status: backupv1alpha1.BackupStatus{
			State: backupv1alpha1.BackupStateSucceeded,
			OperatorBackupRef: &commonv1alpha1.TypedObjectRef{
				Group: backupv1alpha1.GroupVersion.Group,
				Kind:  "Backup",
				Name:  "lake-backup-catalog-backup",
			},
		},
	}
	manifest := recoveryManifestFixture()
	manifest.CatalogBackup = sourceBackup.Status.OperatorBackupRef.Name
	manifest.StorageAttestations = &definition.StorageBackendAttestations{
		Versioning: true, DeleteMarkers: true,
		Recovery: true, LifecycleRulesSafe: true,
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      recoveryManifestSecretName(sourceBackup.Name),
			Namespace: sourceBackup.Namespace,
		},
		Data: map[string][]byte{recoveryManifestSecretKey: raw},
	}
	restore := &backupv1alpha1.Restore{
		ObjectMeta: metav1.ObjectMeta{
			Name:      target.Name + controller.DataSourceRestoreNameSuffix,
			Namespace: target.Namespace,
		},
		Spec: backupv1alpha1.RestoreSpec{
			InstanceRef: commonv1alpha1.ObjectRef{Name: target.Name},
			DataSource:  *target.Spec.DataSource,
		},
	}
	client := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(target, sourceBackup, secret).
		Build()
	ctx := controller.NewContext(t.Context(), client, target, "ducklake")

	exec, err := (&Provider{}).SyncRestore(ctx, restore)
	if err != nil {
		t.Fatal(err)
	}
	if exec.State != backupv1alpha1.RestoreStateRunning {
		t.Fatalf("restore state = %q, want Running", exec.State)
	}

	recovered := &corev1alpha1.Instance{}
	if err := client.Get(t.Context(), types.NamespacedName{
		Namespace: target.Namespace,
		Name:      recoveryCatalogInstanceName(target.Name),
	}, recovered); err != nil {
		t.Fatal(err)
	}
	if recovered.Spec.DataSource == nil ||
		recovered.Spec.DataSource.Backup == nil ||
		recovered.Spec.DataSource.Backup.BackupRef.Name != manifest.CatalogBackup {
		t.Fatalf("recovered catalog data source = %+v", recovered.Spec.DataSource)
	}
	if recovered.Spec.ProviderRef.Name != "percona-postgresql" {
		t.Fatalf("recovered provider = %q", recovered.Spec.ProviderRef.Name)
	}
	if len(recovered.OwnerReferences) != 1 ||
		recovered.OwnerReferences[0].Name != target.Name {
		t.Fatalf("recovered owners = %+v", recovered.OwnerReferences)
	}

	if err := client.Delete(t.Context(), sourceBackup); err != nil {
		t.Fatal(err)
	}
	if err := client.Delete(t.Context(), secret); err != nil {
		t.Fatal(err)
	}
	persisted, err := recoveryManifestForInstance(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.CatalogInstance != recovered.Name {
		t.Fatalf(
			"persisted catalog = %q, want %q",
			persisted.CatalogInstance, recovered.Name)
	}
	if persisted.StorageAttestations == nil ||
		*persisted.StorageAttestations != *manifest.StorageAttestations {
		t.Fatalf("persisted storage attestations = %+v", persisted.StorageAttestations)
	}
	_, catalogSource, err := resolveRecoverySource(ctx, restore)
	if err != nil {
		t.Fatal(err)
	}
	if catalogSource.Backup == nil ||
		catalogSource.Backup.BackupRef.Name != manifest.CatalogBackup {
		t.Fatalf("persisted catalog data source = %+v", catalogSource)
	}
}

func TestSyncRestoreRejectsInPlaceRestore(t *testing.T) {
	t.Parallel()

	ctx := controller.NewContext(
		t.Context(),
		fake.NewClientBuilder().WithScheme(recoveryTestScheme(t)).Build(),
		&corev1alpha1.Instance{ObjectMeta: metav1.ObjectMeta{
			Name: "lake", Namespace: "team-a",
		}},
		"ducklake",
	)
	exec, err := (&Provider{}).SyncRestore(ctx, &backupv1alpha1.Restore{
		ObjectMeta: metav1.ObjectMeta{Name: "manual-restore", Namespace: "team-a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if exec.State != backupv1alpha1.RestoreStateFailed {
		t.Fatalf("restore state = %q, want Failed", exec.State)
	}
}

func TestSyncRestoreRejectsUnverifiedObjectRecovery(t *testing.T) {
	t.Parallel()

	scheme := recoveryTestScheme(t)
	target := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{
			Name: "restored-lake", Namespace: "team-a",
		},
		Spec: corev1alpha1.InstanceSpec{
			DataSource: &backupv1alpha1.DataSource{
				Type: backupv1alpha1.DataSourceTypeBackup,
				Backup: &backupv1alpha1.DataSourceBackup{
					BackupRef: commonv1alpha1.ObjectRef{Name: "lake-backup"},
				},
			},
		},
	}
	manifest := recoveryManifestFixture()
	manifest.StorageBackend = backendOther
	manifest.StorageRecovery = capabilityUnknown.String()
	manifest.CatalogBackup = "lake-backup-catalog-backup"
	manifestRaw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	backup := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "lake-backup", Namespace: "team-a"},
		Status: backupv1alpha1.BackupStatus{
			State: backupv1alpha1.BackupStateSucceeded,
		},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: recoveryManifestSecretName(backup.Name), Namespace: "team-a",
		},
		Data: map[string][]byte{recoveryManifestSecretKey: manifestRaw},
	}
	restore := &backupv1alpha1.Restore{
		ObjectMeta: metav1.ObjectMeta{
			Name:      target.Name + controller.DataSourceRestoreNameSuffix,
			Namespace: target.Namespace,
		},
		Spec: backupv1alpha1.RestoreSpec{
			InstanceRef: commonv1alpha1.ObjectRef{Name: target.Name},
			DataSource:  *target.Spec.DataSource,
		},
	}
	client := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(backup, secret).
		Build()
	ctx := controller.NewContext(t.Context(), client, target, "ducklake")

	exec, err := (&Provider{}).SyncRestore(ctx, restore)
	if err != nil {
		t.Fatal(err)
	}
	if exec.State != backupv1alpha1.RestoreStateFailed {
		t.Fatalf("restore state = %q, want Failed", exec.State)
	}
}

func TestBackupStorageStatusesMirrorCatalogPITR(t *testing.T) {
	t.Parallel()

	earliest := metav1.Now()
	latest := metav1.Now()
	source := instanceWithParameters(
		`{"catalog":{"instanceRef":"postgres"},"storage":{"name":"lake"}}`)
	source.Name = "lake"
	source.Namespace = "team-a"
	source.Spec.Backup = &corev1alpha1.InstanceBackupSpec{
		Enabled: true,
		Storages: []corev1alpha1.InstanceBackupStorage{{
			StorageRef: commonv1alpha1.ObjectRef{Name: "catalog-s3"},
		}},
	}
	catalog := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{Name: "postgres", Namespace: "team-a"},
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
	client := fake.NewClientBuilder().
		WithScheme(recoveryTestScheme(t)).
		WithObjects(source, catalog).
		Build()
	ctx := controller.NewContext(t.Context(), client, source, "ducklake")

	statuses, err := (&Provider{}).BackupStorageStatuses(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 1 || statuses[0].PITR == nil ||
		statuses[0].PITR.State != corev1alpha1.PITRStateAvailable {
		t.Fatalf("backup statuses = %+v", statuses)
	}
}

func TestResolveDesiredUsesRecoveredCatalogIdentity(t *testing.T) {
	t.Parallel()

	target := instanceWithParameters(
		`{"catalog":{"instanceRef":"source-catalog"},"storage":{"name":"lake"}}`)
	target.Name = "restored-lake"
	target.Namespace = "team-a"
	target.Spec.Components = map[string]corev1alpha1.ComponentSpec{
		"lakehouse": {
			Image:   "duckdb/duckdb:1.5.6",
			Version: "1.5.6",
		},
	}
	target.Spec.DataSource = &backupv1alpha1.DataSource{
		Type: backupv1alpha1.DataSourceTypeBackup,
		Backup: &backupv1alpha1.DataSourceBackup{
			BackupRef: commonv1alpha1.ObjectRef{Name: "lake-backup"},
		},
	}
	manifest := recoveryManifestFixture()
	manifest.Prefix = "integration/source-lake"
	manifestRaw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	sourceBackup := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{Name: "lake-backup", Namespace: "team-a"},
	}
	manifestSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      recoveryManifestSecretName(sourceBackup.Name),
			Namespace: sourceBackup.Namespace,
		},
		Data: map[string][]byte{recoveryManifestSecretKey: manifestRaw},
	}
	storage := &backupv1alpha1.BackupStorage{
		ObjectMeta: metav1.ObjectMeta{Name: "lake", Namespace: "team-a"},
		Spec: backupv1alpha1.BackupStorageSpec{
			BackupStorageClassRef: commonv1alpha1.ObjectRef{Name: "s3"},
			Location: backupv1alpha1.BackupStorageLocation{
				ObjectStore: &backupv1alpha1.ObjectStoreLocation{
					Bucket: "lakehouse",
					Prefix: "integration",
				},
			},
			Parameters: &runtime.RawExtension{Raw: []byte(
				`{"region":"us-east-1","endpointURL":"https://s3.example.test","forcePathStyle":true,"implementation":"other"}`,
			)},
			Authentication: commonv1alpha1.Authentication{
				Mode: "AccessKey",
				CredentialsSecretRef: &commonv1alpha1.SecretRef{
					Name: "lake-credentials",
				},
			},
		},
	}
	credentials := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name: "lake-credentials", Namespace: "team-a",
		},
		Data: map[string][]byte{
			storageCredentialAccessKey: []byte("access"),
			storageCredentialSecretKey: []byte("secret"),
		},
	}
	client := fake.NewClientBuilder().
		WithScheme(recoveryTestScheme(t)).
		WithObjects(sourceBackup, manifestSecret, storage, credentials).
		Build()
	ctx := controller.NewContext(t.Context(), client, target, "ducklake")

	desired, err := resolveDesired(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if desired.cluster != recoveryCatalogInstanceName(target.Name) {
		t.Fatalf("cluster = %q", desired.cluster)
	}
	if desired.database != manifest.Database || desired.role != manifest.Role {
		t.Fatalf("database/role = %q/%q", desired.database, desired.role)
	}
	if desired.metadataSchema != manifest.MetadataSchema {
		t.Fatalf("metadata schema = %q", desired.metadataSchema)
	}
	if desired.prefix != manifest.Prefix ||
		desired.dataPath != "s3://lakehouse/integration/source-lake/" {
		t.Fatalf("prefix/dataPath = %q/%q", desired.prefix, desired.dataPath)
	}
	errs, err := (&Provider{}).ValidateReferences(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(errs) != 0 {
		t.Fatalf("recovery reference validation = %v", errs)
	}
}

func TestResolveDesiredLoadsCertifiedMinIOTLS(t *testing.T) {
	t.Parallel()

	instance := instanceWithParameters(
		`{"catalog":{"cluster":"catalog"},"storage":{"name":"minio","backendVersion":"RELEASE.2025-04-22T22-12-26Z","attestations":{"versioning":true,"deleteMarkers":true,"recovery":true,"lifecycleRulesSafe":true}}}`)
	instance.Name = "analytics"
	instance.Namespace = "team-a"
	instance.Spec.Components = map[string]corev1alpha1.ComponentSpec{
		"lakehouse": {Image: "duckdb/duckdb:1.5.6", Version: "1.5.6"},
	}
	storage := &backupv1alpha1.BackupStorage{
		ObjectMeta: metav1.ObjectMeta{Name: "minio", Namespace: "team-a"},
		Spec: backupv1alpha1.BackupStorageSpec{
			BackupStorageClassRef: commonv1alpha1.ObjectRef{Name: "s3"},
			Location: backupv1alpha1.BackupStorageLocation{
				ObjectStore: &backupv1alpha1.ObjectStoreLocation{Bucket: "backups"},
			},
			Parameters: &runtime.RawExtension{Raw: []byte(
				`{"region":"us-east-1","endpointURL":"https://minio:9000","forcePathStyle":true,"implementation":"minio"}`,
			)},
			Authentication: commonv1alpha1.Authentication{
				Mode: "AccessKey",
				CredentialsSecretRef: &commonv1alpha1.SecretRef{
					Name: "minio-credentials",
				},
			},
			TLS: &commonv1alpha1.TLSConfig{
				CA: &commonv1alpha1.CABundleSource{
					SecretKeyRef: &commonv1alpha1.SecretKeyRef{
						Name: "minio-ca",
						Key:  "ca.crt",
					},
				},
			},
		},
	}
	credentials := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "minio-credentials", Namespace: "team-a"},
		Data: map[string][]byte{
			storageCredentialAccessKey: []byte("access"),
			storageCredentialSecretKey: []byte("secret"),
		},
	}
	ca := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "minio-ca", Namespace: "team-a"},
		Data:       map[string][]byte{"ca.crt": []byte("test CA bundle")},
	}
	client := fake.NewClientBuilder().
		WithScheme(recoveryTestScheme(t)).
		WithObjects(storage, credentials, ca).
		Build()

	desired, err := resolveDesired(
		controller.NewContext(t.Context(), client, instance, "ducklake"))
	if err != nil {
		t.Fatal(err)
	}
	if desired.storageBackend.BasicOperations != capabilityVerified ||
		desired.storageBackend.Recovery != capabilityVerified ||
		desired.storageBackend.Versioning != capabilityVerified ||
		desired.storageBackend.DeleteMarkers != capabilityVerified ||
		desired.storageBackend.LifecycleRules != capabilityVerified {
		t.Fatalf("MinIO capabilities = %+v", desired.storageBackend)
	}
	if desired.storageTLSMode != "custom-ca" ||
		desired.storageCASecretRef != "minio-ca" ||
		string(desired.storageCABundle) != "test CA bundle" {
		t.Fatalf("TLS settings = mode %q ref %q CA %q",
			desired.storageTLSMode, desired.storageCASecretRef, desired.storageCABundle)
	}
	if desired.storageEndpoint != "minio:9000" || !desired.storageSSL || !desired.storagePathStyle {
		t.Fatalf("endpoint settings = %q SSL=%t pathStyle=%t",
			desired.storageEndpoint, desired.storageSSL, desired.storagePathStyle)
	}
}

func recoveryManifestFixture() *recoveryManifest {
	return &recoveryManifest{
		SourceInstance:  "source-lake",
		CatalogInstance: "postgres",
		CatalogSpec: corev1alpha1.InstanceSpec{
			ProviderRef: commonv1alpha1.ObjectRef{Name: "percona-postgresql"},
			Backup: &corev1alpha1.InstanceBackupSpec{
				Enabled:  true,
				ClassRef: commonv1alpha1.ObjectRef{Name: "postgres-backups"},
				Storages: []corev1alpha1.InstanceBackupStorage{{
					StorageRef: commonv1alpha1.ObjectRef{Name: "catalog-s3"},
				}},
			},
		},
		Database:         "ducklake_source_lake",
		Role:             "ducklake_role_source_lake",
		MetadataSchema:   "ducklake_source_lake",
		StorageName:      "lake",
		Prefix:           "source-lake",
		StorageBackend:   backendSeaweedFS,
		StorageRecovery:  capabilityVerified.String(),
		ComponentVersion: "1.5.6",
		ComponentImage:   "duckdb/duckdb:1.5.6",
	}
}

func recoveryTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme,
		cnpgv1.AddToScheme,
		backupv1alpha1.AddToScheme,
		corev1alpha1.AddToScheme,
	} {
		if err := add(scheme); err != nil {
			t.Fatal(err)
		}
	}
	return scheme
}
