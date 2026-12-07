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

	// BackendVersion declares the exact S3 server release certified by this
	// provider. Arbitrary future MinIO releases are not certified implicitly.
	// +optional
	BackendVersion string `json:"backendVersion,omitempty"`

	// Attestations records operator-owned facts about the configured bucket.
	// The provider persists and publishes these statements but cannot audit the
	// underlying control plane that supplied them.
	// +optional
	Attestations *StorageBackendAttestations `json:"attestations,omitempty"`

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

// StorageBackendAttestations records independently verified backend settings.
type StorageBackendAttestations struct {
	// Versioning attests that object versioning is enabled for the bucket.
	// +optional
	Versioning bool `json:"versioning,omitempty"`

	// DeleteMarkers attests that normal deletes produce S3 delete markers and
	// that removing the marker exposes the latest retained version.
	// +optional
	DeleteMarkers bool `json:"deleteMarkers,omitempty"`

	// Recovery attests that every object referenced by the catalog recovery
	// window is retained under the provider's unchanged prefix policy.
	// +optional
	Recovery bool `json:"recovery,omitempty"`

	// LifecycleRulesSafe attests that external lifecycle, transition, and
	// expiration rules cannot remove or hide retained recovery objects.
	// +optional
	LifecycleRulesSafe bool `json:"lifecycleRulesSafe,omitempty"`
}
