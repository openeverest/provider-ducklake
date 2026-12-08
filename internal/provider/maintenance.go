package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	maintenanceModeDisabled    = "disabled"
	maintenanceModeReport      = "report"
	maintenanceModeDestructive = "destructive"

	defaultMaintenanceSchedule      = "0 3 * * *"
	defaultSnapshotRetentionSeconds = 30 * 24 * 60 * 60
	defaultOrphanGraceSeconds       = 7 * 24 * 60 * 60
	maintenanceAdvisoryClass        = 1145452114
	maintenanceAdvisoryKey          = 176858096
	maintenanceSQLContractRevision  = "v2"
)

type maintenanceReport struct {
	Kind                    string `json:"kind"`
	Revision                string `json:"revision"`
	Mode                    string `json:"mode"`
	State                   string `json:"state"`
	ObservedAt              string `json:"observedAt"`
	RecoveryFloor           string `json:"recoveryFloor"`
	SnapshotFloor           string `json:"snapshotFloor"`
	OrphanFloor             string `json:"orphanFloor"`
	CandidateSnapshots      int64  `json:"candidateSnapshots"`
	CandidateCompactTables  int64  `json:"candidateCompactTables"`
	CandidateScheduledFiles int64  `json:"candidateScheduledFiles"`
	CandidateScheduledBytes int64  `json:"candidateScheduledBytes"`
	CandidateOrphans        int64  `json:"candidateOrphans"`
	CandidateOrphanBytes    int64  `json:"candidateOrphanBytes"`
	DeletedScheduledFiles   int64  `json:"deletedScheduledFiles"`
	DeletedScheduledBytes   int64  `json:"deletedScheduledBytes"`
	DeletedOrphans          int64  `json:"deletedOrphans"`
	DeletedOrphanBytes      int64  `json:"deletedOrphanBytes"`
	ReclaimedBytes          int64  `json:"reclaimedBytes"`
}

type maintenanceSafety struct {
	Safe          bool
	Reason        string
	Message       string
	RecoveryFloor time.Time
}

func effectiveMaintenanceMode(mode string) string {
	switch mode {
	case "", maintenanceModeDisabled:
		return maintenanceModeDisabled
	default:
		return mode
	}
}

func applyMaintenanceCronJob(c *controller.Context, desired *desiredLake) (map[string]string, error) {
	requested := effectiveMaintenanceMode(desired.parameters.Operations.Maintenance.Mode)
	name := maintenanceCronJobName(c.Name())
	if requested == maintenanceModeDisabled {
		cron := &batchv1.CronJob{}
		if err := c.Get(cron, name); err == nil {
			if err := c.Delete(cron); err != nil {
				return nil, fmt.Errorf("delete disabled maintenance CronJob: %w", err)
			}
		} else if !apierrors.IsNotFound(err) {
			return nil, fmt.Errorf("get maintenance CronJob: %w", err)
		}
		return map[string]string{
			"maintenanceRequestedMode": maintenanceModeDisabled,
			"maintenanceEffectiveMode": maintenanceModeDisabled,
			"maintenanceState":         "disabled",
		}, nil
	}

	safety, err := maintenanceIsSafe(c, desired)
	if err != nil {
		return nil, err
	}
	executionMode := maintenanceModeReport
	if requested == maintenanceModeDestructive && safety.Safe {
		ready, err := compatibleMaintenanceReport(c, desired, safety.RecoveryFloor)
		if err != nil {
			return nil, err
		}
		if ready {
			executionMode = maintenanceModeDestructive
		}
	}

	revision := maintenanceRevision(desired, safety.RecoveryFloor)
	labels := operationLabels(c.Name(), operationMaintenance, revision)
	one := int32(1)
	zero := int32(0)
	deadline := int64(30 * 60)
	ttl := int32(24 * 60 * 60)
	cron := &batchv1.CronJob{
		ObjectMeta: c.ObjectMeta(name),
		Spec: batchv1.CronJobSpec{
			Schedule:                   maintenanceSchedule(desired.parameters.Operations.Maintenance.Schedule),
			ConcurrencyPolicy:          batchv1.ForbidConcurrent,
			SuccessfulJobsHistoryLimit: &one,
			FailedJobsHistoryLimit:     &one,
			JobTemplate: batchv1.JobTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: batchv1.JobSpec{
					BackoffLimit:            &zero,
					ActiveDeadlineSeconds:   &deadline,
					TTLSecondsAfterFinished: &ttl,
					Template: operationPodTemplate(
						desired, labels,
						maintenanceSQL(desired, revision, executionMode, safety, safety.Safe),
					),
				},
			},
		},
	}
	cron.Labels = labels
	if err := c.Apply(cron); err != nil {
		return nil, fmt.Errorf("apply maintenance CronJob: %w", err)
	}
	details := map[string]string{
		"maintenanceRequestedMode": requested,
		"maintenanceEffectiveMode": executionMode,
		"maintenanceState":         "scheduled",
		"maintenanceRevision":      revision,
	}
	if !safety.Safe {
		details["maintenanceState"] = "blocked"
		details["maintenanceReason"] = safety.Reason
		details["maintenanceMessage"] = safety.Message
	} else if requested == maintenanceModeDestructive &&
		executionMode == maintenanceModeReport {
		details["maintenanceState"] = "waiting-for-report"
		details["maintenanceReason"] = "CompatibleReportRequired"
		details["maintenanceMessage"] = "destructive maintenance remains blocked until the matching report Job succeeds"
	}
	return details, nil
}

func compatibleMaintenanceReport(
	c *controller.Context,
	desired *desiredLake,
	floor time.Time,
) (bool, error) {
	jobs := &batchv1.JobList{}
	if err := c.List(jobs,
		client.InNamespace(c.Namespace()),
		client.Limit(4),
		client.MatchingLabels{
			operationLabelInstance: c.Name(),
			operationLabelType:     operationMaintenance,
			operationLabelRevision: maintenanceRevision(desired, floor),
		},
	); err != nil {
		return false, err
	}
	expectedRevision := maintenanceRevision(desired, floor)
	for i := range jobs.Items {
		job := &jobs.Items[i]
		if !jobComplete(job) {
			continue
		}
		pods := &corev1.PodList{}
		if err := c.List(pods,
			client.InNamespace(c.Namespace()),
			client.Limit(4),
			client.MatchingLabels{"job-name": job.Name},
		); err != nil {
			return false, err
		}
		for pi := range pods.Items {
			for _, status := range pods.Items[pi].Status.ContainerStatuses {
				if status.State.Terminated == nil {
					continue
				}
				report := &maintenanceReport{}
				if err := decodeOperationReport(
					status.State.Terminated.Message, report,
				); err == nil &&
					report.Kind == operationMaintenance &&
					report.Revision == expectedRevision &&
					report.State == "succeeded" &&
					(report.Mode == maintenanceModeReport ||
						report.Mode == maintenanceModeDestructive) {
					return true, nil
				}
			}
		}
	}
	return false, nil
}

func maintenanceIsSafe(c *controller.Context, desired *desiredLake) (maintenanceSafety, error) {
	capabilities := desired.storageBackend
	for capability, value := range map[string]capability{
		"basic operations": capabilities.BasicOperations,
		"prefix isolation": capabilities.PrefixIsolation,
		"recovery":         capabilities.Recovery,
	} {
		if value != capabilityVerified {
			return maintenanceSafety{
				Reason:  "StorageCapabilityUnverified",
				Message: fmt.Sprintf("storage %s capability is %s, not verified", capability, value),
			}, nil
		}
	}
	if len(desired.storageCABundle) != 0 {
		return maintenanceSafety{
			Reason: "StorageCustomCAUnsupported",
			Message: "DuckLake cleanup functions cannot use a custom storage CA; " +
				"maintenance is blocked until the target supports that configuration",
		}, nil
	}
	recovery, err := recoveryDetails(c, desired)
	if err != nil {
		return maintenanceSafety{}, err
	}
	if recovery["recoveryState"] != recoveryStateConfigured {
		return maintenanceSafety{
			Reason:  recovery["recoveryReason"],
			Message: recovery["recoveryMessage"],
		}, nil
	}
	floor, err := time.Parse(time.RFC3339, recovery["recoveryEarliestTime"])
	if err != nil {
		return maintenanceSafety{}, fmt.Errorf("parse recovery floor: %w", err)
	}
	if effectiveMaintenanceMode(desired.parameters.Operations.Maintenance.Mode) ==
		maintenanceModeDestructive &&
		desired.credentialClass == storageCredentialReadOnly {
		return maintenanceSafety{
			Reason:  "StorageCredentialReadOnly",
			Message: "destructive maintenance requires a read-write or maintenance credential class",
		}, nil
	}
	return maintenanceSafety{Safe: true, Reason: "ContractValid", RecoveryFloor: floor}, nil
}

func maintenanceSQL(
	desired *desiredLake,
	revision, mode string,
	safety maintenanceSafety,
	destructiveSafe bool,
) string {
	spec := desired.parameters.Operations.Maintenance
	retention := spec.RetentionSeconds
	if retention <= 0 {
		retention = defaultSnapshotRetentionSeconds
	}
	orphanGrace := spec.OrphanGraceSeconds
	if orphanGrace <= 0 {
		orphanGrace = defaultOrphanGraceSeconds
	}
	recoveryFloor := "now()"
	if !safety.RecoveryFloor.IsZero() {
		recoveryFloor = sqlStringLiteral(
			safety.RecoveryFloor.UTC().Format(time.RFC3339))
	}
	actions := make([]string, 0, 3)
	destructive := mode == maintenanceModeDestructive && destructiveSafe
	preScheduled := "CREATE TEMP TABLE maintenance_scheduled_candidates(path VARCHAR);"
	preScheduledSizes := "CREATE TEMP TABLE maintenance_scheduled_sizes(path VARCHAR, size BIGINT);"
	preOrphans := "CREATE TEMP TABLE maintenance_orphan_candidates(path VARCHAR);"
	preOrphanSizes := "CREATE TEMP TABLE maintenance_orphan_sizes(path VARCHAR, size BIGINT);"
	if spec.ExpireSnapshots || spec.Compact {
		preScheduled = "CREATE TEMP TABLE maintenance_scheduled_candidates AS SELECT path FROM ducklake_cleanup_old_files('lake', dry_run => true, older_than => getvariable('maintenance_orphan_floor'));"
		preScheduledSizes = "SET VARIABLE maintenance_scheduled_paths = (SELECT coalesce(list(path), []::VARCHAR[]) FROM maintenance_scheduled_candidates); CREATE TEMP TABLE maintenance_scheduled_sizes AS SELECT filename AS path, size::BIGINT AS size FROM read_blob(getvariable('maintenance_scheduled_paths'));"
	}
	if spec.CleanupOrphans {
		preOrphans = "CREATE TEMP TABLE maintenance_orphan_candidates AS SELECT path FROM ducklake_delete_orphaned_files('lake', dry_run => true, older_than => getvariable('maintenance_orphan_floor'));"
		preOrphanSizes = "SET VARIABLE maintenance_orphan_paths = (SELECT coalesce(list(path), []::VARCHAR[]) FROM maintenance_orphan_candidates); CREATE TEMP TABLE maintenance_orphan_sizes AS SELECT filename AS path, size::BIGINT AS size FROM read_blob(getvariable('maintenance_orphan_paths'));"
	}
	if spec.ExpireSnapshots {
		if destructive {
			actions = append(actions,
				"CREATE TEMP TABLE maintenance_expired_snapshots AS SELECT * FROM ducklake_expire_snapshots('lake', older_than => getvariable('maintenance_snapshot_floor'));")
		}
	}
	if spec.Compact && destructive {
		actions = append(actions,
			"CREATE TEMP TABLE maintenance_compacted_files AS SELECT * FROM ducklake_merge_adjacent_files('lake');")
	}
	if destructive && (spec.ExpireSnapshots || spec.Compact) {
		actions = append(actions,
			"CREATE TEMP TABLE maintenance_scheduled_deleted AS SELECT path FROM ducklake_cleanup_old_files('lake', dry_run => false, older_than => getvariable('maintenance_orphan_floor'));")
	} else {
		actions = append(actions,
			"CREATE TEMP TABLE maintenance_scheduled_deleted(path VARCHAR);")
	}
	if spec.CleanupOrphans && destructive {
		actions = append(actions,
			"CREATE TEMP TABLE maintenance_orphans_deleted AS SELECT path FROM ducklake_delete_orphaned_files('lake', dry_run => false, older_than => getvariable('maintenance_orphan_floor'));")
	} else {
		actions = append(actions,
			"CREATE TEMP TABLE maintenance_orphans_deleted(path VARCHAR);")
	}
	lockSQL := ""
	if safety.Safe {
		lockSQL = fmt.Sprintf(`
ATTACH '' AS maintenance_catalog (TYPE postgres, SECRET catalog_secret);
CREATE TEMP TABLE maintenance_lock AS
SELECT CASE WHEN locked THEN 1 ELSE error('DuckLake maintenance lock is already held') END AS acquired
FROM postgres_query('maintenance_catalog',
  'SELECT pg_try_advisory_lock(%d, %d) AS locked');
`, maintenanceAdvisoryClass, maintenanceAdvisoryKey)
	}
	actionSQL := strings.Join(actions, "\n")
	candidateSnapshots := "0::BIGINT"
	if spec.ExpireSnapshots {
		candidateSnapshots = "(SELECT count(*)::BIGINT FROM ducklake_snapshots('lake'), maintenance_policy WHERE snapshot_time < snapshot_floor)"
	}
	candidateCompactTables := "0::BIGINT"
	if spec.Compact {
		candidateCompactTables = "(SELECT count(*)::BIGINT FROM ducklake_table_info('lake') WHERE file_count > 1)"
	}
	unlockSQL := ""
	if safety.Safe {
		unlockSQL = fmt.Sprintf(`
CREATE TEMP TABLE maintenance_unlock AS
SELECT unlocked
FROM postgres_query('maintenance_catalog',
  'SELECT pg_advisory_unlock(%d, %d) AS unlocked');
`, maintenanceAdvisoryClass, maintenanceAdvisoryKey)
	}
	return operationAttachSQLFor(desired) + fmt.Sprintf(`
%s
CREATE TEMP TABLE maintenance_policy AS
SELECT
  %s::TIMESTAMPTZ AS recovery_floor,
  CASE
    WHEN now() - (%d * INTERVAL '1 second') < %s
      THEN now() - (%d * INTERVAL '1 second')
    ELSE %s
  END AS snapshot_floor,
  CASE
    WHEN now() - (%d * INTERVAL '1 second') < %s
      THEN now() - (%d * INTERVAL '1 second')
    ELSE %s
  END AS orphan_floor;
SET VARIABLE maintenance_snapshot_floor = (SELECT snapshot_floor FROM maintenance_policy);
SET VARIABLE maintenance_orphan_floor = (SELECT orphan_floor FROM maintenance_policy);
%s
%s
%s
%s
CREATE TEMP TABLE maintenance_candidate_counts AS
SELECT %s AS snapshots, %s AS compact_tables;
%s
%s
SELECT to_json(struct_pack(
  kind := 'maintenance',
  revision := %s,
  mode := %s,
  state := 'succeeded',
  observedAt := strftime(now() AT TIME ZONE 'UTC', '%%Y-%%m-%%dT%%H:%%M:%%SZ'),
  recoveryFloor := (SELECT strftime(recovery_floor AT TIME ZONE 'UTC', '%%Y-%%m-%%dT%%H:%%M:%%SZ') FROM maintenance_policy),
  snapshotFloor := (SELECT strftime(snapshot_floor AT TIME ZONE 'UTC', '%%Y-%%m-%%dT%%H:%%M:%%SZ') FROM maintenance_policy),
  orphanFloor := (SELECT strftime(orphan_floor AT TIME ZONE 'UTC', '%%Y-%%m-%%dT%%H:%%M:%%SZ') FROM maintenance_policy),
  candidateSnapshots := (SELECT snapshots FROM maintenance_candidate_counts),
  candidateCompactTables := (SELECT compact_tables FROM maintenance_candidate_counts),
  candidateScheduledFiles := (SELECT count(*)::BIGINT FROM maintenance_scheduled_candidates),
  candidateScheduledBytes := (SELECT coalesce(sum(size), 0)::BIGINT FROM maintenance_scheduled_sizes),
  candidateOrphans := (SELECT count(*)::BIGINT FROM maintenance_orphan_candidates),
  candidateOrphanBytes := (SELECT coalesce(sum(size), 0)::BIGINT FROM maintenance_orphan_sizes),
  deletedScheduledFiles := (SELECT count(*)::BIGINT FROM maintenance_scheduled_deleted),
  deletedScheduledBytes := (SELECT coalesce(sum(candidate.size), 0)::BIGINT FROM maintenance_scheduled_deleted deleted JOIN maintenance_scheduled_sizes candidate USING (path)),
  deletedOrphans := (SELECT count(*)::BIGINT FROM maintenance_orphans_deleted),
  deletedOrphanBytes := (SELECT coalesce(sum(candidate.size), 0)::BIGINT FROM maintenance_orphans_deleted deleted JOIN maintenance_orphan_sizes candidate USING (path)),
  reclaimedBytes := (
    SELECT coalesce(sum(candidate.size), 0)::BIGINT
    FROM (
      SELECT candidate.path, candidate.size
      FROM maintenance_scheduled_deleted deleted
      JOIN maintenance_scheduled_sizes candidate USING (path)
      UNION ALL
      SELECT candidate.path, candidate.size
      FROM maintenance_orphans_deleted deleted
      JOIN maintenance_orphan_sizes candidate USING (path)
    ) candidate
  )
))::VARCHAR;`,
		lockSQL,
		recoveryFloor,
		retention, recoveryFloor, retention, recoveryFloor,
		orphanGrace, recoveryFloor, orphanGrace, recoveryFloor,
		preScheduled,
		preScheduledSizes,
		preOrphans,
		preOrphanSizes,
		candidateSnapshots,
		candidateCompactTables,
		actionSQL,
		unlockSQL,
		sqlStringLiteral(revision),
		sqlStringLiteral(mode),
	)
}

func maintenanceStatusDetails(
	c *controller.Context,
	desired *desiredLake,
) (map[string]string, error) {
	requested := effectiveMaintenanceMode(desired.parameters.Operations.Maintenance.Mode)
	details := map[string]string{
		"maintenanceRequestedMode": requested,
		"maintenanceEffectiveMode": maintenanceModeDisabled,
		"maintenanceState":         "disabled",
	}
	if requested == maintenanceModeDisabled {
		observeMaintenance(c, nil, false, "")
		return details, nil
	}
	safety, err := maintenanceIsSafe(c, desired)
	if err != nil {
		return nil, err
	}
	revision := maintenanceRevision(desired, safety.RecoveryFloor)
	observation, err := latestOperationObservation(
		c, operationMaintenance, revision, &maintenanceReport{},
	)
	if err != nil {
		return nil, err
	}
	effective := maintenanceModeReport
	if requested == maintenanceModeDestructive && safety.Safe {
		reportReady, err := compatibleMaintenanceReport(c, desired, safety.RecoveryFloor)
		if err != nil {
			return nil, err
		}
		if reportReady {
			effective = maintenanceModeDestructive
		}
	}
	details["maintenanceEffectiveMode"] = effective
	details["maintenanceRevision"] = revision
	details["maintenanceState"] = "scheduled"
	if requested == maintenanceModeDestructive &&
		safety.Safe &&
		effective == maintenanceModeReport {
		details["maintenanceState"] = "waiting-for-report"
		details["maintenanceReason"] = "CompatibleReportRequired"
	}
	if !safety.Safe {
		details["maintenanceState"] = "blocked"
		details["maintenanceReason"] = safety.Reason
		details["maintenanceMessage"] = safety.Message
	}
	if observation.JobName != "" {
		details["maintenanceJob"] = observation.JobName
	}
	if observation.Failed {
		details["maintenanceState"] = "failed"
		details["maintenanceFailure"] = observation.Failure
		observeMaintenance(c, nil, true, effective)
		return details, nil
	}
	report, ok := observation.Report.(*maintenanceReport)
	if !ok {
		observeMaintenance(c, nil, false, effective)
		return details, nil
	}
	if safety.Safe {
		details["maintenanceState"] = "succeeded"
	}
	details["maintenanceLastRunAt"] = report.ObservedAt
	details["maintenanceLastMode"] = report.Mode
	details["maintenanceRecoveryFloor"] = report.RecoveryFloor
	details["maintenanceSnapshotFloor"] = report.SnapshotFloor
	details["maintenanceOrphanFloor"] = report.OrphanFloor
	details["maintenanceCandidateSnapshots"] = strconv.FormatInt(report.CandidateSnapshots, 10)
	details["maintenanceCandidateCompactTables"] = strconv.FormatInt(report.CandidateCompactTables, 10)
	details["maintenanceCandidateScheduledFiles"] = strconv.FormatInt(report.CandidateScheduledFiles, 10)
	details["maintenanceCandidateScheduledBytes"] = strconv.FormatInt(report.CandidateScheduledBytes, 10)
	details["maintenanceCandidateOrphans"] = strconv.FormatInt(report.CandidateOrphans, 10)
	details["maintenanceCandidateOrphanBytes"] = strconv.FormatInt(report.CandidateOrphanBytes, 10)
	details["maintenanceDeletedScheduledFiles"] = strconv.FormatInt(report.DeletedScheduledFiles, 10)
	details["maintenanceDeletedScheduledBytes"] = strconv.FormatInt(report.DeletedScheduledBytes, 10)
	details["maintenanceDeletedOrphans"] = strconv.FormatInt(report.DeletedOrphans, 10)
	details["maintenanceDeletedOrphanBytes"] = strconv.FormatInt(report.DeletedOrphanBytes, 10)
	details["maintenanceReclaimedBytes"] = strconv.FormatInt(report.ReclaimedBytes, 10)
	observeMaintenance(c, report, false, effective)
	return details, nil
}

func maintenanceSchedule(schedule string) string {
	if schedule != "" {
		return schedule
	}
	return defaultMaintenanceSchedule
}

func maintenanceCronJobName(instance string) string {
	return boundedName(instance, "-maintenance")
}

func maintenanceRevision(desired *desiredLake, floor time.Time) string {
	spec := desired.parameters.Operations.Maintenance
	parts := []string{
		maintenanceSQLContractRevision,
		initializationRevision(desired),
		desired.credentialRevision,
		strconv.FormatBool(spec.ExpireSnapshots),
		strconv.FormatBool(spec.Compact),
		strconv.FormatBool(spec.CleanupOrphans),
		strconv.FormatInt(spec.RetentionSeconds, 10),
		strconv.FormatInt(spec.OrphanGraceSeconds, 10),
		desired.storageBackend.BasicOperations.String(),
		desired.storageBackend.PrefixIsolation.String(),
		desired.storageBackend.Recovery.String(),
	}
	if !floor.IsZero() {
		parts = append(parts, floor.UTC().Format(time.RFC3339))
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:6])
}
