package provider

import (
	"encoding/json"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation/field"

	cnpgv1 "github.com/cloudnative-pg/cloudnative-pg/api/v1"
	"github.com/openeverest/openeverest/v2/provider-runtime/controller"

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

// ValidateReferences proves the catalog and S3 storage can be resolved before
// the controller creates any CNPG or Job resources.
func (p *Provider) ValidateReferences(c *controller.Context) (field.ErrorList, error) {
	desired, err := resolveDesired(c)
	if err != nil {
		return field.ErrorList{
			field.Invalid(field.NewPath("spec", "parameters"), nil, err.Error()),
		}, nil
	}
	cluster := &cnpgv1.Cluster{}
	if err := c.Get(cluster, desired.cluster); err != nil {
		return field.ErrorList{
			field.NotFound(field.NewPath("spec", "parameters", "catalog"), desired.cluster),
		}, nil
	}
	return nil, nil
}
