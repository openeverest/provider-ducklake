// Package definition contains shared types used across the provider definition.
//
// +k8s:openapi-gen=true
package definition

// Parameters configures one durable DuckLake lakehouse.
type Parameters struct {
	// Catalog identifies the PostgreSQL cluster that stores DuckLake metadata.
	Catalog CatalogReference `json:"catalog"`

	// Storage identifies the BackupStorage that stores DuckLake Parquet files.
	Storage StorageReference `json:"storage"`

	// MetadataSchema optionally overrides the generated PostgreSQL schema used
	// for this lakehouse. It cannot be changed after creation.
	// +optional
	MetadataSchema string `json:"metadataSchema,omitempty"`

	// Prefix overrides the path below the storage location. When omitted, the
	// provider uses the Instance name.
	// +optional
	Prefix string `json:"prefix,omitempty"`

	// RetainData makes cleanup retain the CNPG catalog database and role.
	// Object data is always retained in this first version.
	// +optional
	RetainData bool `json:"retainData,omitempty"`
}

// CatalogReference identifies a CloudNativePG catalog cluster.
type CatalogReference struct {
	// InstanceRef is the OpenEverest PostgreSQL Instance name. It maps to the
	// CNPG Cluster of the same name by convention.
	// +optional
	InstanceRef string `json:"instanceRef,omitempty"`

	// Cluster names an existing CNPG Cluster explicitly.
	// +optional
	Cluster string `json:"cluster,omitempty"`

	// Database overrides the generated PostgreSQL database name.
	// +optional
	Database string `json:"database,omitempty"`

	// Role overrides the generated PostgreSQL login role.
	// +optional
	Role string `json:"role,omitempty"`
}

// StorageReference identifies an existing S3-compatible BackupStorage.
type StorageReference struct {
	// Name is the BackupStorage in the Instance namespace.
	Name string `json:"name"`

	// Backend identifies the concrete S3-compatible implementation when the
	// BackupStorage class reports implementation=other. It must not contradict
	// a concrete implementation reported by the BackupStorage.
	// +optional
	Backend string `json:"backend,omitempty"`

	// BackendVersion declares the S3 server release when certification is
	// version-gated. MinIO capabilities remain unknown unless this is at least
	// the provider's documented certified minimum.
	// +optional
	BackendVersion string `json:"backendVersion,omitempty"`

	// CredentialClass requests the least-privileged storage credential the
	// provider should publish. Bootstrap is the default and uses the referenced
	// BackupStorage credential. Non-bootstrap classes require a concrete backend
	// with verified scoped-credential support and are otherwise rejected.
	// +optional
	CredentialClass string `json:"credentialClass,omitempty"`

	// CredentialSecretRef names a same-namespace Secret containing explicitly
	// provisioned AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY credentials for
	// the selected non-bootstrap class. Bootstrap always uses the
	// BackupStorage credential.
	// +optional
	CredentialSecretRef string `json:"credentialSecretRef,omitempty"`
}
