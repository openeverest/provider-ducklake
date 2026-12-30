# DuckLake provider for OpenEverest

Pre-alpha provider that materializes one durable DuckLake lakehouse as an
OpenEverest `Instance`.

## Compatibility

| provider-ducklake | OpenEverest contract | DuckDB | Kubernetes |
| --- | --- | --- | --- |
| `0.3.x` | `2.0.0` | `1.5.6` | `1.32` - `1.37` |
| `0.2.x` | `2.0.0-alpha.2` | `1.5.6` | `1.32` - `1.37` |
| `0.1.x` | `2.0.0-alpha.1` | `1.5.6` | `1.32` - `1.37` |

Each chart also names the OpenEverest it is built for, in the
`openeverest.io/contract-version` annotation of its `Chart.yaml`, which
`make generate` writes. A Helm install on an OpenEverest that does not serve
that version fails, and a build applied any other way waits, unready, until
OpenEverest serves it; see [Install](#install).

The provider deliberately owns **lakehouse state**, not query compute:

```text
OpenEverest Instance
  provider-ducklake
  ├── dedicated PostgreSQL database
  ├── dedicated PostgreSQL role
  ├── DuckLake metadata schema
  ├── S3-compatible data prefix
  └── connection/attach contract

query or ETL plugin
  └── DuckDB workers, gateway, jobs, autoscaling, UI
```

## What an Instance provisions

For every lakehouse `Instance`, the provider creates:

- a CloudNativePG `DatabaseRole` with a generated password Secret;
- a dedicated CloudNativePG `Database` owned by that role;
- a DuckLake metadata schema in that database;
- an S3 prefix beneath an existing OpenEverest `BackupStorage`;
- an initialization `Job` using the pinned DuckDB image;
- a standard `Instance` connection Secret with catalog, object-store, and
  canonical `ATTACH` details.

Catalog resources can be retained or deleted through `retainData`. Object data
is retained by default. Destructive snapshot expiry, compaction, and orphan
cleanup are available only through the opt-in asynchronous maintenance
contract below.

Query workers are not created. This keeps a lakehouse valid without active
compute and allows one or many query/ETL plugins to attach independently.

## Requirements

- OpenEverest core.
- CloudNativePG 1.30+ with `Database` and `DatabaseRole` CRDs.
- An S3-compatible `BackupStorage` using AccessKey authentication.
- For MinIO certification, the exact pinned MinIO server release
  `RELEASE.2025-04-22T22-12-26Z`. The conformance image uses the `-cpuv1`
  variant. Other releases are not certified implicitly.
- A PostgreSQL catalog OpenEverest `Instance` with backup enabled when using
  provider-managed recovery. Direct CNPG `catalog.cluster` references support
  normal use but cannot publish or coordinate catalog backups.

## Install

```bash
helm install provider-ducklake \
  ./charts/provider-ducklake \
  --namespace everest-system \
  --create-namespace
```

The provider does not install CNPG; install the selected catalog provider
separately.

- With Helm or Flux, the install fails, before anything is applied, when the
  OpenEverest in the cluster does not serve the OpenEverest the chart is built
  for, and the error names the OpenEverest it needs. Argo CD, and any tool that
  applies pre-rendered manifests, renders the chart without reading the
  cluster, so that check passes there. Whichever tool applies it, a new build
  of the provider that the installed OpenEverest does not support stays alive
  but unready until OpenEverest does, and a Warning Event on the `Provider`
  says why (`kubectl describe provider ducklake`). Under the default
  `RollingUpdate` strategy, the previous build, if any, keeps serving
  meanwhile.
- To install anyway, set `compatibility.acknowledge.coreVersion` to the
  OpenEverest version the cluster runs, which the error also names. The chart
  writes it on the `Provider`, its `BackupClass` and the presets as
  `openeverest.io/compatibility-acknowledged`, and the provider reads it on its
  `Provider` at startup, so it lets a held build start too. It holds on that
  release and on later ones that keep its contract, such as its patch
  releases, and expires with the first OpenEverest release that changes the
  contract, which is checked again.
- The chart sets no annotation for any tool itself: `openeverest.annotations`
  adds annotations to the `Provider`, its `BackupClass` and the presets, such
  as `argocd.argoproj.io/sync-wave: "-1"` to have Argo CD apply them before
  the provider's `Deployment`.

## Usage

```yaml
apiVersion: core.openeverest.io/v1
kind: Instance
metadata:
  name: analytics
spec:
  providerRef:
    name: ducklake
  version: 1.0.0
  topology:
    type: default
  parameters:
    catalog:
      instanceRef: platform-postgres
    storage:
      name: lake-data
    prefix: analytics
  components:
    lakehouse:
      version: 1.5.6
```

`catalog.instanceRef` maps to a CNPG Cluster of the same name by convention.
Use `catalog.cluster` when integrating directly with CloudNativePG. Database,
role, schema, and prefix names can be overridden.

The optional `storage.backend` identifies a concrete backend when a
`BackupStorage` reports the generic S3 implementation `other` (for example,
`seaweedfs`). For named S3 implementations such as `aws` or `minio`, the value
is derived and an explicit value must match.

`storage.credentialClass` selects `bootstrap`, `read-only`, `read-write`, or
`maintenance`. The default is `bootstrap`, which accurately represents the
referenced BackupStorage credential and does not claim narrower privileges.
For a non-bootstrap class, set `storage.credentialSecretRef` to a same-namespace
Secret that has been provisioned with `AWS_ACCESS_KEY_ID` and
`AWS_SECRET_ACCESS_KEY` under the requested least-privilege policy. The
provider watches and publishes those referenced credentials instead of the
BackupStorage administration credential. Non-bootstrap classes are accepted
only when the concrete storage backend has verified scoped-credential support;
unknown or unverified backends fail reconciliation rather than claiming that
their policy is isolated. The provider does not silently infer that a referenced
policy is correct: credential issuance and policy audit remain the responsibility
of the storage control plane. Currently SeaweedFS is the verified backend for
externally provisioned scoped credentials. MinIO is also verified only at the
exact pinned release.

The following `BackupStorage` shape is compatible with the MinIO conformance
contract:

```yaml
spec:
  backupStorageClassRef:
    name: s3
  location:
    objectStore:
      bucket: backups
      prefix: lakes
  parameters:
    region: us-east-1
    endpointURL: https://minio.object-storage.svc:9000
    forcePathStyle: true
    implementation: minio
  authentication:
    mode: AccessKey
    credentialsSecretRef:
      name: minio-bootstrap
  tls:
    ca:
      secretKeyRef:
        name: minio-ca
        key: ca.crt
```

In the DuckLake `Instance`, opt into this certification only for a MinIO
endpoint that is known to run the exact pinned release:

```yaml
parameters:
  storage:
    name: minio-s3
    backendVersion: RELEASE.2025-04-22T22-12-26Z
    attestations:
      versioning: true
      deleteMarkers: true
      recovery: true
      lifecycleRulesSafe: true
```

Without `backendVersion`, MinIO remains `unknown` and scoped credential
classes cannot be selected. A different release, including a newer release,
also remains unknown until its exact version is added to a separately tested
allowlist. The provider cannot remotely identify a server release, so this
declaration must come from the storage control plane that created the endpoint.

`attestations` are persisted, immutable operator statements. Versioning,
delete-marker, recovery, and lifecycle-rule-safety capabilities remain
`unknown` unless the corresponding statement is present and `true`. These are
not independently audited by the provider; the production storage operator must
derive them from reviewed bucket configuration and retention policy. Omitting
them keeps the endpoint usable for unscoped data operations but does not claim
these guarantees.

`spec.tls.insecureSkipVerify` is intentionally unsupported. Custom CA
certificates are copied into the provider connection Secret as
`storageCABundle`; consumers must configure their DuckDB/OpenSSL trust store
from that bundle. The initialization Job does so automatically.

See [examples/](examples/) and the generated contract in
[definition/](definition/).

## Backup and recovery

The shipped `ducklake` BackupClass coordinates the two durable parts of a
lakehouse:

- the provider asks the referenced PostgreSQL `catalog.instanceRef` provider
  to back up the catalog;
- DuckLake Parquet data is not copied or rewritten. It remains at the original
  retained object prefix.

On-demand `Backup` resources therefore represent a catalog snapshot paired with
the matching DuckLake storage identity. Restore is intentionally
**new-Instance seeding**, not an in-place operation: DuckDB consumers are
managed independently, so this provider cannot safely quiesce them.

To recover:

1. Configure backup on the DuckLake Instance with the `ducklake` BackupClass
   and a BackupStorage configured on the referenced catalog Instance.
2. Create a `Backup`, or configure PITR on the same BackupStorage.
3. Create a new DuckLake `Instance` whose `spec.dataSource` references that
   Backup or the source Instance and target time.
4. Keep the source `parameters.storage.name`; the provider restores the catalog
   to a new, provider-owned PostgreSQL Instance and reuses the original
   database, role, metadata schema, retained object prefix, and (when present)
   the certified `storage.backendVersion`.

The Restore does not become successful until the recovered catalog Instance is
ready. The DuckLake initialization Job then verifies that DuckDB can attach the
recovered catalog and retained data before publishing connection details.

The DuckLake Backup keeps a small recovery manifest containing catalog topology,
database identity, DuckLake version, and object prefix. It contains no
credentials. The catalog Backup remains the authoritative physical backup.
Deleting a DuckLake Backup with `deletionPolicy: Retain` leaves that delegated
catalog Backup in place; source catalog Instances must likewise use
`deletionPolicy: Orphan` if their backups must survive source deletion.

For point-in-time recovery, OpenEverest validates the requested date against the
PITR stream reported by the catalog provider. The storage backend used for
DuckLake objects still must be retained and have a verified recovery contract.

## Object storage capabilities

The provider records conservative, explicit capabilities in the connection
contract. `unknown` means the provider has not certified that guarantee and
must not be interpreted as supported. `verified` means a repeatable lifecycle
probe exists in this repository.

| Backend | Basic lifecycle | TLS / path style | Prefix isolation | Concurrent I/O | Versioning / delete markers | Scoped credentials | Lifecycle-rule safety | Recovery |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| AWS S3 | unknown | unknown | unknown | unknown | unknown | unknown | unknown | unknown |
| **MinIO == RELEASE.2025-04-22T22-12-26Z** | verified | verified with custom CA | verified | verified | verified only with operator attestation | verified for externally provisioned Secrets | verified only with operator attestation that rules are safe | verified for retained objects only with operator attestation |
| **Linode Object Storage region `us-ord`** | verified | verified with path style over TLS | unknown | verified | unknown | unknown | unknown | verified for retained objects |
| Ceph | unknown | unknown | unknown | unknown | unknown | unknown | unknown | unknown |
| GCS S3 interoperability | unknown | unknown | unknown | unknown | unknown | unknown | unknown | unknown |
| SeaweedFS | verified | unknown | verified | verified | unknown | verified for externally provisioned Secrets | unknown | verified for retained objects |
| Generic `other` | unknown | unknown | unknown | unknown | unknown | unknown | unknown | unknown |

Only capability-marked operations are promised. The MinIO suite verifies
DuckDB 1.5.6 against the exact MinIO `RELEASE.2025-04-22T22-12-26Z` over HTTPS with
path-style URLs, including two isolated prefixes, parallel readers and
writers, scoped read/write/read-only policies, overwrite versions, delete
markers, marker removal, a restored catalog reading retained Parquet data,
and the absence of provider-created lifecycle rules. It is not AWS S3
certification and does not imply compatibility with another S3 implementation.

MinIO scoped policies are test fixtures, not cloud policy generation. The
provider accepts credentials from an operator-provisioned Secret but does not
create users, buckets, policies, lifecycle rules, or IAM bindings. Production
policy generation for AWS, an identity provider, or another MinIO control
plane must remain in that system's reviewed infrastructure code.

The Linode certification is a manual cloud run that creates a throwaway
bucket and bucket-limited key, writes with DuckDB 1.4.4, migrates the catalog
and extends the same lake with DuckDB 1.5.6, restores the pre-upgrade catalog
into a second PostgreSQL service, and proves old-reader rollback from that
snapshot plus concurrent 1.5.6 reads. It runs over the region endpoint with
path-style TLS. It does **not** certify a prefix-scoped identity: the key is
limited to the test bucket, so per-prefix IAM isolation remains unknown.
Declare `storage.backend: linode` and `storage.backendVersion: us-ord` to
select these capabilities. Other Linode regions remain unknown until separately
certified.

The 1.4.4 → 1.5.6 transition is forward migration, not direct downgrade
compatibility. Catalog version `0.3` is migrated to `1.0` with
`AUTOMATIC_MIGRATION=true`; DuckDB 1.4.4 cannot read the migrated catalog.
Rollback requires a PostgreSQL backup taken before migration, restored into a
new catalog, while all object data referenced by that snapshot remains
retained. The new-version rows written after the snapshot are not visible to
the restored old reader.

Lifecycle certification means only that the provider neither reads nor
manages lifecycle rules, and a trusted operator has attested that bucket rules
cannot invalidate recovery. External
expiration, transition, abort, noncurrent-version, legal-hold, object-lock,
replication, and encryption policies are not certified; rules must not expire
or transition any object referenced by the oldest recoverable catalog.

## Recovery contract

DuckLake recovery joins two independently managed facts:

1. The referenced PostgreSQL `catalog.instanceRef` must report a contiguous
   PITR window through its OpenEverest `status.backup.storages[].pitr` status.
2. Every Parquet object referenced by that catalog window must still exist in
   the configured prefix.

The provider does not expire snapshots or delete object files in reconcile. For
a backend with verified recovery support, the connection Secret reports
`recoveryState=configured` with the oldest and latest catalog restore times,
the selected catalog backup storage, and
`recoveryObjectRetention=provider-retain-all` unless destructive maintenance is
requested. In that case the value is
`provider-recovery-window-protected`. SeaweedFS is verified through its existing
tests. The exact pinned MinIO release is a verified retained-object backend only
when the storage operator persists a recovery attestation; the conformance suite
demonstrates the restore but does not remotely audit arbitrary production
buckets.

`configured` means the provider's retention policy and the catalog's reported
window are compatible. It is not a continuous integrity probe: missing or
corrupt objects are not repaired and invalidate the contract for that restore.
This is catalog PITR plus provider-retained objects, not a promise of arbitrary
object-store rollback. Object versioning and delete-marker support remain
separate capabilities. Buckets with external lifecycle rules, manual deletion,
cross-prefix corruption, or provider cleanup that removes referenced files are
outside this guarantee. A direct `catalog.cluster` reference is also
unsupported for recovery status because the provider cannot observe its
OpenEverest PITR window. Such configurations remain usable but publish an
explicit unsupported recovery contract.

MinIO's tested versioning semantics are explicit: an ordinary `DeleteObject`
creates a current delete marker, the previous data versions remain available
by version ID, and removing the marker exposes the latest retained version.
The provider itself does not request versions, remove delete markers, or
promise object rollback. Object lock, version retention, replication, and
distributed MinIO deployment behavior remain unknown.

Maintenance's effective floor is the earlier of the configured retention age
and the reported catalog recovery window. Destructive Jobs are blocked while
storage capabilities or the recovery window are unknown or incompatible.

## Inventory and freshness

Every Instance gets a dedicated inventory `CronJob` (every 30 minutes by
default). Each run uses `ducklake_table_info` and `ducklake_snapshots` once and
publishes a bounded, non-sensitive summary through the Job termination message:
table and snapshot counts, data/delete file counts and bytes, last write, and
catalog/store reachability. Reconcile never scans table or object contents.

The connection Secret exposes the result as `inventory*` fields. The report is
`fresh` until `operations.inventory.maxAgeSeconds` (two hours by default), then
`stale`; failures and unknown reports remain explicit. Configure the schedule
without creating an unbounded number of retained Jobs: the provider keeps one
successful and one failed Job history.

Freshness is computed from the Kubernetes Job completion timestamp, not the
time reported by DuckDB. Reported observation and last-write timestamps more
than five minutes after Job completion are rejected as clock-skew violations;
malformed timestamps publish a failed/stale inventory state.

```yaml
parameters:
  operations:
    inventory:
      schedule: "*/15 * * * *"
      maxAgeSeconds: 3600
```

`healthObservedAt` follows the latest inventory observation. These are snapshots
of metadata reachability, not continuous probes or guarantees that every object
still exists.

## Maintenance

Maintenance is a separate `CronJob` and is disabled by default. It supports
`report` and `destructive` modes for any combination of snapshot expiry,
compaction, and orphan cleanup. Report mode uses metadata-only candidate counts
and `ducklake_cleanup_old_files(..., dry_run => true)`. It never calls
`ducklake_expire_snapshots` or `ducklake_merge_adjacent_files`.

Destructive mode is explicit, but the controller still applies a report-first
gate: it runs the exact policy in report mode and enables destructive execution
only after that revision succeeds. Each run has `concurrencyPolicy: Forbid` and
holds a PostgreSQL transaction-level advisory lock while applying DuckLake
commands, preventing overlapping provider maintenance Jobs.

1. Request a report:

   ```yaml
   parameters:
     operations:
       maintenance:
         mode: report
         schedule: "0 3 * * *"
         expireSnapshots: true
         compact: true
         cleanupOrphans: true
         retentionSeconds: 2592000
         orphanGraceSeconds: 604800
   ```

2. Trigger one run immediately if needed and inspect the report:

   ```bash
   kubectl create job --from=cronjob/<instance>-maintenance \
     <instance>-maintenance-report -n <namespace>
   kubectl wait --for=condition=complete \
     job/<instance>-maintenance-report -n <namespace>
   kubectl get secret <instance>-conn -n <namespace> \
     -o jsonpath='{.data.maintenanceState}' | base64 -d
   ```

3. Set `mode: destructive` only after reviewing `candidate*`, floors, and
   `maintenanceFailure`. A compatible successful report is required before the
   CronJob template switches to destructive actions.

The connection contract reports the requested/effective mode, safety reason,
protected recovery/snapshot/orphan floors, candidate counts, reclaimed bytes,
last-run time, and failures. Candidate scheduled/orphan counts and byte totals are materialized before any
destructive call. `maintenanceReclaimedBytes` is the byte total of paths
actually returned by the scheduled-file and orphan deletion operations, joined
to their pre-action sizes. It is deliberately not inferred from mutable
post-action catalog totals; paths are never published.

Destructive mode is unsupported for direct `catalog.cluster` references,
read-only credentials, missing/unavailable catalog PITR, and backends whose
basic lifecycle, prefix-isolation, or recovery capabilities are not verified.
Changing a recovery floor or maintenance policy requires a new report.

## Version and rotation behavior

The provider treats its initialization Job as an immutable compatibility
record. Its name includes a revision of the DuckDB image, selected component
version, catalog/data identity, initialization SQL, and connection-contract
version. A supported bundle upgrade creates a new Job without mutating or
deleting the completed Job. Rolling back to an already initialized compatible
bundle reuses that revision.

Catalog and object-store credential changes do not create or rerun an
initialization Job. Reconciliation updates the internal runtime Secret and the
versioned consumer contract while preserving the database password Secret and
catalog resources. Unsupported provider version bundles are rejected by the
OpenEverest version catalog before provider mutation.

`definition/versions.yaml` is the supported DuckDB/DuckLake compatibility
matrix. Component image overrides are an explicit advanced bypass and are not
covered by that matrix. Clients should reload the connection Secret after a
credential rotation: the provider updates all material atomically in
Kubernetes, but it cannot keep a retired catalog password or object credential
valid in an external system.

The repeatable format-transition suite writes a lake with DuckDB 1.4.4, takes
a pre-migration catalog snapshot, explicitly migrates to DuckDB 1.5.6, writes
new data, and then restores the snapshot and reads the original state with
1.4.4. This proves a backup-based rollback path. It does not promise direct
old-reader compatibility after the catalog migration.

## Explicit non-certification

This increment certifies one local, single-node, exactly pinned MinIO release
and the Linode Object Storage capabilities named above.
The following remain unknown and are not promised: AWS S3,
Ceph, GCS S3 interoperability, generic `other` endpoints, MinIO clusters using
distributed/erasure deployment, MinIO over virtual-host-style URLs, STS or
workload identity, customer-managed KMS, object lock, replication, external
tenant provisioning, and every other MinIO release until separately tested and
allowlisted.

## Connection contract

After the initialization Job completes, `.status.connectionSecretRef` points
to a Secret containing:

- `type=ducklake`
- `host`, `port`, `username`, `password`
- `contractVersion=v1`
- `targetType=ducklake`
- `capabilities=read,write` or `read`
- `revision`
- `startupSQL`
- `attachSpec`
- catalog database/schema values
- S3 endpoint, region, bucket, prefix, and credentials
- pinned DuckDB version

This Secret is the boundary consumed by query and ETL plugins. Plugins should
not infer catalog or storage resources from their own configuration.

### Version 1 contract

The provider publishes a fixed allowlist from its internal runtime Secret.
Adding an internal key therefore cannot silently add another consumer-facing
credential. Required keys are:

| Keys | Sensitivity |
| --- | --- |
| `contractVersion`, `targetType`, `capabilities`, `revision`, `startupSQL`, `attachSpec` | non-sensitive |
| `catalogHost`, `catalogPort`, `catalogDatabase`, `catalogUsername`, `metadataSchema` | non-sensitive |
| `catalogPassword` | sensitive |
| `dataPath`, `storageEndpoint`, `storageBucket`, `storagePrefix`, `storageUseSSL`, `storagePathStyle` | non-sensitive |
| `storageAccessKeyId`, `storageSecretAccess` | sensitive |
| `duckdbVersion` | non-sensitive |

`storageRegion`, storage capability fields, initialization metadata, and the
`recovery*` fields are optional. Contract additions are backward-compatible;
renames and removals require a new major contract version. Consumers should
mount only the keys they need and never log the connection Secret.

`targetType`, `capabilities`, and `revision` form the common plugin envelope.
`capabilities` follows the selected storage credential class: bootstrap,
read-write, and maintenance advertise `read,write`; read-only advertises
`read`. `revision` incorporates the initialization revision and the resource
versions of the active catalog and storage credential Secrets, so endpoint
rollouts observe both compatibility and credential changes without exposing
credential material.

`startupSQL` is the provider-owned DuckLake adapter program. It installs and
loads the required extensions, creates catalog and S3 DuckDB Secrets, and
executes the canonical attach. Sensitive values are read at runtime from the
mounted connection Secret under
`/var/run/plugin-duckdb/connection`; credentials are not embedded in the SQL
or copied into endpoint environment/status.

After initialization, the provider also publishes `catalogReachable` and
`storageReachable` as `verified`, plus `healthObservedAt`. These fields have
snapshot semantics: the completed Job proved both paths for that revision at
the timestamp shown. They are not continuous network probes.

The canonical `attachSpec` is a complete DuckDB statement with SQL-escaped
data paths. Consumers are still responsible for creating the referenced
catalog and S3 DuckDB Secrets from the supplied credentials before executing
it. Non-bootstrap consumers receive only the explicitly referenced scoped
credential while the provider tracks its source and class in the public
diagnostic fields.

## Scope

Included now:

- one flexible `default` topology;
- CNPG catalog role/database provisioning;
- S3-compatible `BackupStorage` integration;
- one-time DuckLake initialization;
- bounded periodic inventory with explicit freshness;
- report-first asynchronous snapshot, compaction, and orphan maintenance;
- provider-managed catalog backups and PITR;
- new-Instance recovery with retained object data;
- typed connection output and finalizer/owner cleanup.

The provider metrics endpoint exposes initialization, availability, active
revision, DuckDB version, last-verification/inventory freshness, inventory
counts and bytes, maintenance reclaimed bytes, and maintenance failure as
Prometheus gauges. Expensive table/file operations remain outside reconcile and
run only in the dedicated inventory and maintenance Jobs.

The provider chart declares and exposes this endpoint as the `metrics` port on
the provider Pod and Service. It serves aggregate provider-controller metrics;
it is not advertised through OpenEverest `Instance.status.monitoring.sources`.
That contract requires a per-Instance component Pod, while this provider has
no long-running lakehouse compute Pod. Monitoring extensions can consume these
metrics as a provider-level Service, but they cannot yet discover them as a
DuckLake component endpoint. A future compute/exporter plugin should publish
per-Instance `MonitoringSources`.

Intentionally deferred:

- DuckDB gateway and worker pools;
- Explorer/UI;
- ETL schedules and recipes;
- hard quotas;
- object-policy generation;
- automatic maintenance without explicit policy opt-in;
- object-store rollback or version-aware point-in-time recovery.

## Development

```bash
make generate        # RBAC, provider spec, Helm chart sync, OpenEverest stamp
make test-unit
make build
make helm-template
```

The provider was scaffolded with `provider-sdk`; generated files in
`charts/provider-ducklake/generated/` and `config/rbac/`, the `Chart.yaml`
stamp, `templates/_openeverest_contract.tpl` and
`templates/openeverest-compat-check.yaml` are not edited by hand. `make verify`
fails when generated files are stale or the chart is not stamped with the
OpenEverest the provider is built against — run `make generate` and commit the
result.

## Release

The tag must point at a commit that is already stamped with the release:

1. Bump the release and commit it, through a pull request like any other
   change:

   ```bash
   make bump VERSION=X.Y.Z
   git commit -s -am "chore: release X.Y.Z"
   ```

   `make bump` sets `version` and `appVersion` in `Chart.yaml` and runs
   `make generate`, which stamps the release into the Provider's
   `spec.release.version` and into the BackupClass, both the chart's and the
   one the binary embeds. A pre-release (`X.Y.Z-rc1`) needs its own bump
   commit too.
2. Once it is merged, tag that commit `vX.Y.Z` and push the tag. The image
   build first runs `go tool provider-sdk verify --release --version X.Y.Z`
   and fails, before building anything, unless the commit is stamped with
   `X.Y.Z` and built against a released OpenEverest; the chart release runs
   the same check before packaging.

The original cluster spike and evidence remain under [spike/](spike/).

## Provider acceptance test

The throwaway LKE experiment also exercises the provider itself:

```bash
kubectl apply -f spike/provider-e2e.yaml
kubectl wait --for=jsonpath='{.status.phase}'=Provisioned \
  instance/provider-lake -n ducklake-spike
kubectl apply -f spike/provider-read.yaml
kubectl wait --for=condition=complete \
  job/provider-lake-read -n ducklake-spike
```

The resulting Instance owns a `DatabaseRole`, a `Database`, an initialization
Job, and publishes `provider-lake-conn`. A separate DuckDB Job then consumes
that Secret and reads the catalog, proving the plugin boundary works.
