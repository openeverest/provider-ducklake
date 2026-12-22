package provider

import (
	"encoding/json"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation/field"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	backupv1alpha1 "github.com/openeverest/openeverest/v2/api/backup/v1alpha1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/openeverest/provider-ducklake/definition"
)

var postgresIdentifier = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)

// Validate checks cross-field invariants and prevents changing references that
// identify catalog and object state.
func (p *Provider) Validate(in controller.ValidationInput) controller.ValidationResult {
	var errs field.ErrorList
	params := definition.Parameters{}
	if in.Instance.Spec.Parameters == nil || len(in.Instance.Spec.Parameters.Raw) == 0 {
		return controller.ValidationResult{Errors: field.ErrorList{
			field.Required(field.NewPath("spec", "parameters"), "catalog and storage references are required"),
		}}
	}
	if err := json.Unmarshal(in.Instance.Spec.Parameters.Raw, &params); err != nil {
		return controller.ValidationResult{Errors: field.ErrorList{
			field.Invalid(field.NewPath("spec", "parameters"), string(in.Instance.Spec.Parameters.Raw), err.Error()),
		}}
	}

	parametersPath := field.NewPath("spec", "parameters")
	catalogPath := parametersPath.Child("catalog")
	switch {
	case params.Catalog.InstanceRef == "" && params.Catalog.Cluster == "":
		errs = append(errs, field.Required(catalogPath, "instanceRef or cluster is required"))
	case params.Catalog.InstanceRef != "" && params.Catalog.Cluster != "":
		errs = append(errs, field.Invalid(catalogPath, params.Catalog, "set only one of instanceRef or cluster"))
	}
	if params.Storage.Name == "" {
		errs = append(errs, field.Required(parametersPath.Child("storage", "name"), "BackupStorage name is required"))
	}
	if _, ok := storageSupportMatrix[params.Storage.Backend]; params.Storage.Backend != "" && !ok {
		errs = append(errs, field.NotSupported(
			parametersPath.Child("storage", "backend"),
			params.Storage.Backend,
			[]string{
				backendAWS, backendMinIO, backendCeph, backendGCS,
				backendLinode, backendSeaweedFS, backendOther,
			},
		))
	}
	if params.Storage.CredentialClass != "" && !validStorageCredentialClass(storageCredentialClass(params.Storage.CredentialClass)) {
		errs = append(errs, field.NotSupported(
			parametersPath.Child("storage", "credentialClass"),
			params.Storage.CredentialClass,
			[]string{
				string(storageCredentialBootstrap),
				string(storageCredentialReadOnly),
				string(storageCredentialReadWrite),
				string(storageCredentialMaintenance),
			},
		))
	}
	credentialClass := storageCredentialClass(params.Storage.CredentialClass)
	if credentialClass == "" {
		credentialClass = storageCredentialBootstrap
	}
	credentialClassValid := validStorageCredentialClass(credentialClass)
	if credentialClassValid && credentialClass == storageCredentialBootstrap && params.Storage.CredentialSecretRef != "" {
		errs = append(errs, field.Forbidden(
			parametersPath.Child("storage", "credentialSecretRef"),
			"credentialSecretRef requires a non-bootstrap credential class"))
	}
	if credentialClassValid && credentialClass != storageCredentialBootstrap && params.Storage.CredentialSecretRef == "" {
		errs = append(errs, field.Required(
			parametersPath.Child("storage", "credentialSecretRef"),
			"non-bootstrap credential classes require a scoped credential Secret"))
	}
	validatePostgresIdentifier(params.MetadataSchema, catalogPath.Child("metadataSchema"), errsAppend(&errs))
	validatePostgresIdentifier(params.Catalog.Database, catalogPath.Child("database"), errsAppend(&errs))
	validatePostgresIdentifier(params.Catalog.Role, catalogPath.Child("role"), errsAppend(&errs))

	prefix := strings.Trim(params.Prefix, "/")
	if prefix != "" {
		for _, segment := range strings.Split(prefix, "/") {
			if segment == "" || segment == "." || segment == ".." {
				errs = append(errs, field.Invalid(parametersPath.Child("prefix"), params.Prefix,
					"must be a relative object-store path without empty or dot segments"))
				break
			}
		}
	}

	operationsPath := parametersPath.Child("operations")
	if params.Operations.Inventory.MaxAgeSeconds < 0 {
		errs = append(errs, field.Invalid(
			operationsPath.Child("inventory", "maxAgeSeconds"),
			params.Operations.Inventory.MaxAgeSeconds,
			"must be greater than zero",
		))
	}
	validateCronSchedule(params.Operations.Inventory.Schedule,
		operationsPath.Child("inventory", "schedule"), errsAppend(&errs))
	maintenance := params.Operations.Maintenance
	mode := effectiveMaintenanceMode(maintenance.Mode)
	if mode != maintenanceModeDisabled &&
		mode != maintenanceModeReport &&
		mode != maintenanceModeDestructive {
		errs = append(errs, field.NotSupported(
			operationsPath.Child("maintenance", "mode"),
			maintenance.Mode,
			[]string{maintenanceModeDisabled, maintenanceModeReport, maintenanceModeDestructive},
		))
	}
	if mode != maintenanceModeDisabled &&
		!maintenance.ExpireSnapshots &&
		!maintenance.Compact &&
		!maintenance.CleanupOrphans {
		errs = append(errs, field.Invalid(
			operationsPath.Child("maintenance"),
			maintenance,
			"enabled maintenance must select at least one action",
		))
	}
	if maintenance.RetentionSeconds < 0 {
		errs = append(errs, field.Invalid(
			operationsPath.Child("maintenance", "retentionSeconds"),
			maintenance.RetentionSeconds,
			"must be greater than zero",
		))
	}
	if maintenance.OrphanGraceSeconds < 0 {
		errs = append(errs, field.Invalid(
			operationsPath.Child("maintenance", "orphanGraceSeconds"),
			maintenance.OrphanGraceSeconds,
			"must be greater than zero",
		))
	}
	if mode == maintenanceModeDestructive && credentialClass == storageCredentialReadOnly {
		errs = append(errs, field.Forbidden(
			operationsPath.Child("maintenance", "mode"),
			"destructive maintenance cannot use a read-only storage credential",
		))
	}
	validateCronSchedule(maintenance.Schedule,
		operationsPath.Child("maintenance", "schedule"), errsAppend(&errs))

	if in.Old != nil {
		old := definition.Parameters{}
		if in.Old.Spec.Parameters != nil && json.Unmarshal(in.Old.Spec.Parameters.Raw, &old) == nil {
			immutablePath := parametersPath
			if !sameCatalog(old.Catalog, params.Catalog) {
				errs = append(errs, field.Forbidden(catalogPath, "catalog reference is immutable"))
			}
			if old.Storage.Name != params.Storage.Name {
				errs = append(errs, field.Forbidden(immutablePath.Child("storage", "name"), "storage reference is immutable"))
			}
			if old.Storage.Backend != params.Storage.Backend {
				errs = append(errs, field.Forbidden(immutablePath.Child("storage", "backend"), "storage backend is immutable"))
			}
			if old.Storage.BackendVersion != params.Storage.BackendVersion {
				errs = append(errs, field.Forbidden(
					immutablePath.Child("storage", "backendVersion"),
					"storage backend version is immutable"))
			}
			if !sameStorageAttestations(old.Storage.Attestations, params.Storage.Attestations) {
				errs = append(errs, field.Forbidden(
					immutablePath.Child("storage", "attestations"),
					"storage backend attestations are immutable"))
			}
			if old.Storage.CredentialClass != params.Storage.CredentialClass {
				errs = append(errs, field.Forbidden(
					immutablePath.Child("storage", "credentialClass"),
					"storage credential class is immutable"))
			}
			if old.Storage.CredentialSecretRef != params.Storage.CredentialSecretRef {
				errs = append(errs, field.Forbidden(
					immutablePath.Child("storage", "credentialSecretRef"),
					"storage credential Secret is immutable"))
			}
			if old.MetadataSchema != params.MetadataSchema {
				errs = append(errs, field.Forbidden(immutablePath.Child("metadataSchema"), "metadata schema is immutable"))
			}
			if old.Prefix != params.Prefix {
				errs = append(errs, field.Forbidden(immutablePath.Child("prefix"), "data prefix is immutable"))
			}
		}
	}

	return controller.ValidationResult{Errors: errs}
}

func validateCronSchedule(value string, path *field.Path, add func(*field.Error)) {
	if value == "" {
		return
	}
	if len(strings.Fields(value)) != 5 {
		add(field.Invalid(path, value, "must use a five-field Kubernetes cron schedule"))
	}
}

func validatePostgresIdentifier(value string, path *field.Path, add func(*field.Error)) {
	if value == "" {
		return
	}
	if len(value) > 63 || !postgresIdentifier.MatchString(value) {
		add(field.Invalid(path, value, "must be a lowercase PostgreSQL identifier of at most 63 characters"))
	}
}

func errsAppend(errs *field.ErrorList) func(*field.Error) {
	return func(err *field.Error) {
		*errs = append(*errs, err)
	}
}

func sameCatalog(a, b definition.CatalogReference) bool {
	return a == b
}

func sameStorageAttestations(
	a, b *definition.StorageBackendAttestations,
) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// ValidateReferences proves the catalog and S3 storage can be resolved before
// the controller creates any CNPG or Job resources.
func (p *Provider) ValidateReferences(c *controller.Context) (field.ErrorList, error) {
	var params definition.Parameters
	if err := c.DecodeParameters(&params); err != nil {
		return field.ErrorList{
			field.Invalid(field.NewPath("spec", "parameters"), nil, err.Error()),
		}, nil
	}
	p.references.rememberParameters(c, &params, params.Storage.CredentialSecretRef)

	desired, err := resolveDesired(c)
	if err != nil {
		return field.ErrorList{
			field.Invalid(field.NewPath("spec", "parameters"), nil, err.Error()),
		}, nil
	}
	storage, err := c.BackupStorage(params.Storage.Name)
	if err != nil {
		return field.ErrorList{
			field.NotFound(field.NewPath("spec", "parameters", "storage", "name"), params.Storage.Name),
		}, nil
	}
	credentialSecretRef := storage.Spec.Authentication.CredentialsSecretRef.Name
	if params.Storage.CredentialSecretRef != "" {
		credentialSecretRef = params.Storage.CredentialSecretRef
	}
	p.references.rememberParameters(
		c, &params, credentialSecretRef, desired.storageCASecretRef)
	if !storage.DeletionTimestamp.IsZero() {
		return field.ErrorList{
			field.Invalid(field.NewPath("spec", "parameters", "storage", "name"), params.Storage.Name,
				"referenced BackupStorage is deleting"),
		}, nil
	}
	if condition := meta.FindStatusCondition(storage.Status.Conditions, backupv1alpha1.BackupStorageConditionAccepted); condition != nil &&
		condition.Status == metav1.ConditionFalse {
		return field.ErrorList{
			field.Invalid(field.NewPath("spec", "parameters", "storage", "name"), params.Storage.Name,
				"referenced BackupStorage was rejected: "+condition.Message),
		}, nil
	}

	cluster := &cnpgv1.Cluster{}
	if err := c.Get(cluster, desired.cluster); err != nil {
		if apierrors.IsNotFound(err) &&
			c.Instance().Spec.DataSource != nil &&
			desired.cluster == recoveryCatalogInstanceName(c.Name()) {
			return nil, nil
		}
		return field.ErrorList{
			field.NotFound(field.NewPath("spec", "parameters", "catalog"), desired.cluster),
		}, nil
	}
	if !cluster.DeletionTimestamp.IsZero() {
		return field.ErrorList{
			field.Invalid(field.NewPath("spec", "parameters", "catalog"), desired.cluster, "referenced catalog cluster is deleting"),
		}, nil
	}
	if condition := meta.FindStatusCondition(cluster.Status.Conditions, string(cnpgv1.ConditionClusterReady)); condition != nil &&
		condition.Status == metav1.ConditionFalse {
		return field.ErrorList{
			field.Invalid(field.NewPath("spec", "parameters", "catalog"), desired.cluster,
				"referenced catalog cluster is not ready: "+condition.Message),
		}, nil
	}
	if cluster.Status.Phase != "" && cluster.Status.Phase != cnpgv1.PhaseHealthy {
		return field.ErrorList{
			field.Invalid(field.NewPath("spec", "parameters", "catalog"), desired.cluster,
				"referenced catalog cluster is unavailable: "+cluster.Status.Phase),
		}, nil
	}
	return nil, nil
}
