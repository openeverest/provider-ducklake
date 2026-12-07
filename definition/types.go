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
	// Object data is retained unless recovery-safe maintenance is explicitly
	// enabled.
	// +optional
	RetainData bool `json:"retainData,omitempty"`

	// Operations controls bounded inventory collection and opt-in maintenance.
	// These operations run in dedicated Jobs and are never executed in the
	// provider reconciliation process.
	// +optional
	Operations Operations `json:"operations,omitempty"`
}

// Operations configures asynchronous lakehouse observation and maintenance.
type Operations struct {
	// Inventory controls the periodic, metadata-only inventory snapshot.
	// +optional
	Inventory InventorySpec `json:"inventory,omitempty"`

	// Maintenance configures snapshot expiry, compaction, and orphan cleanup.
	// Maintenance is disabled unless Mode is report or destructive.
	// +optional
	Maintenance MaintenanceSpec `json:"maintenance,omitempty"`
}

// InventorySpec configures bounded DuckLake metadata inventory collection.
type InventorySpec struct {
	// Schedule is a Kubernetes CronJob schedule for refreshing inventory.
	// The default is every 30 minutes.
	// +optional
	Schedule string `json:"schedule,omitempty"`

	// MaxAgeSeconds marks inventory stale after this many seconds. The default
	// is 7200 seconds (two hours).
	// +optional
	MaxAgeSeconds int64 `json:"maxAgeSeconds,omitempty"`
}

// MaintenanceSpec configures a separately executed DuckLake maintenance Job.
type MaintenanceSpec struct {
	// Mode is disabled, report, or destructive. Report is dry-run/read-only;
	// destructive is permitted only after a compatible report has succeeded.
	// +optional
	Mode string `json:"mode,omitempty"`

	// Schedule is a Kubernetes CronJob schedule. The default is daily at 03:00.
	// +optional
	Schedule string `json:"schedule,omitempty"`

	// ExpireSnapshots expires catalog snapshots older than RetentionSeconds,
	// bounded by the reported recovery window.
	// +optional
	ExpireSnapshots bool `json:"expireSnapshots,omitempty"`

	// Compact merges adjacent DuckLake data files.
	// +optional
	Compact bool `json:"compact,omitempty"`

	// CleanupOrphans uses DuckLake's old-file cleanup function.
	// +optional
	CleanupOrphans bool `json:"cleanupOrphans,omitempty"`

	// RetentionSeconds is the desired snapshot age floor. The default is 30
	// days. Reported recovery PITR can impose an older effective floor.
	// +optional
	RetentionSeconds int64 `json:"retentionSeconds,omitempty"`

	// OrphanGraceSeconds protects files from cleanup for this long. The
	// default is 7 days. Reported recovery PITR can impose a stricter floor.
	// +optional
	OrphanGraceSeconds int64 `json:"orphanGraceSeconds,omitempty"`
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
