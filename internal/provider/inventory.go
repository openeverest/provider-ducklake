package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/openeverest/openeverest/v2/provider-runtime/controller"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	defaultInventorySchedule      = "*/30 * * * *"
	defaultInventoryMaxAgeSeconds = 2 * 60 * 60
	operationLabelInstance        = "ducklake.openeverest.io/instance"
	operationLabelType            = "ducklake.openeverest.io/operation"
	operationLabelRevision        = "ducklake.openeverest.io/revision"
	operationInventory            = "inventory"
	operationMaintenance          = "maintenance"
)

type inventoryReport struct {
	Kind             string `json:"kind"`
	Revision         string `json:"revision,omitempty"`
	ObservedAt       string `json:"observedAt"`
	Tables           int64  `json:"tables"`
	Snapshots        int64  `json:"snapshots"`
	DataFiles        int64  `json:"dataFiles"`
	DeleteFiles      int64  `json:"deleteFiles"`
	DataBytes        int64  `json:"dataBytes"`
	DeleteBytes      int64  `json:"deleteBytes"`
	LastWrite        string `json:"lastWrite,omitempty"`
	CatalogReachable bool   `json:"catalogReachable"`
	StorageReachable bool   `json:"storageReachable"`
}

type operationObservation struct {
	Report     any
	Failed     bool
	Failure    string
	FinishedAt time.Time
	JobName    string
}

func inventorySchedule(parametersSchedule string) string {
	if parametersSchedule != "" {
		return parametersSchedule
	}
	return defaultInventorySchedule
}

func inventoryMaxAge(seconds int64) time.Duration {
	if seconds <= 0 {
		seconds = defaultInventoryMaxAgeSeconds
	}
	return time.Duration(seconds) * time.Second
}

func applyInventoryCronJob(c *controller.Context, desired *desiredLake) error {
	one := int32(1)
	zero := int32(0)
	deadline := int64(15 * 60)
	ttl := int32(2 * 60 * 60)
	revision := inventoryRevision(desired)
	labels := operationLabels(c.Name(), operationInventory, revision)
	cron := &batchv1.CronJob{
		ObjectMeta: c.ObjectMeta(inventoryCronJobName(c.Name())),
		Spec: batchv1.CronJobSpec{
			Schedule:                   inventorySchedule(desired.parameters.Operations.Inventory.Schedule),
			ConcurrencyPolicy:          batchv1.ForbidConcurrent,
			SuccessfulJobsHistoryLimit: &one,
			FailedJobsHistoryLimit:     &one,
			JobTemplate: batchv1.JobTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: batchv1.JobSpec{
					BackoffLimit:            &zero,
					ActiveDeadlineSeconds:   &deadline,
					TTLSecondsAfterFinished: &ttl,
					Template:                operationPodTemplate(desired, labels, inventorySQL(revision)),
				},
			},
		},
	}
	cron.Labels = labels
	if err := c.Apply(cron); err != nil {
		return fmt.Errorf("apply inventory CronJob: %w", err)
	}
	return nil
}

func operationPodTemplate(
	desired *desiredLake,
	labels map[string]string,
	sql string,
) corev1.PodTemplateSpec {
	return corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Labels: labels},
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			Containers: []corev1.Container{{
				Name:    "operation-report",
				Image:   desired.image,
				Command: []string{"/bin/sh"},
				Args: []string{
					"-ec",
					`duckdb -noheader -list -bail -c "$1" > /dev/termination-log`,
					"duckdb-report",
					sql,
				},
				Env: envFromSecret(runtimeSecretName(desired.instanceName),
					"CATALOG_HOST:catalogHost",
					"CATALOG_PORT:catalogPort",
					"CATALOG_DATABASE:catalogDatabase",
					"CATALOG_USERNAME:catalogUsername",
					"CATALOG_PASSWORD:catalogPassword",
					"METADATA_SCHEMA:metadataSchema",
					"DATA_PATH:dataPath",
					"S3_ENDPOINT:storageEndpoint",
					"S3_REGION:storageRegion",
					"S3_ACCESS_KEY_ID:storageAccessKeyId",
					"S3_SECRET_ACCESS_KEY:storageSecretAccess",
					"S3_USE_SSL:storageUseSSL",
					"S3_PATH_STYLE:storagePathStyle",
				),
				TerminationMessagePolicy: corev1.TerminationMessageReadFile,
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("50m"),
						corev1.ResourceMemory: resource.MustParse("128Mi"),
					},
					Limits: corev1.ResourceList{
						corev1.ResourceCPU:    resource.MustParse("1"),
						corev1.ResourceMemory: resource.MustParse("1Gi"),
					},
				},
			}},
		},
	}
}

func operationLabels(instance, operation, revision string) map[string]string {
	return map[string]string{
		operationLabelInstance: instance,
		operationLabelType:     operation,
		operationLabelRevision: revision,
	}
}

func inventoryCronJobName(instance string) string {
	return boundedName(instance, "-inventory")
}

func inventoryRevision(desired *desiredLake) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		initializationRevision(desired),
		inventorySQL("revision"),
	}, "\x00")))
	return hex.EncodeToString(sum[:6])
}

func inventorySQL(revision string) string {
	return operationAttachSQL + fmt.Sprintf(`
CREATE TEMP TABLE operation_table_inventory AS
SELECT
  count(*)::BIGINT AS tables,
  coalesce(sum(file_count), 0)::BIGINT AS data_files,
  coalesce(sum(delete_file_count), 0)::BIGINT AS delete_files,
  coalesce(sum(file_size_bytes), 0)::BIGINT AS data_bytes,
  coalesce(sum(delete_file_size_bytes), 0)::BIGINT AS delete_bytes
FROM ducklake_table_info('lake');
CREATE TEMP TABLE operation_snapshot_inventory AS
SELECT
  count(*)::BIGINT AS snapshots,
  strftime(max(snapshot_time) AT TIME ZONE 'UTC', '%%Y-%%m-%%dT%%H:%%M:%%SZ') AS last_write
FROM ducklake_snapshots('lake');
CREATE TEMP TABLE operation_storage_probe AS
SELECT file FROM glob(getenv('DATA_PATH') || '**/*.parquet') LIMIT 1;
SELECT to_json(struct_pack(
  kind := 'inventory',
  revision := %s,
  observedAt := strftime(now() AT TIME ZONE 'UTC', '%%Y-%%m-%%dT%%H:%%M:%%SZ'),
  tables := (SELECT tables FROM operation_table_inventory),
  snapshots := (SELECT snapshots FROM operation_snapshot_inventory),
  dataFiles := (SELECT data_files FROM operation_table_inventory),
  deleteFiles := (SELECT delete_files FROM operation_table_inventory),
  dataBytes := (SELECT data_bytes FROM operation_table_inventory),
  deleteBytes := (SELECT delete_bytes FROM operation_table_inventory),
  lastWrite := (SELECT last_write FROM operation_snapshot_inventory),
  catalogReachable := true,
  storageReachable := true
))::VARCHAR;`, sqlStringLiteral(revision))
}

const operationAttachSQL = `
INSTALL httpfs;
INSTALL postgres;
INSTALL ducklake;
LOAD httpfs;
LOAD postgres;
LOAD ducklake;
CREATE SECRET catalog_secret (
  TYPE postgres,
  HOST getenv('CATALOG_HOST'),
  PORT (getenv('CATALOG_PORT'))::INTEGER,
  DATABASE getenv('CATALOG_DATABASE'),
  USER getenv('CATALOG_USERNAME'),
  PASSWORD getenv('CATALOG_PASSWORD')
);
CREATE SECRET storage_secret (
  TYPE s3,
  KEY_ID getenv('S3_ACCESS_KEY_ID'),
  SECRET getenv('S3_SECRET_ACCESS_KEY'),
  REGION getenv('S3_REGION'),
  ENDPOINT getenv('S3_ENDPOINT'),
  URL_STYLE CASE WHEN (getenv('S3_PATH_STYLE'))::BOOLEAN THEN 'path' ELSE 'vhost' END,
  USE_SSL (getenv('S3_USE_SSL'))::BOOLEAN
);
ATTACH 'ducklake:postgres:' AS lake (
  DATA_PATH getenv('DATA_PATH'),
  META_SECRET 'catalog_secret',
  METADATA_SCHEMA getenv('METADATA_SCHEMA'),
  DATA_INLINING_ROW_LIMIT 0
);`

func latestInventoryObservation(
	c *controller.Context,
	desired *desiredLake,
) (operationObservation, error) {
	return latestOperationObservation(c, operationInventory, inventoryRevision(desired), &inventoryReport{})
}

func latestOperationObservation(
	c *controller.Context,
	operation, revision string,
	reportTarget any,
) (operationObservation, error) {
	jobs := &batchv1.JobList{}
	if err := c.List(jobs,
		client.InNamespace(c.Namespace()),
		client.Limit(4),
		client.MatchingLabels{
			operationLabelInstance: c.Name(),
			operationLabelType:     operation,
			operationLabelRevision: revision,
		},
	); err != nil {
		return operationObservation{}, err
	}
	sort.SliceStable(jobs.Items, func(i, j int) bool {
		return jobs.Items[i].CreationTimestamp.After(jobs.Items[j].CreationTimestamp.Time)
	})
	for i := range jobs.Items {
		job := &jobs.Items[i]
		failed := jobFailed(job)
		if !failed && !jobComplete(job) {
			continue
		}
		observation := operationObservation{JobName: job.Name}
		for _, condition := range job.Status.Conditions {
			if condition.Status == corev1.ConditionTrue &&
				(condition.Type == batchv1.JobComplete || condition.Type == batchv1.JobFailed) {
				observation.FinishedAt = condition.LastTransitionTime.Time
			}
		}
		if failed {
			observation.Failed = true
			observation.Failure = jobFailureMessage(job)
			return observation, nil
		}
		pods := &corev1.PodList{}
		if err := c.List(pods,
			client.InNamespace(c.Namespace()),
			client.Limit(4),
			client.MatchingLabels{"job-name": job.Name},
		); err != nil {
			return operationObservation{}, err
		}
		for pi := range pods.Items {
			report := pods.Items[pi].Status.ContainerStatuses
			for _, status := range report {
				if status.State.Terminated == nil {
					continue
				}
				message := strings.TrimSpace(status.State.Terminated.Message)
				if message == "" {
					continue
				}
				if err := decodeOperationReport(message, reportTarget); err == nil {
					observation.Report = reportTarget
					return observation, nil
				}
			}
		}
		observation.Failed = true
		observation.Failure = "completed Job did not publish an operation report"
		return observation, nil
	}
	return operationObservation{}, nil
}

func decodeOperationReport(raw string, out any) error {
	if err := json.Unmarshal([]byte(raw), out); err == nil {
		return nil
	}
	start := strings.Index(raw, "{")
	end := strings.LastIndex(raw, "}")
	if start >= 0 && end > start {
		return json.Unmarshal([]byte(raw[start:end+1]), out)
	}
	return fmt.Errorf("operation report is not JSON")
}

func inventoryStatusDetails(
	c *controller.Context,
	desired *desiredLake,
) (map[string]string, error) {
	observation, err := latestInventoryObservation(c, desired)
	if err != nil {
		return nil, err
	}
	details := map[string]string{
		"inventoryState":     "unknown",
		"inventoryFreshness": "unknown",
		"inventoryMaxAgeSeconds": strconv.FormatInt(int64(inventoryMaxAge(
			desired.parameters.Operations.Inventory.MaxAgeSeconds)/time.Second), 10),
	}
	if observation.JobName != "" {
		details["inventoryJob"] = observation.JobName
	}
	if observation.Failed {
		details["inventoryState"] = "failed"
		details["inventoryFailure"] = observation.Failure
		observeInventoryFreshness(c, false)
		return details, nil
	}
	report, ok := observation.Report.(*inventoryReport)
	if !ok || report == nil {
		observeInventoryFreshness(c, false)
		return details, nil
	}
	observedAt, err := time.Parse(time.RFC3339, report.ObservedAt)
	if err != nil {
		return nil, fmt.Errorf("parse inventory observation time %q: %w", report.ObservedAt, err)
	}
	details["inventoryState"] = "available"
	details["inventoryFreshness"] = "fresh"
	if time.Since(observedAt) > inventoryMaxAge(
		desired.parameters.Operations.Inventory.MaxAgeSeconds) {
		details["inventoryFreshness"] = "stale"
	}
	details["inventoryObservedAt"] = observedAt.UTC().Format(time.RFC3339)
	details["inventoryTables"] = strconv.FormatInt(report.Tables, 10)
	details["inventorySnapshots"] = strconv.FormatInt(report.Snapshots, 10)
	details["inventoryDataFiles"] = strconv.FormatInt(report.DataFiles, 10)
	details["inventoryDeleteFiles"] = strconv.FormatInt(report.DeleteFiles, 10)
	details["inventoryDataBytes"] = strconv.FormatInt(report.DataBytes, 10)
	details["inventoryDeleteBytes"] = strconv.FormatInt(report.DeleteBytes, 10)
	details["inventoryLastWrite"] = report.LastWrite
	details["catalogReachable"] = reachableString(report.CatalogReachable)
	details["storageReachable"] = reachableString(report.StorageReachable)
	details["healthObservedAt"] = report.ObservedAt
	observeInventory(c, report, details["inventoryFreshness"])
	return details, nil
}

func reachableString(reachable bool) string {
	if reachable {
		return "verified"
	}
	return "unverified"
}

func jobComplete(job *batchv1.Job) bool {
	for _, condition := range job.Status.Conditions {
		if condition.Type == batchv1.JobComplete && condition.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

func jobFailed(job *batchv1.Job) bool {
	for _, condition := range job.Status.Conditions {
		if condition.Type == batchv1.JobFailed && condition.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

func jobFailureMessage(job *batchv1.Job) string {
	for _, condition := range job.Status.Conditions {
		if condition.Type == batchv1.JobFailed && condition.Status == corev1.ConditionTrue {
			if condition.Message != "" {
				return condition.Message
			}
			return "operation Job failed"
		}
	}
	return "operation Job failed"
}
