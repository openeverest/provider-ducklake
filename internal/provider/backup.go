package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	commonv1alpha1 "github.com/openeverest/openeverest/v2/api/common/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/openeverest/provider-ducklake/definition"
)

const (
	recoveryManifestSecretKey = "manifest.json"
	recoveryRestoreLabel      = "ducklake.openeverest.io/recovery-restore"
)

var (
	_ controller.BackupProvider               = (*Provider)(nil)
	_ controller.BackupWatcher                = (*Provider)(nil)
	_ controller.RestoreWatcher               = (*Provider)(nil)
	_ controller.InstanceBackupStatusReporter = (*Provider)(nil)
)

type recoveryManifest struct {
	SourceInstance        string                                 `json:"sourceInstance"`
	CatalogInstance       string                                 `json:"catalogInstance"`
	CatalogSpec           corev1alpha1.InstanceSpec              `json:"catalogSpec"`
	Database              string                                 `json:"database"`
	Role                  string                                 `json:"role"`
	MetadataSchema        string                                 `json:"metadataSchema"`
	StorageName           string                                 `json:"storageName"`
	Prefix                string                                 `json:"prefix"`
	ParameterPrefix       string                                 `json:"parameterPrefix"`
	StorageBackend        string                                 `json:"storageBackend"`
	StorageBackendVersion string                                 `json:"storageBackendVersion,omitempty"`
	StorageAttestations   *definition.StorageBackendAttestations `json:"storageAttestations,omitempty"`
	StorageRecovery       string                                 `json:"storageRecovery"`
	ComponentVersion      string                                 `json:"componentVersion"`
	ComponentImage        string                                 `json:"componentImage"`
	CatalogBackup         string                                 `json:"catalogBackup,omitempty"`
	CatalogDataSource     *backupv1alpha1.DataSource             `json:"catalogDataSource,omitempty"`
}

// SyncBackup creates a catalog Backup on the referenced PostgreSQL Instance.
// The object data already remains in place under the immutable DuckLake prefix.
func (p *Provider) SyncBackup(
	c *controller.Context,
	backup *backupv1alpha1.Backup,
) (controller.BackupExecutionStatus, error) {
	l := log.FromContext(c.Context())
	l.Info("syncing DuckLake backup", "name", backup.Name)

	if backup.Spec.Origin.Type != backupv1alpha1.BackupOriginTypeInstance ||
		backup.Spec.Origin.InstanceRef == nil ||
		backup.Spec.Origin.InstanceRef.Name != c.Name() {
		return controller.BackupExecutionStatus{
			State:   backupv1alpha1.BackupStateFailed,
			Message: "DuckLake backups must originate from the target DuckLake Instance",
		}, nil
	}

	desired, err := resolveDesired(c)
	if err != nil {
		return controller.BackupExecutionStatus{}, err
	}
	manifest, err := buildRecoveryManifest(c, desired)
	if err != nil {
		return controller.BackupExecutionStatus{
			State:   backupv1alpha1.BackupStateFailed,
			Message: err.Error(),
		}, nil
	}
	if !catalogHasBackupStorage(
		manifest.CatalogSpec.Backup, backup.Spec.StorageRef.Name) {
		return controller.BackupExecutionStatus{
			State: backupv1alpha1.BackupStateFailed,
			Message: fmt.Sprintf(
				"catalog Instance %q does not configure backup storage %q",
				manifest.CatalogInstance, backup.Spec.StorageRef.Name),
		}, nil
	}
	catalogBackup, err := ensureDelegatedBackup(c, backup, manifest)
	if err != nil {
		return controller.BackupExecutionStatus{}, err
	}
	manifest.CatalogBackup = catalogBackup.Name
	if err := ensureRecoveryManifest(c, backup, manifest); err != nil {
		return controller.BackupExecutionStatus{}, err
	}

	exec := controller.BackupExecutionStatus{
		OperatorBackupRef: &commonv1alpha1.TypedObjectRef{
			Group: backupv1alpha1.GroupVersion.Group,
			Kind:  "Backup",
			Name:  catalogBackup.Name,
		},
		StartedAt:   catalogBackup.Status.StartedAt,
		CompletedAt: catalogBackup.Status.CompletedAt,
	}
	switch catalogBackup.Status.State {
	case backupv1alpha1.BackupStateSucceeded:
		exec.State = backupv1alpha1.BackupStateSucceeded
		exec.Message = fmt.Sprintf("catalog backup %q succeeded; DuckLake objects remain retained", catalogBackup.Name)
	case backupv1alpha1.BackupStateFailed, backupv1alpha1.BackupStateDeleting:
		exec.State = backupv1alpha1.BackupStateFailed
		exec.Message = catalogBackup.Status.Message
		if exec.Message == "" {
			exec.Message = fmt.Sprintf("catalog backup %q failed", catalogBackup.Name)
		}
	case backupv1alpha1.BackupStateRunning:
		exec.State = backupv1alpha1.BackupStateRunning
		exec.Message = fmt.Sprintf("backing up catalog via %q", catalogBackup.Name)
	default:
		exec.State = backupv1alpha1.BackupStatePending
		exec.Message = fmt.Sprintf("waiting for catalog backup %q", catalogBackup.Name)
	}
	return exec, nil
}

func ensureDelegatedBackup(
	c *controller.Context,
	backup *backupv1alpha1.Backup,
	manifest *recoveryManifest,
) (*backupv1alpha1.Backup, error) {
	delegated := &backupv1alpha1.Backup{
		ObjectMeta: metav1.ObjectMeta{
			Name:      delegatedBackupName(backup.Name),
			Namespace: backup.Namespace,
		},
	}
	_, err := controllerutil.CreateOrUpdate(c.Context(), c.Client(), delegated, func() error {
		if !catalogHasBackupStorage(
			manifest.CatalogSpec.Backup, backup.Spec.StorageRef.Name) {
			return fmt.Errorf(
				"catalog Instance %q does not configure backup storage %q",
				manifest.CatalogInstance, backup.Spec.StorageRef.Name)
		}
		delegated.Labels = mergeLabels(delegated.Labels, map[string]string{
			"app.kubernetes.io/managed-by":            "everest",
			"app.kubernetes.io/instance":              manifest.CatalogInstance,
			"ducklake.openeverest.io/source-instance": manifest.SourceInstance,
		})
		delegated.Spec = backupv1alpha1.BackupSpec{
			Origin: backupv1alpha1.BackupOrigin{
				Type: backupv1alpha1.BackupOriginTypeInstance,
				InstanceRef: &commonv1alpha1.ObjectRef{
					Name: manifest.CatalogInstance,
				},
			},
			ClassRef:       manifest.CatalogSpec.Backup.ClassRef,
			StorageRef:     backup.Spec.StorageRef,
			DeletionPolicy: backup.Spec.DeletionPolicy,
		}
		return controllerutil.SetControllerReference(backup, delegated, c.Client().Scheme())
	})
	if err != nil {
		return nil, fmt.Errorf("apply delegated catalog Backup: %w", err)
	}
	return delegated, nil
}

func catalogHasBackupStorage(
	backup *corev1alpha1.InstanceBackupSpec,
	name string,
) bool {
	if backup == nil || !backup.Enabled {
		return false
	}
	for _, storage := range backup.Storages {
		if storage.StorageRef.Name == name {
			return true
		}
	}
	return false
}

func catalogHasPITRStorage(
	backup *corev1alpha1.InstanceBackupSpec,
	name string,
) bool {
	if !catalogHasBackupStorage(backup, name) {
		return false
	}
	for _, storage := range backup.Storages {
		if storage.StorageRef.Name == name &&
			storage.PITR != nil &&
			storage.PITR.Enabled {
			return true
		}
	}
	return false
}

func buildRecoveryManifest(c *controller.Context, desired *desiredLake) (*recoveryManifest, error) {
	return buildRecoveryManifestForInstance(c, c.Instance(), desired)
}

func buildRecoveryManifestForInstance(
	c *controller.Context,
	source *corev1alpha1.Instance,
	desired *desiredLake,
) (*recoveryManifest, error) {
	if desired.parameters.Catalog.InstanceRef == "" {
		return nil, fmt.Errorf(
			"catalog.instanceRef is required for DuckLake backup and recovery; direct cluster references cannot publish catalog restore state")
	}
	catalog := &corev1alpha1.Instance{}
	if err := c.Get(catalog, desired.parameters.Catalog.InstanceRef); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, fmt.Errorf(
				"catalog Instance %q is not present", desired.parameters.Catalog.InstanceRef)
		}
		return nil, fmt.Errorf("get catalog Instance: %w", err)
	}
	if catalog.Spec.Backup == nil || !catalog.Spec.Backup.Enabled {
		return nil, fmt.Errorf(
			"catalog Instance %q has backup disabled; enable its backup configuration before backing up DuckLake",
			catalog.Name)
	}
	return &recoveryManifest{
		SourceInstance:        source.Name,
		CatalogInstance:       catalog.Name,
		CatalogSpec:           catalog.DeepCopy().Spec,
		Database:              desired.database,
		Role:                  desired.role,
		MetadataSchema:        desired.metadataSchema,
		StorageName:           desired.parameters.Storage.Name,
		Prefix:                desired.prefix,
		ParameterPrefix:       strings.Trim(desired.parameters.Prefix, "/"),
		StorageBackend:        desired.storageBackend.Name,
		StorageBackendVersion: desired.storageBackendVersion,
		StorageAttestations:   desired.parameters.Storage.Attestations,
		StorageRecovery:       desired.storageBackend.Recovery.String(),
		ComponentVersion:      desired.ducklakeVersion,
		ComponentImage:        desired.image,
	}, nil
}

func recoveryManifestForInstance(c *controller.Context) (*recoveryManifest, error) {
	manifest, err := readInstanceRecoveryManifest(c)
	if err != nil {
		return nil, err
	}
	if manifest != nil {
		return manifest, nil
	}

	source := c.Instance().Spec.DataSource
	if source == nil {
		return nil, fmt.Errorf("DuckLake recovery manifest requested without spec.dataSource")
	}
	switch source.Type {
	case backupv1alpha1.DataSourceTypeBackup:
		if source.Backup == nil || source.Backup.BackupRef.Name == "" {
			return nil, fmt.Errorf("source DuckLake Backup reference is required")
		}
		backup := &backupv1alpha1.Backup{}
		if err := c.Get(backup, source.Backup.BackupRef.Name); err != nil {
			return nil, fmt.Errorf(
				"get source DuckLake Backup %q: %w", source.Backup.BackupRef.Name, err)
		}
		return readRecoveryManifest(c, backup)
	case backupv1alpha1.DataSourceTypePointInTime:
		if source.PointInTime == nil ||
			source.PointInTime.Source.InstanceRef == nil ||
			source.PointInTime.Source.InstanceRef.Name == "" {
			return nil, fmt.Errorf(
				"source DuckLake Instance reference is required for point-in-time recovery")
		}
		instance := &corev1alpha1.Instance{}
		if err := c.Get(instance, source.PointInTime.Source.InstanceRef.Name); err != nil {
			return nil, fmt.Errorf(
				"get source DuckLake Instance %q: %w",
				source.PointInTime.Source.InstanceRef.Name, err)
		}
		desired, err := resolveDesiredForInstance(c, instance)
		if err != nil {
			return nil, err
		}
		return buildRecoveryManifestForInstance(c, instance, desired)
	default:
		return nil, fmt.Errorf("unsupported DuckLake data source type %q", source.Type)
	}
}

func ensureRecoveryManifest(
	c *controller.Context,
	backup *backupv1alpha1.Backup,
	manifest *recoveryManifest,
) error {
	raw, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("encode recovery manifest: %w", err)
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      recoveryManifestSecretName(backup.Name),
			Namespace: backup.Namespace,
		},
	}
	if _, err := controllerutil.CreateOrUpdate(c.Context(), c.Client(), secret, func() error {
		secret.Type = corev1.SecretTypeOpaque
		secret.Data = map[string][]byte{recoveryManifestSecretKey: raw}
		return controllerutil.SetControllerReference(backup, secret, c.Client().Scheme())
	}); err != nil {
		return fmt.Errorf("apply recovery manifest Secret: %w", err)
	}
	return nil
}

func readRecoveryManifest(
	c *controller.Context,
	backup *backupv1alpha1.Backup,
) (*recoveryManifest, error) {
	secret := &corev1.Secret{}
	if err := c.Get(secret, recoveryManifestSecretName(backup.Name)); err != nil {
		return nil, fmt.Errorf("get DuckLake recovery manifest: %w", err)
	}
	raw := secret.Data[recoveryManifestSecretKey]
	if len(raw) == 0 {
		return nil, fmt.Errorf(
			"recovery manifest Secret %q is missing %q",
			secret.Name, recoveryManifestSecretKey)
	}
	manifest := &recoveryManifest{}
	if err := json.Unmarshal(raw, manifest); err != nil {
		return nil, fmt.Errorf("decode DuckLake recovery manifest: %w", err)
	}
	return manifest, nil
}

// SyncRestore supports initial Instance seeding. In-place DuckLake restore is
// intentionally rejected because the provider cannot quiesce independently
// managed DuckDB consumers.
func (p *Provider) SyncRestore(
	c *controller.Context,
	restore *backupv1alpha1.Restore,
) (controller.RestoreExecutionStatus, error) {
	l := log.FromContext(c.Context())
	l.Info("syncing DuckLake restore", "name", restore.Name)

	if restore.Name != c.Name()+controller.DataSourceRestoreNameSuffix {
		return controller.RestoreExecutionStatus{
			State: backupv1alpha1.RestoreStateFailed,
			Message: "in-place DuckLake restore is unsupported; seed a new Instance " +
				"with spec.dataSource instead",
		}, nil
	}

	manifest, catalogSource, err := resolveRecoverySource(c, restore)
	if err != nil {
		return controller.RestoreExecutionStatus{}, err
	}
	if manifest.StorageRecovery != capabilityVerified.String() {
		return controller.RestoreExecutionStatus{
			State: backupv1alpha1.RestoreStateFailed,
			Message: fmt.Sprintf(
				"recovery is unsupported for storage backend %q: retained-object recovery is %q",
				manifest.StorageBackend, manifest.StorageRecovery),
		}, nil
	}
	targetManifest := *manifest
	targetManifest.CatalogInstance = recoveryCatalogInstanceName(c.Name())
	targetManifest.CatalogDataSource = catalogSource
	if err := ensureInstanceRecoveryManifest(c, &targetManifest); err != nil {
		return controller.RestoreExecutionStatus{}, err
	}
	recovered := &corev1alpha1.Instance{
		ObjectMeta: metav1.ObjectMeta{
			Name:      recoveryCatalogInstanceName(c.Name()),
			Namespace: c.Namespace(),
		},
	}
	_, err = controllerutil.CreateOrUpdate(c.Context(), c.Client(), recovered, func() error {
		recovered.Labels = mergeLabels(recovered.Labels, map[string]string{
			"app.kubernetes.io/managed-by": "everest",
			"app.kubernetes.io/instance":   c.Name(),
			recoveryRestoreLabel:           restore.Name,
		})
		recovered.Spec = *manifest.CatalogSpec.DeepCopy()
		recovered.Spec.DataSource = catalogSource
		return controllerutil.SetControllerReference(
			c.Instance(), recovered, c.Client().Scheme())
	})
	if err != nil {
		return controller.RestoreExecutionStatus{}, fmt.Errorf(
			"apply recovered catalog Instance: %w", err)
	}

	exec := controller.RestoreExecutionStatus{
		OperatorRestoreRef: &commonv1alpha1.TypedObjectRef{
			Group: corev1alpha1.GroupVersion.Group,
			Kind:  "Instance",
			Name:  recovered.Name,
		},
		State:     backupv1alpha1.RestoreStateRunning,
		StartedAt: &recovered.CreationTimestamp,
		Message:   fmt.Sprintf("recovering catalog Instance %q", recovered.Name),
	}
	if ready := meta.FindStatusCondition(
		recovered.Status.Conditions,
		corev1alpha1.ConditionReady,
	); ready != nil && ready.Status == metav1.ConditionTrue {
		exec.State = backupv1alpha1.RestoreStateSucceeded
		exec.CompletedAt = &ready.LastTransitionTime
		exec.Message = fmt.Sprintf(
			"catalog Instance %q recovered; DuckLake objects are retained at %s",
			recovered.Name, manifest.Prefix)
		return exec, nil
	}
	if ds := meta.FindStatusCondition(
		recovered.Status.Conditions,
		corev1alpha1.ConditionDataSourceReady,
	); ds != nil && ds.Status == metav1.ConditionFalse &&
		strings.HasSuffix(ds.Reason, "Failed") {
		exec.State = backupv1alpha1.RestoreStateFailed
		exec.Message = ds.Message
	}
	return exec, nil
}

func resolveRecoverySource(
	c *controller.Context,
	restore *backupv1alpha1.Restore,
) (*recoveryManifest, *backupv1alpha1.DataSource, error) {
	manifest, err := readInstanceRecoveryManifest(c)
	if err != nil {
		return nil, nil, err
	}
	if manifest != nil && manifest.CatalogDataSource != nil {
		return manifest, manifest.CatalogDataSource.DeepCopy(), nil
	}

	switch restore.Spec.DataSource.Type {
	case backupv1alpha1.DataSourceTypeBackup:
		ref := restore.Spec.DataSource.Backup
		if ref == nil || ref.BackupRef.Name == "" {
			return nil, nil, fmt.Errorf("source DuckLake Backup reference is required")
		}

		backup := &backupv1alpha1.Backup{}
		if err := c.Get(backup, ref.BackupRef.Name); err != nil {
			return nil, nil, fmt.Errorf("get source DuckLake Backup %q: %w", ref.BackupRef.Name, err)
		}
		if backup.Status.State != backupv1alpha1.BackupStateSucceeded {
			return nil, nil, controller.WaitFor(fmt.Sprintf(
				"source DuckLake Backup %q is in state %q",
				backup.Name, backup.Status.State))
		}
		manifest, err := readRecoveryManifest(c, backup)
		if err != nil {
			return nil, nil, err
		}
		catalogBackup := manifest.CatalogBackup
		if backup.Status.OperatorBackupRef != nil {
			catalogBackup = backup.Status.OperatorBackupRef.Name
		}
		if catalogBackup == "" {
			return nil, nil, fmt.Errorf(
				"source DuckLake Backup %q has no delegated catalog Backup", backup.Name)
		}
		return manifest, &backupv1alpha1.DataSource{
			Type: backupv1alpha1.DataSourceTypeBackup,
			Backup: &backupv1alpha1.DataSourceBackup{
				BackupRef: commonv1alpha1.ObjectRef{Name: catalogBackup},
			},
		}, nil

	case backupv1alpha1.DataSourceTypePointInTime:
		pitr := restore.Spec.DataSource.PointInTime
		if pitr == nil || pitr.Source.InstanceRef == nil {
			return nil, nil, fmt.Errorf("source DuckLake Instance is required for point-in-time recovery")
		}
		source := &corev1alpha1.Instance{}
		if err := c.Get(source, pitr.Source.InstanceRef.Name); err != nil {
			return nil, nil, fmt.Errorf("get source DuckLake Instance %q: %w", pitr.Source.InstanceRef.Name, err)
		}
		desired, err := resolveDesiredForInstance(c, source)
		if err != nil {
			return nil, nil, err
		}
		manifest, err := buildRecoveryManifestForInstance(c, source, desired)
		if err != nil {
			return nil, nil, err
		}
		if !catalogHasPITRStorage(
			manifest.CatalogSpec.Backup, pitr.Source.StorageRef.Name) {
			return nil, nil, fmt.Errorf(
				"source catalog Instance %q does not configure PITR storage %q",
				manifest.CatalogInstance, pitr.Source.StorageRef.Name)
		}
		return manifest, &backupv1alpha1.DataSource{
			Type: backupv1alpha1.DataSourceTypePointInTime,
			PointInTime: &backupv1alpha1.DataSourcePointInTime{
				Source: backupv1alpha1.StreamSource{
					InstanceRef: &commonv1alpha1.ObjectRef{Name: manifest.CatalogInstance},
					StorageRef:  commonv1alpha1.ObjectRef{Name: pitr.Source.StorageRef.Name},
				},
				RecoveryTarget: pitr.RecoveryTarget,
				Date:           pitr.Date,
			},
		}, nil
	default:
		return nil, nil, fmt.Errorf(
			"unsupported DuckLake recovery source %q", restore.Spec.DataSource.Type)
	}
}

func ensureInstanceRecoveryManifest(
	c *controller.Context,
	manifest *recoveryManifest,
) error {
	raw, err := json.Marshal(manifest)
	if err != nil {
		return fmt.Errorf("encode target recovery manifest: %w", err)
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      instanceRecoveryManifestSecretName(c.Name()),
			Namespace: c.Namespace(),
		},
	}
	if _, err := controllerutil.CreateOrUpdate(c.Context(), c.Client(), secret, func() error {
		secret.Type = corev1.SecretTypeOpaque
		secret.Data = map[string][]byte{recoveryManifestSecretKey: raw}
		return controllerutil.SetControllerReference(
			c.Instance(), secret, c.Client().Scheme())
	}); err != nil {
		return fmt.Errorf("apply target recovery manifest Secret: %w", err)
	}
	return nil
}

func readInstanceRecoveryManifest(
	c *controller.Context,
) (*recoveryManifest, error) {
	secret := &corev1.Secret{}
	if err := c.Get(secret, instanceRecoveryManifestSecretName(c.Name())); err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("get target recovery manifest: %w", err)
	}
	raw := secret.Data[recoveryManifestSecretKey]
	if len(raw) == 0 {
		return nil, fmt.Errorf(
			"target recovery manifest Secret %q is missing %q",
			secret.Name, recoveryManifestSecretKey)
	}
	manifest := &recoveryManifest{}
	if err := json.Unmarshal(raw, manifest); err != nil {
		return nil, fmt.Errorf("decode target recovery manifest: %w", err)
	}
	return manifest, nil
}

// BackupStorageStatuses mirrors the catalog provider's authoritative PITR
// window onto the DuckLake stream.
func (p *Provider) BackupStorageStatuses(
	c *controller.Context,
) ([]corev1alpha1.InstanceBackupStorageStatus, error) {
	var params definition.Parameters
	if err := c.DecodeParameters(&params); err != nil {
		return nil, fmt.Errorf("decode DuckLake parameters: %w", err)
	}
	catalogName := params.Catalog.InstanceRef
	if c.Instance().Spec.DataSource != nil {
		manifest, err := recoveryManifestForInstance(c)
		if err != nil {
			return nil, err
		}
		catalogName = manifest.CatalogInstance
	}
	if catalogName == "" {
		return nil, nil
	}
	catalog := &corev1alpha1.Instance{}
	if err := c.Get(catalog, catalogName); err != nil {
		return nil, fmt.Errorf("get catalog Instance %q: %w", catalogName, err)
	}
	if catalog.Status.Backup == nil || c.Instance().Spec.Backup == nil {
		return nil, nil
	}
	byName := make(map[string]corev1alpha1.InstanceBackupStorageStatus,
		len(catalog.Status.Backup.Storages))
	for _, status := range catalog.Status.Backup.Storages {
		byName[status.Name] = status
	}
	out := make([]corev1alpha1.InstanceBackupStorageStatus, 0,
		len(c.Instance().Spec.Backup.Storages))
	for _, configured := range c.Instance().Spec.Backup.Storages {
		name := configured.StorageRef.Name
		status, ok := byName[name]
		if !ok {
			status = corev1alpha1.InstanceBackupStorageStatus{
				Name:    name,
				Reason:  "CatalogBackupStorageMissing",
				Message: "the referenced catalog Instance does not report this backup storage",
			}
		}
		status.Name = name
		out = append(out, status)
	}
	return out, nil
}

func (p *Provider) CleanupBackup(
	c *controller.Context,
	backup *backupv1alpha1.Backup,
) (bool, error) {
	delegated := &backupv1alpha1.Backup{}
	err := c.Get(delegated, delegatedBackupName(backup.Name))
	delegatedMissing := apierrors.IsNotFound(err)
	if err != nil && !delegatedMissing {
		return false, fmt.Errorf("get delegated catalog Backup: %w", err)
	}
	if backup.Spec.DeletionPolicy == backupv1alpha1.BackupDeletionPolicyRetain {
		if !delegatedMissing && delegated.DeletionTimestamp.IsZero() {
			original := delegated.DeepCopy()
			delegated.OwnerReferences = withoutController(delegated.OwnerReferences, backup)
			delegated.Spec.DeletionPolicy = backupv1alpha1.BackupDeletionPolicyRetain
			if err := c.Client().Patch(
				c.Context(), delegated, client.MergeFrom(original)); err != nil {
				return false, fmt.Errorf("retain delegated catalog Backup: %w", err)
			}
		}
		if err := retainRecoveryManifest(c, backup); err != nil {
			return false, err
		}
		return true, nil
	}
	if delegatedMissing {
		return true, nil
	}
	if delegated.DeletionTimestamp.IsZero() {
		if err := c.Delete(delegated); err != nil {
			return false, fmt.Errorf("delete delegated catalog Backup: %w", err)
		}
	}
	return false, nil
}

func retainRecoveryManifest(
	c *controller.Context,
	backup *backupv1alpha1.Backup,
) error {
	manifest := &corev1.Secret{}
	err := c.Get(manifest, recoveryManifestSecretName(backup.Name))
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get recovery manifest for retention: %w", err)
	}
	original := manifest.DeepCopy()
	manifest.OwnerReferences = withoutController(manifest.OwnerReferences, backup)
	if err := c.Client().Patch(
		c.Context(), manifest, client.MergeFrom(original)); err != nil {
		return fmt.Errorf("retain recovery manifest: %w", err)
	}
	return nil
}

func (p *Provider) CleanupRestore(
	_ *controller.Context,
	_ *backupv1alpha1.Restore,
) (bool, error) {
	// The recovered catalog Instance is owned by the DuckLake Instance and
	// remains the lake's durable catalog after the Restore record is removed.
	return true, nil
}

func (p *Provider) BackupWatches() []controller.WatchConfig {
	return []controller.WatchConfig{
		controller.WatchOwned(&backupv1alpha1.Backup{}),
	}
}

func (p *Provider) RestoreWatches() []controller.WatchConfig {
	return []controller.WatchConfig{
		controller.WatchExternal(
			&corev1alpha1.Instance{},
			handler.EnqueueRequestsFromMapFunc(func(
				_ context.Context,
				obj client.Object,
			) []reconcile.Request {
				restore := obj.GetLabels()[recoveryRestoreLabel]
				if restore == "" {
					return nil
				}
				return []reconcile.Request{{
					NamespacedName: types.NamespacedName{
						Namespace: obj.GetNamespace(),
						Name:      restore,
					},
				}}
			}),
		),
	}
}

func withoutController(
	refs []metav1.OwnerReference,
	owner client.Object,
) []metav1.OwnerReference {
	out := make([]metav1.OwnerReference, 0, len(refs))
	for _, ref := range refs {
		if ref.Controller != nil && *ref.Controller &&
			ref.Name == owner.GetName() &&
			ref.UID == owner.GetUID() {
			continue
		}
		out = append(out, ref)
	}
	return out
}

func mergeLabels(dst, add map[string]string) map[string]string {
	if dst == nil {
		dst = make(map[string]string, len(add))
	}
	for key, value := range add {
		dst[key] = value
	}
	return dst
}

func delegatedBackupName(name string) string {
	return boundedName(name, "-catalog-backup")
}

func recoveryManifestSecretName(name string) string {
	return boundedName(name, "-ducklake-recovery")
}

func recoveryCatalogInstanceName(name string) string {
	return boundedName(name, "-recovered-catalog")
}

func instanceRecoveryManifestSecretName(name string) string {
	return boundedName(name, "-recovery-state")
}
