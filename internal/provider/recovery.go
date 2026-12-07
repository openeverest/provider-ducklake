package provider

import (
	"fmt"
	"sort"
	"time"

	corev1alpha1 "github.com/openeverest/openeverest/v2/api/core/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	recoveryContractVersionV1  = "v1"
	recoveryModeRetained       = "catalog-pitr-plus-retained-objects"
	recoveryStateConfigured    = "configured"
	recoveryStateUnavailable   = "unavailable"
	recoveryStateUnsupported   = "unsupported"
	recoveryRetentionRetained  = "provider-retain-all"
	recoveryRetentionProtected = "provider-recovery-window-protected"
)

func recoveryDetails(
	c *controller.Context,
	desired *desiredLake,
) (map[string]string, error) {
	if desired.parameters.Catalog.InstanceRef == "" {
		return buildRecoveryDetails(desired, nil), nil
	}

	catalog := &corev1alpha1.Instance{}
	err := c.Get(catalog, desired.parameters.Catalog.InstanceRef)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return buildRecoveryDetails(desired, nil), nil
		}
		return nil, fmt.Errorf("get catalog Instance %q: %w",
			desired.parameters.Catalog.InstanceRef, err)
	}
	return buildRecoveryDetails(desired, catalog), nil
}

func buildRecoveryDetails(
	desired *desiredLake,
	catalog *corev1alpha1.Instance,
) map[string]string {
	details := map[string]string{
		"recoveryContractVersion": recoveryContractVersionV1,
		"recoveryMode":            recoveryModeRetained,
		"recoveryState":           recoveryStateUnavailable,
		"recoveryObjectRetention": recoveryRetentionRetained,
	}
	if effectiveMaintenanceMode(desired.parameters.Operations.Maintenance.Mode) ==
		maintenanceModeDestructive {
		details["recoveryObjectRetention"] = recoveryRetentionProtected
	}

	if desired.parameters.Catalog.InstanceRef == "" {
		setRecoveryReason(details, "CatalogInstanceRefRequired",
			"recovery status requires catalog.instanceRef to observe the PostgreSQL PITR window")
		details["recoveryState"] = recoveryStateUnsupported
		return details
	}
	if desired.storageBackend.Recovery != capabilityVerified {
		setRecoveryReason(details, "ObjectRecoveryUnverified",
			fmt.Sprintf("backend %q has no verified retained-object recovery contract",
				desired.storageBackend.Name))
		details["recoveryState"] = recoveryStateUnsupported
		return details
	}
	if catalog == nil {
		setRecoveryReason(details, "CatalogInstanceUnavailable",
			"the referenced catalog Instance is not present")
		return details
	}

	window, ok := catalogRecoveryWindow(catalog)
	if !ok {
		setRecoveryReason(details, "CatalogPITRUnavailable",
			"the referenced catalog Instance does not report a contiguous available PITR window")
		return details
	}

	details["recoveryState"] = recoveryStateConfigured
	details["recoveryReason"] = "ContractValid"
	details["recoveryMessage"] = "the reported catalog PITR window is covered by provider-retained object data when no external deletion or corruption occurs"
	details["recoveryCatalogStorage"] = window.storage
	details["recoveryEarliestTime"] = window.earliest.Format(time.RFC3339)
	details["recoveryLatestTime"] = window.latest.Format(time.RFC3339)
	return details
}

type recoveryWindow struct {
	storage  string
	earliest time.Time
	latest   time.Time
}

func catalogRecoveryWindow(catalog *corev1alpha1.Instance) (recoveryWindow, bool) {
	if catalog.Status.Backup == nil {
		return recoveryWindow{}, false
	}
	windows := make([]recoveryWindow, 0, len(catalog.Status.Backup.Storages))
	for _, storage := range catalog.Status.Backup.Storages {
		pitr := storage.PITR
		if pitr == nil ||
			pitr.State != corev1alpha1.PITRStateAvailable ||
			!validRecoveryTime(pitr.EarliestRestorableTime) ||
			!validRecoveryTime(pitr.LatestRestorableTime) {
			continue
		}
		earliest := pitr.EarliestRestorableTime.Time
		latest := pitr.LatestRestorableTime.Time
		if latest.Before(earliest) {
			continue
		}
		windows = append(windows, recoveryWindow{
			storage:  storage.Name,
			earliest: earliest,
			latest:   latest,
		})
	}
	if len(windows) == 0 {
		return recoveryWindow{}, false
	}
	sort.Slice(windows, func(i, j int) bool {
		if windows[i].earliest.Equal(windows[j].earliest) {
			return windows[i].storage < windows[j].storage
		}
		return windows[i].earliest.Before(windows[j].earliest)
	})
	return windows[0], true
}

func validRecoveryTime(value *metav1.Time) bool {
	return value != nil && !value.IsZero()
}

func setRecoveryReason(details map[string]string, reason, message string) {
	details["recoveryReason"] = reason
	details["recoveryMessage"] = message
}
