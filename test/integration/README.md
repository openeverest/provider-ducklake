# Integration tests

Integration tests exercise the provider against a real Kubernetes cluster
using [chainsaw](https://kyverno.github.io/chainsaw/). They apply OpenEverest
`Instance` CRs, assert on the operator-native resources the provider produces,
and verify status propagation back to the `Instance`.

The `core/` suite exercises the full provider translation and status lifecycle
through the OpenEverest controller. CNPG readiness is simulated because its
operator is intentionally not started in the integration cluster.

The `storage/` suite deploys SeaweedFS and exercises real path-style DuckDB
writes, prefix separation, and parallel reads. The `minio/` suite is the
production-backend increment: it verifies the certified MinIO version floor
with custom-CA HTTPS, path-style addressing, lifecycle, versioning/delete
markers, policy-scoped credentials, concurrency, and retained-object recovery.
The storage suite also migrates a DuckLake catalog from DuckDB 1.4.4 to 1.5.6
and proves backup-based rollback from a pre-migration catalog snapshot. The
manual `cloud/linode/` suite repeats the format transition against a real
Linode Object Storage bucket and restores into a second PostgreSQL catalog.
Together they provide the repeatable evidence for capabilities marked
`verified` in the backend matrix.

## Layout

```
test/
  vars.sh                      # Pinned operator/engine versions (sourced by make)
  integration/
    .chainsaw.yaml             # Shared chainsaw configuration (timeouts, reports)
    core/                      # Core lifecycle suite (create/update/delete)
      chainsaw-test.yaml       # Test definition: ordered steps
      00-assert.yaml           # Step files, prefixed by execution order
      ...
    storage/                   # Real S3-compatible backend conformance
    minio/                     # Pinned, TLS-enabled MinIO certification
    ../cloud/linode/            # Manual real-cloud Linode certification
```

Each suite is a directory containing one `chainsaw-test.yaml` plus the
manifest/assert files its steps reference. Add more suites as sibling
directories (e.g. `backup/`, `monitoring/`) and wire each one to its own
`test-integration-<suite>` Make target and CI job.

## Conventions

- **Numbered step files** — the `NN-` prefix mirrors the step order in
  `chainsaw-test.yaml`: `10-create-instance.yaml` applies a manifest,
  `10-assert.yaml` asserts the expected outcome of that step.
- **Simulate the operator** — deploy the provider with your DB operator
  scaled to 0 (see `deploy-provider-ci` in the Makefile). Tests then patch the
  operator-native CR status (`kubectl patch --subresource status`) to simulate
  readiness. This keeps suites fast and deterministic: you are testing the
  *provider's* translation and status logic, not the operator itself.
- **Assert both directions** — after applying an `Instance`, assert the
  operator-native CR spec the provider must produce; after patching the
  operator CR status, assert the `Instance` reaches `phase: Running`.
- **Collect diagnostics on failure** — use the `catch` block in
  `chainsaw-test.yaml` to dump relevant resources and provider logs.

## Running locally

Prerequisites: a running cluster with the OpenEverest CRDs, the OpenEverest
controller, your operator's CRDs, and the provider deployed (see the
`install-crds` and `deploy-provider-ci` Make targets), plus the
[chainsaw CLI](https://kyverno.github.io/chainsaw/latest/quick-start/install/):

```bash
go install github.com/kyverno/chainsaw@latest
```

Then:

```bash
make test-integration        # all suites
make test-integration-core   # just the core suite
make test-integration-storage # just the storage conformance suite
make test-integration-minio   # MinIO production-backend conformance
make test-cloud-linode        # real-cloud Linode certification (manual)
```

## Running in CI

`.github/workflows/ci.yaml` runs each suite as a separate job through the
reusable `.github/workflows/integration-test.yaml` workflow, which provisions
a k3d cluster, builds and deploys the provider and the OpenEverest controller,
and invokes the corresponding Make target. To add a suite to CI, add a job to
`ci.yaml` that passes the suite's `make_target`.
