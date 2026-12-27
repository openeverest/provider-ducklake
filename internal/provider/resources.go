package provider

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"strings"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	corev1alpha1 "github.com/openeverest/openeverest/api/v2/core/v1alpha1"
	"github.com/openeverest/openeverest/backupstorageclasses/v2"
	"github.com/openeverest/openeverest/provider-runtime/v2/controller"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/openeverest/provider-ducklake/definition"
	"github.com/openeverest/provider-ducklake/internal/common"
	"github.com/openeverest/provider-ducklake/internal/openeverestcompat"
)

type desiredLake struct {
	instanceName          string
	parameters            definition.Parameters
	cluster               string
	database              string
	role                  string
	metadataSchema        string
	prefix                string
	dataPath              string
	image                 string
	ducklakeVersion       string
	storageEndpoint       string
	storageRegion         string
	storageAccessKey      string
	storageSecretKey      string
	storageSecretRef      string
	storageBucket         string
	storageSSL            bool
	storagePathStyle      bool
	storageBackendVersion string
	storageCABundle       []byte
	storageCASecretRef    string
	storageTLSMode        string
	storageBackend        storageCapabilities
	credentialClass       storageCredentialClass
	credentialSource      storageCredentialSource
	credentialRevision    string
}

func resolveDesired(c *controller.Context) (*desiredLake, error) {
	var params definition.Parameters
	if err := c.DecodeParameters(&params); err != nil {
		return nil, fmt.Errorf("decode lakehouse parameters: %w", err)
	}

	var recovery *recoveryManifest
	if c.Instance().Spec.DataSource != nil {
		var err error
		recovery, err = recoveryManifestForInstance(c)
		if err != nil {
			return nil, err
		}
		if params.Storage.Name != recovery.StorageName {
			return nil, fmt.Errorf(
				"recovery requires BackupStorage %q used by the source lakehouse, got %q",
				recovery.StorageName, params.Storage.Name)
		}
		if recovery.StorageBackendVersion != "" &&
			params.Storage.BackendVersion != recovery.StorageBackendVersion {
			return nil, fmt.Errorf(
				"recovery requires storage backend version %q, got %q",
				recovery.StorageBackendVersion, params.Storage.BackendVersion)
		}
		if !sameStorageAttestations(
			recovery.StorageAttestations, params.Storage.Attestations) {
			return nil, fmt.Errorf(
				"recovery requires the source storage backend attestations")
		}
		if params.Catalog.Database != "" &&
			params.Catalog.Database != recovery.Database {
			return nil, fmt.Errorf(
				"recovery requires catalog database %q, got %q",
				recovery.Database, params.Catalog.Database)
		}
		if params.Catalog.Role != "" && params.Catalog.Role != recovery.Role {
			return nil, fmt.Errorf(
				"recovery requires catalog role %q, got %q",
				recovery.Role, params.Catalog.Role)
		}
		if params.MetadataSchema != "" &&
			params.MetadataSchema != recovery.MetadataSchema {
			return nil, fmt.Errorf(
				"recovery requires metadata schema %q, got %q",
				recovery.MetadataSchema, params.MetadataSchema)
		}
		if prefix := strings.Trim(params.Prefix, "/"); prefix != "" &&
			prefix != recovery.ParameterPrefix {
			return nil, fmt.Errorf(
				"recovery requires the source object prefix parameter %q, got %q",
				recovery.ParameterPrefix, prefix)
		}
		params.Catalog = definition.CatalogReference{
			InstanceRef: recoveryCatalogInstanceName(c.Name()),
			Database:    recovery.Database,
			Role:        recovery.Role,
		}
		params.MetadataSchema = recovery.MetadataSchema
		params.Prefix = recovery.Prefix
	}

	cluster := params.Catalog.Cluster
	if cluster == "" {
		cluster = params.Catalog.InstanceRef
	}
	database := params.Catalog.Database
	if database == "" {
		database = postgresName("ducklake", c.Name())
	}
	role := params.Catalog.Role
	if role == "" {
		role = postgresName("ducklake_role", c.Name())
	}
	metadataSchema := params.MetadataSchema
	if metadataSchema == "" {
		metadataSchema = postgresName("ducklake", c.Name())
	}
	prefix := strings.Trim(params.Prefix, "/")
	if prefix == "" {
		prefix = c.Name()
	}

	storage, err := c.BackupStorage(params.Storage.Name)
	if err != nil {
		return nil, err
	}
	s3, credentials, err := openeverestcompat.BackupStorageS3(c, storage)
	if err != nil {
		return nil, fmt.Errorf("decode BackupStorage %q: %w", params.Storage.Name, err)
	}
	if storage.Spec.Location.ObjectStore == nil {
		return nil, fmt.Errorf("BackupStorage %q has no objectStore location", params.Storage.Name)
	}
	endpoint, err := s3.Endpoint()
	if err != nil {
		return nil, fmt.Errorf("parse BackupStorage endpoint: %w", err)
	}
	storagePrefix := strings.Trim(storage.Spec.Location.ObjectStore.Prefix, "/")
	objectPrefix := path.Join(storagePrefix, prefix)
	if recovery != nil {
		objectPrefix = recovery.Prefix
	}
	backend, err := resolveStorageBackend(
		params.Storage.Backend, params.Storage.BackendVersion, s3,
		params.Storage.Attestations)
	if err != nil {
		return nil, fmt.Errorf("validate BackupStorage %q backend: %w", params.Storage.Name, err)
	}
	credentialClass, err := resolveStorageCredentialClass(
		params.Storage.CredentialClass,
		params.Storage.CredentialSecretRef,
		backend,
	)
	if err != nil {
		return nil, fmt.Errorf("validate BackupStorage %q credentials: %w", params.Storage.Name, err)
	}
	credentialSource := storageCredentialSourceBackupStorage
	storageTLS, err := c.BackupStorageTLS(storage, controller.TLSSupport{CustomCA: true})
	if err != nil {
		return nil, fmt.Errorf("validate BackupStorage %q TLS: %w", params.Storage.Name, err)
	}
	storageTLSMode := "system"
	storageCASecretRef := ""
	if len(storageTLS.CA) != 0 {
		storageTLSMode = "custom-ca"
		storageCASecretRef = storageTLS.CASecretKeyRef.Name
	}
	storageAccessKey := credentials.AccessKeyID
	storageSecretKey := credentials.SecretAccessKey
	storageSecretRef := storage.Spec.Authentication.CredentialsSecretRef.Name
	credentialRevision := ""
	if credentialClass != storageCredentialBootstrap {
		scoped := &corev1.Secret{}
		if err := c.Get(scoped, params.Storage.CredentialSecretRef); err != nil {
			return nil, fmt.Errorf(
				"get scoped storage credential Secret %q: %w",
				params.Storage.CredentialSecretRef, err)
		}
		storageAccessKey = string(scoped.Data[storageCredentialAccessKey])
		storageSecretKey = string(scoped.Data[storageCredentialSecretKey])
		if storageAccessKey == "" || storageSecretKey == "" {
			return nil, fmt.Errorf(
				"scoped storage credential Secret %q must contain %q and %q",
				params.Storage.CredentialSecretRef,
				storageCredentialAccessKey,
				storageCredentialSecretKey)
		}
		credentialSource = storageCredentialSourceReferencedSecret
		storageSecretRef = params.Storage.CredentialSecretRef
		credentialRevision = scoped.ResourceVersion
	} else {
		bootstrap := &corev1.Secret{}
		if err := c.Get(bootstrap, storageSecretRef); err != nil {
			return nil, fmt.Errorf(
				"get BackupStorage credential Secret %q: %w", storageSecretRef, err)
		}
		credentialRevision = bootstrap.ResourceVersion
	}

	component := c.Instance().Spec.Components[common.ComponentLakehouse]
	image := component.Image
	if image == "" {
		spec, err := c.ProviderSpec()
		if err != nil {
			return nil, err
		}
		if component.Version != "" {
			image = controller.GetImageForVersion(
				spec, common.ComponentLakehouse, component.Version)
		}
		if image == "" {
			image = controller.GetDefaultImageForComponent(
				spec, common.ComponentLakehouse)
		}
	}
	if image == "" {
		return nil, fmt.Errorf("no DuckDB image is configured for component %q", common.ComponentLakehouse)
	}
	if recovery != nil && component.Version != recovery.ComponentVersion {
		return nil, fmt.Errorf(
			"recovery requires DuckLake component version %q, got %q",
			recovery.ComponentVersion, component.Version)
	}
	if recovery != nil && image != recovery.ComponentImage {
		return nil, fmt.Errorf(
			"recovery requires DuckDB image %q, got %q",
			recovery.ComponentImage, image)
	}

	return &desiredLake{
		instanceName:          c.Name(),
		parameters:            params,
		cluster:               cluster,
		database:              database,
		role:                  role,
		metadataSchema:        metadataSchema,
		prefix:                objectPrefix,
		dataPath:              fmt.Sprintf("s3://%s/%s/", storage.Spec.Location.ObjectStore.Bucket, objectPrefix),
		image:                 image,
		ducklakeVersion:       component.Version,
		storageEndpoint:       duckdbEndpoint(endpoint),
		storageRegion:         s3.Region,
		storageAccessKey:      storageAccessKey,
		storageSecretKey:      storageSecretKey,
		storageSecretRef:      storageSecretRef,
		storageBucket:         storage.Spec.Location.ObjectStore.Bucket,
		storageSSL:            endpoint.Secure,
		storagePathStyle:      s3.ForcePathStyle,
		storageBackendVersion: params.Storage.BackendVersion,
		storageCABundle:       storageTLS.CA,
		storageCASecretRef:    storageCASecretRef,
		storageTLSMode:        storageTLSMode,
		storageBackend:        backend,
		credentialClass:       credentialClass,
		credentialSource:      credentialSource,
		credentialRevision:    credentialRevision,
	}, nil
}

func duckdbEndpoint(endpoint backupstorageclasses.Endpoint) string {
	if endpoint.Secure && endpoint.Port == 443 ||
		!endpoint.Secure && endpoint.Port == 80 {
		return endpoint.Host
	}
	return endpoint.HostPort()
}

func resolveDesiredForInstance(
	c *controller.Context,
	instance *corev1alpha1.Instance,
) (*desiredLake, error) {
	return resolveDesired(controller.NewContext(
		c.Context(), c.Client(), instance, common.ProviderName))
}

func ensureCatalogResources(c *controller.Context, desired *desiredLake) error {
	passwordSecret := rolePasswordSecretName(c.Name())
	secret := &corev1.Secret{}
	if err := c.Get(secret, passwordSecret); err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get role password secret: %w", err)
		}
		password, err := randomPassword()
		if err != nil {
			return err
		}
		secret = &corev1.Secret{
			ObjectMeta: c.ObjectMeta(passwordSecret),
			Type:       corev1.SecretTypeBasicAuth,
			Data: map[string][]byte{
				corev1.BasicAuthUsernameKey: []byte(desired.role),
				corev1.BasicAuthPasswordKey: []byte(password),
			},
		}
		if err := c.Apply(secret); err != nil {
			return fmt.Errorf("apply role password secret: %w", err)
		}
	}

	if err := applyCatalogSecretAccess(c, desired, passwordSecret); err != nil {
		return err
	}

	role := &cnpgv1.DatabaseRole{
		ObjectMeta: c.ObjectMeta(roleResourceName(c.Name())),
		Spec: cnpgv1.DatabaseRoleSpec{
			RoleConfiguration: cnpgv1.RoleConfiguration{
				Name:  desired.role,
				Login: true,
				PasswordSecret: &cnpgv1.LocalObjectReference{
					Name: passwordSecret,
				},
			},
			ClusterRef:    corev1.LocalObjectReference{Name: desired.cluster},
			ReclaimPolicy: reclaimRole(desired.parameters.RetainData),
		},
	}
	if err := c.Apply(role); err != nil {
		return fmt.Errorf("apply catalog role: %w", err)
	}

	database := &cnpgv1.Database{
		ObjectMeta: c.ObjectMeta(databaseResourceName(c.Name())),
		Spec: cnpgv1.DatabaseSpec{
			ClusterRef:    corev1.LocalObjectReference{Name: desired.cluster},
			Name:          desired.database,
			Owner:         desired.role,
			ReclaimPolicy: reclaimDatabase(desired.parameters.RetainData),
		},
	}
	if err := c.Apply(database); err != nil {
		return fmt.Errorf("apply catalog database: %w", err)
	}
	return nil
}

func applyCatalogSecretAccess(
	c *controller.Context,
	desired *desiredLake,
	secretName string,
) error {
	cluster := &cnpgv1.Cluster{}
	if err := c.Get(cluster, desired.cluster); err != nil {
		return fmt.Errorf("get catalog cluster %q: %w", desired.cluster, err)
	}

	name := catalogSecretAccessName(c.Name())
	role := &rbacv1.Role{
		ObjectMeta: c.ObjectMeta(name),
		Rules: []rbacv1.PolicyRule{{
			APIGroups:     []string{""},
			Resources:     []string{"secrets"},
			ResourceNames: []string{secretName},
			Verbs:         []string{"get", "watch"},
		}},
	}
	if err := c.Apply(role); err != nil {
		return fmt.Errorf("apply catalog role password access: %w", err)
	}

	binding := &rbacv1.RoleBinding{
		ObjectMeta: c.ObjectMeta(name),
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     "Role",
			Name:     name,
		},
		Subjects: []rbacv1.Subject{{
			Kind:      "ServiceAccount",
			Name:      cluster.GetServiceAccountName(),
			Namespace: c.Namespace(),
		}},
	}
	if err := c.Apply(binding); err != nil {
		return fmt.Errorf("apply catalog role password binding: %w", err)
	}
	return nil
}

func catalogResourcesReady(c *controller.Context, desired *desiredLake) (bool, bool, error) {
	role := &cnpgv1.DatabaseRole{}
	if err := c.Get(role, roleResourceName(c.Name())); err != nil {
		if apierrors.IsNotFound(err) {
			return false, false, nil
		}
		return false, false, fmt.Errorf("get catalog role: %w", err)
	}
	database := &cnpgv1.Database{}
	if err := c.Get(database, databaseResourceName(c.Name())); err != nil {
		if apierrors.IsNotFound(err) {
			return false, false, nil
		}
		return false, false, fmt.Errorf("get catalog database: %w", err)
	}
	_ = desired
	return ptrTrue(role.Status.Applied), ptrTrue(database.Status.Applied), nil
}

func applyRuntimeSecret(c *controller.Context, desired *desiredLake) error {
	passwordSecret := &corev1.Secret{}
	if err := c.Get(passwordSecret, rolePasswordSecretName(c.Name())); err != nil {
		return fmt.Errorf("get role password secret: %w", err)
	}
	password := string(passwordSecret.Data[corev1.BasicAuthPasswordKey])
	if password == "" {
		return fmt.Errorf("role password secret is missing %q", corev1.BasicAuthPasswordKey)
	}

	attachSpec := fmt.Sprintf(
		"ATTACH 'ducklake:postgres:' AS lake (DATA_PATH %s, META_SECRET 'catalog_secret', METADATA_SCHEMA '%s', DATA_INLINING_ROW_LIMIT 0)",
		sqlStringLiteral(desired.dataPath),
		desired.metadataSchema,
	)
	startupSQL := buildStartupSQL(desired, attachSpec)
	data := map[string][]byte{
		"contractVersion":        []byte(connectionContractVersion),
		"targetType":             []byte(connectionType),
		"capabilities":           []byte(storageCredentialCapabilities(desired.credentialClass)),
		"revision":               []byte(connectionRevision(desired, passwordSecret.ResourceVersion)),
		"startupSQL":             []byte(startupSQL),
		"initializationRevision": []byte(initializationRevision(desired)),
		"attachSpec":             []byte(attachSpec),
		"catalogHost":            []byte(catalogHost(desired.cluster, c.Namespace())),
		"catalogPort":            []byte("5432"),
		"catalogDatabase":        []byte(desired.database),
		"catalogUsername":        []byte(desired.role),
		"catalogPassword":        []byte(password),
		"metadataSchema":         []byte(desired.metadataSchema),
		"dataPath":               []byte(desired.dataPath),
		"storageEndpoint":        []byte(desired.storageEndpoint),
		"storageRegion":          []byte(desired.storageRegion),
		"storageBucket":          []byte(desired.storageBucket),
		"storagePrefix":          []byte(desired.prefix),
		"storageAccessKeyId":     []byte(desired.storageAccessKey),
		"storageSecretAccess":    []byte(desired.storageSecretKey),
		"storageUseSSL":          []byte(fmt.Sprint(desired.storageSSL)),
		"storagePathStyle":       []byte(fmt.Sprint(desired.storagePathStyle)),
		"storageBackend":         []byte(desired.storageBackend.Name),
		"storageBackendVersion":  []byte(desired.storageBackendVersion),
		"storageBasicOperations": []byte(desired.storageBackend.BasicOperations.String()),
		"storageTLSPathStyle":    []byte(desired.storageBackend.TLSPathStyle.String()),
		"storagePrefixIsolation": []byte(desired.storageBackend.PrefixIsolation.String()),
		"storageConcurrentIO":    []byte(desired.storageBackend.ConcurrentIO.String()),
		"storageVersioning":      []byte(desired.storageBackend.Versioning.String()),
		"storageDeleteMarkers":   []byte(desired.storageBackend.DeleteMarkers.String()),
		"storageScopedCredentials": []byte(
			desired.storageBackend.ScopedCredentials.String()),
		"storageLifecycleRules":   []byte(desired.storageBackend.LifecycleRules.String()),
		"storageCredentialClass":  []byte(desired.credentialClass),
		"storageCredentialSource": []byte(desired.credentialSource),
		"storageTLSMode":          []byte(desired.storageTLSMode),
		"storageRecovery":         []byte(desired.storageBackend.Recovery.String()),
		"duckdbVersion":           []byte(desired.ducklakeVersion),
	}
	if len(desired.storageCABundle) != 0 {
		data["storageCABundle"] = desired.storageCABundle
	}
	if attestations := desired.parameters.Storage.Attestations; attestations != nil {
		data["storageAttestationVersioning"] = []byte(fmt.Sprint(attestations.Versioning))
		data["storageAttestationDeleteMarkers"] = []byte(fmt.Sprint(attestations.DeleteMarkers))
		data["storageAttestationRecovery"] = []byte(fmt.Sprint(attestations.Recovery))
		data["storageAttestationLifecycleRulesSafe"] = []byte(fmt.Sprint(attestations.LifecycleRulesSafe))
	}

	secret := &corev1.Secret{
		ObjectMeta: c.ObjectMeta(runtimeSecretName(c.Name())),
		Type:       corev1.SecretTypeOpaque,
		Data:       data,
	}
	if err := c.Apply(secret); err != nil {
		return fmt.Errorf("apply DuckLake runtime secret: %w", err)
	}
	return nil
}

func buildStartupSQL(desired *desiredLake, attachSpec string) string {
	secretVariable := func(variable, key string) string {
		return fmt.Sprintf(
			"SET VARIABLE %s = (SELECT trim(content) FROM read_text('/var/run/plugin-duckdb/connection/%s'));",
			variable, key)
	}
	secretValue := func(variable string) string {
		return fmt.Sprintf("getvariable('%s')", variable)
	}
	caSQL := ""
	if len(desired.storageCABundle) != 0 {
		caSQL = `SET ca_cert_file = '/var/run/plugin-duckdb/connection/storageCABundle';
SET enable_server_cert_verification = true;
`
	}
	return fmt.Sprintf(`LOAD httpfs;
LOAD postgres;
LOAD ducklake;
%s
%s
%s
%s
%s
%s
%s
%s
%s
%s
%s
%s
CREATE SECRET catalog_secret (
  TYPE postgres,
  HOST %s,
  PORT (%s)::INTEGER,
  DATABASE %s,
  USER %s,
  PASSWORD %s
);
CREATE SECRET storage_secret (
  TYPE s3,
  KEY_ID %s,
  SECRET %s,
  REGION %s,
  ENDPOINT %s,
  URL_STYLE CASE WHEN (%s)::BOOLEAN THEN 'path' ELSE 'vhost' END,
  USE_SSL (%s)::BOOLEAN
);
%s;`,
		secretVariable("catalog_host", "catalogHost"),
		secretVariable("catalog_port", "catalogPort"),
		secretVariable("catalog_database", "catalogDatabase"),
		secretVariable("catalog_username", "catalogUsername"),
		secretVariable("catalog_password", "catalogPassword"),
		secretVariable("storage_access_key_id", "storageAccessKeyId"),
		secretVariable("storage_secret_access", "storageSecretAccess"),
		secretVariable("storage_region", "storageRegion"),
		secretVariable("storage_endpoint", "storageEndpoint"),
		secretVariable("storage_path_style", "storagePathStyle"),
		secretVariable("storage_use_ssl", "storageUseSSL"),
		caSQL,
		secretValue("catalog_host"),
		secretValue("catalog_port"),
		secretValue("catalog_database"),
		secretValue("catalog_username"),
		secretValue("catalog_password"),
		secretValue("storage_access_key_id"),
		secretValue("storage_secret_access"),
		secretValue("storage_region"),
		secretValue("storage_endpoint"),
		secretValue("storage_path_style"),
		secretValue("storage_use_ssl"),
		attachSpec,
	)
}

func applyInitializationJob(c *controller.Context, desired *desiredLake) error {
	secretName := runtimeSecretName(c.Name())
	backoff := int32(3)
	revision := initializationRevision(desired)
	labels := operationLabels(c.Name(), operationInventory, inventoryRevision(desired))
	job := &batchv1.Job{
		ObjectMeta: c.ObjectMeta(initializationJobName(c.Name(), desired)),
		Spec: batchv1.JobSpec{
			BackoffLimit: &backoff,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels},
				Spec: corev1.PodSpec{
					RestartPolicy: corev1.RestartPolicyNever,
					Containers: []corev1.Container{{
						Name:    "initialize",
						Image:   desired.image,
						Command: []string{"/bin/sh"},
						Args: []string{
							"-ec",
							operationRunnerScript,
							"duckdb-initialize",
							initializationSQLFor(desired),
						},
						TerminationMessagePolicy: corev1.TerminationMessageReadFile,
						Env: envFromSecret(secretName,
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
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("100m"),
								corev1.ResourceMemory: resource.MustParse("128Mi"),
							},
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("1"),
								corev1.ResourceMemory: resource.MustParse("1Gi"),
							},
						},
					}},
				},
			},
		},
	}
	addStorageCABundleToPod(
		&job.Spec.Template.Spec, secretName, desired.storageCABundle)
	secureOperationPod(&job.Spec.Template.Spec)
	job.Labels = labels
	job.Labels["ducklake.openeverest.io/initialization"] = "true"
	job.Labels["ducklake.openeverest.io/initialization-revision"] = revision
	if err := c.Apply(job); err != nil {
		return fmt.Errorf("apply initialization job: %w", err)
	}
	return nil
}

const initializationSQL = operationAttachSQL + initializationInventorySQL

func initializationSQLFor(desired *desiredLake) string {
	return operationAttachSQLFor(desired) + initializationInventorySQL
}

const initializationInventorySQL = `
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
  strftime(max(snapshot_time) AT TIME ZONE 'UTC', '%Y-%m-%dT%H:%M:%SZ') AS last_write
FROM ducklake_snapshots('lake');
CREATE TEMP TABLE operation_storage_probe AS
SELECT file FROM glob(getenv('DATA_PATH') || '**/*.parquet') LIMIT 1;
SELECT to_json(struct_pack(
  kind := 'inventory',
  observedAt := strftime(now() AT TIME ZONE 'UTC', '%Y-%m-%dT%H:%M:%SZ'),
  tables := (SELECT tables FROM operation_table_inventory),
  snapshots := (SELECT snapshots FROM operation_snapshot_inventory),
  dataFiles := (SELECT data_files FROM operation_table_inventory),
  deleteFiles := (SELECT delete_files FROM operation_table_inventory),
  dataBytes := (SELECT data_bytes FROM operation_table_inventory),
  deleteBytes := (SELECT delete_bytes FROM operation_table_inventory),
  lastWrite := (SELECT last_write FROM operation_snapshot_inventory),
  catalogReachable := true,
  storageReachable := true
))::VARCHAR;`

func connectionDetails(c *controller.Context) (controller.ConnectionDetails, error) {
	secret := &corev1.Secret{}
	if err := c.Get(secret, runtimeSecretName(c.Name())); err != nil {
		return controller.ConnectionDetails{}, err
	}
	data := func(key string) string { return string(secret.Data[key]) }
	extra := make(map[string]string, len(requiredConnectionContractKeys)+len(optionalConnectionContractKeys))
	for _, key := range requiredConnectionContractKeys {
		value, ok := secret.Data[key]
		if !ok {
			return controller.ConnectionDetails{}, fmt.Errorf(
				"DuckLake connection Secret %q is missing contract key %q", secret.Name, key)
		}
		extra[key] = string(value)
	}
	for _, key := range optionalConnectionContractKeys {
		if value, ok := secret.Data[key]; ok {
			extra[key] = string(value)
		}
	}
	if actual := data("contractVersion"); actual != connectionContractVersion {
		return controller.ConnectionDetails{}, fmt.Errorf(
			"DuckLake connection contract %q is unsupported; expected %q",
			actual, connectionContractVersion)
	}
	return controller.ConnectionDetails{
		Type:                 connectionType,
		Host:                 data("catalogHost"),
		Port:                 data("catalogPort"),
		Username:             data("catalogUsername"),
		Password:             data("catalogPassword"),
		URI:                  data("attachSpec"),
		AdditionalProperties: extra,
	}, nil
}

func sqlStringLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func envFromSecret(secret string, entries ...string) []corev1.EnvVar {
	result := make([]corev1.EnvVar, 0, len(entries))
	for _, entry := range entries {
		name, key, _ := strings.Cut(entry, ":")
		result = append(result, corev1.EnvVar{
			Name: name,
			ValueFrom: &corev1.EnvVarSource{
				SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: secret},
					Key:                  key,
				},
			},
		})
	}
	return result
}

func randomPassword() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate role password: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func ptrTrue(value *bool) bool {
	return value != nil && *value
}

func reclaimRole(retain bool) cnpgv1.DatabaseRoleReclaimPolicy {
	if retain {
		return cnpgv1.DatabaseRoleReclaimRetain
	}
	return cnpgv1.DatabaseRoleReclaimDelete
}

func reclaimDatabase(retain bool) cnpgv1.DatabaseReclaimPolicy {
	if retain {
		return cnpgv1.DatabaseReclaimRetain
	}
	return cnpgv1.DatabaseReclaimDelete
}

func roleResourceName(name string) string { return name + "-catalog-role" }
func catalogSecretAccessName(name string) string {
	return boundedName(name, "-catalog-secret")
}
func databaseResourceName(name string) string   { return name + "-catalog" }
func rolePasswordSecretName(name string) string { return name + "-catalog-password" }
func runtimeSecretName(name string) string      { return name + "-ducklake-runtime" }
func initializationJobName(name string, desired *desiredLake) string {
	suffix := "-init-" + initializationRevision(desired)
	maxBaseLength := 63 - len(suffix)
	if len(name) > maxBaseLength {
		name = strings.TrimRight(name[:maxBaseLength], "-")
	}
	return name + suffix
}

func initializationRevision(desired *desiredLake) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		desired.image,
		desired.ducklakeVersion,
		desired.cluster,
		desired.database,
		desired.role,
		desired.metadataSchema,
		desired.dataPath,
		desired.storageEndpoint,
		desired.storageRegion,
		fmt.Sprint(desired.storageSSL),
		fmt.Sprint(desired.storagePathStyle),
		desired.storageBackendVersion,
		string(desired.storageCABundle),
		initializationSQL,
		operationRunnerScript,
		connectionContractVersion,
	}, "\x00")))
	return hex.EncodeToString(sum[:6])
}

func connectionRevision(desired *desiredLake, catalogCredentialRevision string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		initializationRevision(desired),
		desired.storageSecretRef,
		desired.credentialRevision,
		catalogCredentialRevision,
	}, "\x00")))
	return hex.EncodeToString(sum[:6])
}

func catalogHost(cluster, namespace string) string {
	return fmt.Sprintf("%s-rw.%s.svc", cluster, namespace)
}

func postgresName(prefix, value string) string {
	name := prefix + "_" + strings.NewReplacer("-", "_", ".", "_").Replace(strings.ToLower(value))
	if len(name) <= 63 {
		return name
	}
	sum := sha256.Sum256([]byte(value))
	return fmt.Sprintf("%s_%x", name[:54], sum[:4])
}

func boundedName(base, suffix string) string {
	maxBaseLength := 63 - len(suffix)
	if len(base) <= maxBaseLength {
		return base + suffix
	}
	sum := sha256.Sum256([]byte(base))
	trimmed := strings.TrimRight(base[:maxBaseLength-9], "-")
	return fmt.Sprintf("%s-%x%s", trimmed, sum[:4], suffix)
}
