package provider

import (
	"context"
	"fmt"
	"time"

	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"

	"github.com/openeverest/provider-ducklake/definition/backupclasses"
	"github.com/openeverest/provider-ducklake/internal/common"
)

var _ controller.ProviderInterface = (*Provider)(nil)

// Provider reconciles durable DuckLake state. Query compute belongs to a
// separate plugin so it can scale, stop, and evolve independently.
type Provider struct {
	controller.BaseProvider
	references referenceIndex
}

// New creates the DuckLake provider.
func New() *Provider {
	p := &Provider{}
	p.BaseProvider = controller.BaseProvider{
		ProviderName: common.ProviderName,
		SchemeFuncs: []func(*runtime.Scheme) error{
			corev1.AddToScheme,
			batchv1.AddToScheme,
			rbacv1.AddToScheme,
			cnpgv1.AddToScheme,
			backupv1alpha1.AddToScheme,
			corev1alpha1.AddToScheme,
		},
		WatchConfigs: []controller.WatchConfig{
			controller.WatchOwned(&cnpgv1.DatabaseRole{}),
			controller.WatchOwned(&cnpgv1.Database{}),
			controller.WatchOwned(&corev1.Secret{}),
			controller.WatchOwned(&batchv1.Job{}),
			controller.WatchOwned(&batchv1.CronJob{}),
			controller.WatchOwned(&rbacv1.Role{}),
			controller.WatchOwned(&rbacv1.RoleBinding{}),
			controller.WatchExternal(
				&corev1.Pod{},
				handler.EnqueueRequestsFromMapFunc(p.enqueueOperation),
			),
			controller.WatchExternal(
				&cnpgv1.Cluster{},
				handler.EnqueueRequestsFromMapFunc(p.enqueueReferencedCluster),
			),
			controller.WatchExternal(
				&backupv1alpha1.BackupStorage{},
				handler.EnqueueRequestsFromMapFunc(p.enqueueReferencedStorage),
			),
			controller.WatchExternal(
				&backupv1alpha1.Restore{},
				handler.EnqueueRequestsFromMapFunc(p.enqueueRestoreTarget),
			),
			controller.WatchExternal(
				&corev1.Secret{},
				handler.EnqueueRequestsFromMapFunc(p.enqueueReferencedSecret),
			),
			controller.WatchExternal(
				&corev1alpha1.Instance{},
				handler.EnqueueRequestsFromMapFunc(p.enqueueReferencedCatalogInstance),
			),
		},
	}
	p.SetShippedBackupClasses(backupclasses.Shipped())
	return p
}

// Sync provisions the catalog database and role, then runs one pinned DuckDB
// Job to create/validate the DuckLake metadata in the configured S3 prefix.
func (p *Provider) Sync(c *controller.Context) error {
	l := log.FromContext(c.Context())
	l.Info("syncing lakehouse", "name", c.Name())

	dataSource, err := c.ReconcileDataSource()
	if err != nil {
		return fmt.Errorf("reconcile data source: %w", err)
	}
	if !dataSource.Done {
		return nil
	}
	if dataSource.State == controller.DataSourceStateFailed {
		return nil
	}

	desired, err := resolveDesired(c)
	if err != nil {
		return err
	}
	p.references.remember(c, desired)
	if err := ensureCatalogResources(c, desired); err != nil {
		return err
	}

	roleReady, dbReady, err := catalogResourcesReady(c, desired)
	if err != nil {
		return err
	}
	if !roleReady {
		return controller.WaitFor("waiting for the catalog role")
	}
	if !dbReady {
		return controller.WaitFor("waiting for the catalog database")
	}

	if err := applyRuntimeSecret(c, desired); err != nil {
		return err
	}
	if err := applyInitializationJob(c, desired); err != nil {
		return err
	}
	if err := applyInventoryCronJob(c, desired); err != nil {
		return err
	}
	_, err = applyMaintenanceCronJob(c, desired)
	return err
}

// Status reports readiness from the initialization Job and publishes the
// provider-independent connection contract consumed by compute and ETL.
func (p *Provider) Status(c *controller.Context) (controller.Status, error) {
	if c.Instance().Spec.DataSource != nil {
		dataSource := c.GetDataSourceStatus()
		if dataSource == nil || !dataSource.Done {
			return controller.Restoring("recovering the DuckLake catalog"), nil
		}
		if dataSource.State == controller.DataSourceStateFailed {
			return controller.Failed(dataSource.Message), nil
		}
	}

	desired, err := resolveDesired(c)
	if err != nil {
		return controller.Status{}, err
	}
	job := &batchv1.Job{}
	if err := c.Get(job, initializationJobName(c.Name(), desired)); err != nil {
		if apierrors.IsNotFound(err) {
			observeInstance(c, desired, false, 0)
			return controller.Progressing("waiting for DuckLake initialization"), nil
		}
		return controller.Status{}, err
	}
	for _, condition := range job.Status.Conditions {
		if condition.Type == batchv1.JobFailed && condition.Status == corev1.ConditionTrue {
			observeInstance(c, desired, false, 0)
			return controller.Failed(condition.Message), nil
		}
		if condition.Type == batchv1.JobComplete && condition.Status == corev1.ConditionTrue {
			details, err := connectionDetails(c)
			if err != nil {
				return controller.Status{}, err
			}
			verifiedAt := condition.LastTransitionTime.Time
			if verifiedAt.IsZero() {
				verifiedAt = job.CreationTimestamp.Time
			}
			if verifiedAt.IsZero() {
				verifiedAt = time.Now().UTC()
			}
			details.AdditionalProperties["catalogReachable"] = "verified"
			details.AdditionalProperties["storageReachable"] = "verified"
			details.AdditionalProperties["healthObservedAt"] = verifiedAt.Format(time.RFC3339)
			recovery, err := recoveryDetails(c, desired)
			if err != nil {
				return controller.Status{}, err
			}
			for key, value := range recovery {
				details.AdditionalProperties[key] = value
			}
			inventory, err := inventoryStatusDetails(c, desired)
			if err != nil {
				return controller.Status{}, err
			}
			for key, value := range inventory {
				details.AdditionalProperties[key] = value
			}
			maintenance, err := maintenanceStatusDetails(c, desired)
			if err != nil {
				return controller.Status{}, err
			}
			for key, value := range maintenance {
				details.AdditionalProperties[key] = value
			}
			observeInstance(c, desired, true, verifiedAt.Unix())
			return controller.ReadyWithConnectionDetails(details).WithAvailable(controller.Available), nil
		}
	}
	observeInstance(c, desired, false, 0)
	return controller.Progressing("initializing the DuckLake catalog and data path"), nil
}

// Cleanup relies on owner references and CNPG reclaim policies. Parquet
// objects are retained deliberately because deleting a prefix is destructive
// and cannot be safely coordinated across restored catalog versions.
func (p *Provider) Cleanup(c *controller.Context) error {
	p.references.forget(c)
	forgetInstanceMetrics(c)
	return nil
}

func (p *Provider) enqueueReferencedCluster(_ context.Context, obj client.Object) []reconcile.Request {
	return p.references.requestsForCluster(objectKey(obj))
}

func (p *Provider) enqueueReferencedStorage(_ context.Context, obj client.Object) []reconcile.Request {
	return p.references.requestsForStorage(objectKey(obj))
}

func (p *Provider) enqueueRestoreTarget(_ context.Context, obj client.Object) []reconcile.Request {
	restore, ok := obj.(*backupv1alpha1.Restore)
	if !ok || restore.Spec.InstanceRef.Name == "" {
		return nil
	}
	return []reconcile.Request{{
		NamespacedName: client.ObjectKey{
			Namespace: restore.Namespace,
			Name:      restore.Spec.InstanceRef.Name,
		},
	}}
}

func (p *Provider) enqueueReferencedSecret(_ context.Context, obj client.Object) []reconcile.Request {
	return p.references.requestsForSecret(objectKey(obj))
}

func (p *Provider) enqueueReferencedCatalogInstance(
	_ context.Context,
	obj client.Object,
) []reconcile.Request {
	return p.references.requestsForCatalogInstance(objectKey(obj))
}

func (p *Provider) enqueueOperation(
	_ context.Context,
	obj client.Object,
) []reconcile.Request {
	name := obj.GetLabels()[operationLabelInstance]
	if name == "" {
		return nil
	}
	return []reconcile.Request{{
		NamespacedName: client.ObjectKey{Namespace: obj.GetNamespace(), Name: name},
	}}
}
