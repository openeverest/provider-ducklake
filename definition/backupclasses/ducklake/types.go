// Package ducklake contains the schema-bearing Go types for the
// "ducklake" BackupClass. Each struct here is converted to an OpenAPI
// v3 schema by `provider-sdk generate` and inlined into the generated
// BackupClass manifest.
//
// +k8s:openapi-gen=true
package ducklake

// DucklakeBackupParameters describes the parameters accepted by DuckLake Backup
// CRs. Catalog backup behavior comes from the referenced PostgreSQL Instance.
type DucklakeBackupParameters struct{}

// DucklakeRestoreParameters describes the parameters accepted by DuckLake
// Restore CRs. The source Backup or PITR stream identifies the catalog state.
type DucklakeRestoreParameters struct{}

// DucklakePITRParameters describes DuckLake per-storage PITR parameters. PITR
// is configured on the referenced PostgreSQL Instance, not separately here.
type DucklakePITRParameters struct{}
