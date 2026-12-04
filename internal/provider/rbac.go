package provider

// Run `make manifests` to regenerate config/rbac/role.yaml from these markers.
// This file contains kubebuilder RBAC markers for controller-gen.
// See: https://book.kubebuilder.io/reference/markers/rbac

// Base RBAC (required by all providers):
// +kubebuilder:rbac:groups=core.openeverest.io,resources=instances,verbs=get;list;watch;update;patch
// +kubebuilder:rbac:groups=core.openeverest.io,resources=instances/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=core.openeverest.io,resources=instances/finalizers,verbs=update
// +kubebuilder:rbac:groups=core.openeverest.io,resources=providers,verbs=get;list;watch
// +kubebuilder:rbac:groups=coordination.k8s.io,resources=leases,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch
// The runtime records validation warnings as events.k8s.io Events.
// +kubebuilder:rbac:groups=events.k8s.io,resources=events,verbs=create;patch
// The runtime writes the connection details returned by Status() into a Secret.
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;create;update;patch;delete

// =============================================================================
// PROVIDER-SPECIFIC RBAC — Add markers for your operator's resources.
// =============================================================================
// Examples:
//
//   - Watch/manage operator CRs:
//   // +kubebuilder:rbac:groups=<operator-api-group>,resources=<operator-resources>,verbs=get;list;watch;create;update;patch;delete
//   // +kubebuilder:rbac:groups=<operator-api-group>,resources=<operator-resources>/status,verbs=get
//   // +kubebuilder:rbac:groups=<operator-api-group>,resources=<operator-resources>/finalizers,verbs=update
//
//   - Access Kubernetes core resources:
//   // +kubebuilder:rbac:groups="",resources=secrets;configmaps,verbs=get;list;watch
//   // +kubebuilder:rbac:groups="",resources=pods,verbs=get;list;watch
//
//   - Access PVCs (if managing storage):
//   // +kubebuilder:rbac:groups="",resources=persistentvolumeclaims,verbs=get;list;watch;create;update;patch;delete

// CNPG catalog database and role resources.
// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=databases;databaseroles,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=postgresql.cnpg.io,resources=databases/status;databaseroles/status;clusters,verbs=get;list;watch

// DuckLake initialization jobs and owned Secrets.
// +kubebuilder:rbac:groups=batch,resources=jobs,verbs=get;list;watch;create;update;patch;delete

// Existing BackupStorage and credentials are read-only provider inputs.
// +kubebuilder:rbac:groups=backup.openeverest.io,resources=backupstorages,verbs=get;list;watch
