# DuckLake provider for OpenEverest

Pre-alpha provider that materializes one durable DuckLake lakehouse as an
OpenEverest `Instance`.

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
is always retained in this version: garbage collection is unsafe without a
coordinated catalog/object recovery policy.

Query workers are not created. This keeps a lakehouse valid without active
compute and allows one or many query/ETL plugins to attach independently.

## Requirements

- OpenEverest core.
- CloudNativePG 1.30+ with `Database` and `DatabaseRole` CRDs.
- An S3-compatible `BackupStorage` using AccessKey authentication.

## Install

```bash
helm install provider-ducklake \
  ./charts/provider-ducklake \
  --namespace everest-system \
  --create-namespace
```

The provider does not install CNPG; install the selected catalog provider
separately.

## Usage

```yaml
apiVersion: core.openeverest.io/v1alpha1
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

See [examples/](examples/) and the generated contract in
[definition/](definition/).

## Connection contract

After the initialization Job completes, `.status.connectionSecretRef` points
to a Secret containing:

- `type=ducklake`
- `host`, `port`, `username`, `password`
- `attachSpec`
- catalog database/schema values
- S3 endpoint, region, bucket, prefix, and credentials
- pinned DuckDB version

This Secret is the boundary consumed by query and ETL plugins. Plugins should
not infer catalog or storage resources from their own configuration.

## Scope

Included now:

- one flexible `default` topology;
- CNPG catalog role/database provisioning;
- S3-compatible `BackupStorage` integration;
- one-time DuckLake initialization;
- typed connection output and finalizer/owner cleanup.

Intentionally deferred:

- DuckDB gateway and worker pools;
- Explorer/UI;
- ETL schedules and recipes;
- hard quotas;
- object-policy generation;
- automatic snapshot expiry/orphan GC;
- PITR across catalog and object storage.

## Development

```bash
make generate
make test-unit
make build
make helm-template
```

The provider was scaffolded with `provider-sdk`; generated files in
`charts/provider-ducklake/generated/` and `config/rbac/` are not edited by hand.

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
