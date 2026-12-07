# MinIO backend certification

This suite is the executable certification record for MinIO server
the exact release `RELEASE.2025-04-22T22-12-26Z`, using its `-cpuv1` container variant
and MinIO Client `RELEASE.2025-02-08T19-14-21Z`. It is intentionally narrower
than "all S3-compatible storage."

## Run

From a Kubernetes cluster with the provider and OpenEverest test controller,
using a runner with Chainsaw and OpenSSL:

```bash
make test-integration-minio
```

`chainsaw-test.yaml` creates a short-lived certificate with OpenSSL and a
namespace-local throwaway TLS Secret, deploys single-node MinIO over HTTPS,
provisions a versioned bucket, and runs isolated test policies. No production
or committed private key is used.

## Evidence

A successful run proves:

- DuckDB 1.5.6 can put, read, list, overwrite, and recover objects over a
  custom-CA TLS endpoint using path-style addressing;
- two prefixes stay isolated and explicitly scoped read/write/read-only
  credentials permit only their declared paths;
- a read-only identity cannot write and one prefix identity cannot read the
  other prefix;
- parallel reader and writer Jobs complete without backend-side corruption;
- bucket versioning retains overwrite versions and ordinary deletion creates a
  delete marker; removing only the test marker exposes the latest version;
- a catalog backup restored into a new database can attach and read DuckLake
  Parquet data retained under the original prefix;
- the bucket had no lifecycle rules before or after provider-style operations;
- the matching OpenEverest `BackupStorage` with `implementation: minio`,
  `forcePathStyle: true`, and a custom CA reaches `Accepted`.

The DuckLake fixture or production Instance must declare
`storage.backendVersion: RELEASE.2025-04-22T22-12-26Z`. A different release
remains unconfigured until separately tested and allowlisted.

The fixture also supplies immutable `storage.attestations` for versioning,
delete markers, retained recovery, and lifecycle-rule safety. Production
operators must persist these fields only after their bucket control plane
verifies the corresponding settings. Without an attestation, that capability
is published as `unknown`.

CI always uploads the Chainsaw XML report. Successful MinIO runs additionally
capture completed-job logs, pod image IDs, tags, Git SHA/ref, GitHub run and
attempt, exact MinIO/MinIO-client/DuckDB versions, namespace, and UTC capture
time in `.conformance-evidence/minio`. The expected denied-access Jobs complete
with `Failed`; that is the positive security assertion.

## Safety boundary

Policies live only in the local ConfigMap and are installed by the MinIO test
bootstrap Job. The provider does not generate them. Production IAM/cloud
policy generation belongs in separately reviewed infrastructure automation.

No lifecycle rule is installed. This certifies non-management by the provider,
not arbitrary external retention rules. Do not certify a bucket whose rules
can expire, transition, or remove a version referenced by a recoverable
catalog.

## Unknowns

Not covered: AWS S3, Ceph, GCS S3 compatibility, generic S3 gateways,
distributed/erasure MinIO, virtual-host addressing, STS/workload identity,
KMS, object lock, replication, external tenant provisioning, or versions
below the pinned floor.
