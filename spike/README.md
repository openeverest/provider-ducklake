# DuckLake provider spike

Throwaway implementation experiments for a self-hosted DuckLake workload on
OpenEverest.

## Cluster

- LKE cluster: `openeverest-ducklake-spike` (`741404`, `nl-ams`)
- Kubernetes: `1.37`
- Node pool: 2 x `g6-standard-2`
- Kubeconfig: `./kubeconfig` (gitignored)

```sh
export KUBECONFIG="$PWD/kubeconfig"
```

The cluster and repository are disposable. Do not put non-test credentials in
this repository.

## Reproduce

The baseline requires the LKE kubeconfig written to `./kubeconfig`.

```sh
export KUBECONFIG="$PWD/kubeconfig"

helm repo add cnpg https://cloudnative-pg.github.io/charts
helm upgrade --install cnpg cnpg/cloudnative-pg \
  --version 0.29.2 \
  --namespace cnpg-system \
  --create-namespace \
  --set replicaCount=1 \
  --wait

kubectl apply -f manifests/00-namespace.yaml
kubectl apply -f manifests/10-catalog.yaml
kubectl wait --for=condition=Ready cluster/catalog \
  -n ducklake-spike --timeout=8m

kubectl apply -f manifests/20-seaweedfs.yaml
kubectl rollout status statefulset/seaweedfs \
  -n ducklake-spike --timeout=5m
kubectl wait --for=condition=complete \
  job/create-lakehouse-bucket -n ducklake-spike --timeout=5m

kubectl apply -f manifests/30-ducklake-smoke.yaml
kubectl wait --for=condition=complete \
  job/ducklake-smoke -n ducklake-spike --timeout=8m
```

The remaining numbered manifests are independent experiments:

```text
31-ducklake-read.yaml        two parallel read-only DuckDB clients
32-ducklake-isolation.yaml   second DuckLake in another PostgreSQL schema
33-ducklake-concurrency.yaml four simultaneous writers
40-ducklake-restore-read.yaml attach to a separately restored catalog
```

## Verified findings

- DuckDB `1.5.6` attached DuckLake to a CNPG PostgreSQL database and wrote
  Parquet objects to SeaweedFS through its S3 endpoint.
- A 10,000-row write produced two Parquet files in
  `s3://lakehouse/events/`; the first two-row insert was stored inline.
  Setting `DATA_INLINING_ROW_LIMIT 0` did not retroactively change the table
  setting for that first insert, so explicit catalog configuration is
  important.
- Two independent read-only DuckDB jobs concurrently read all 10,004 rows.
  DuckDB compute can therefore be scaled independently from the catalog.
- Four independent DuckDB writers concurrently committed 1,000 rows each.
  DuckLake/PostgreSQL handled these writes without the single-writer failure
  mode assumed in the concept draft. Writer coordination and retry behavior
  still need stress testing before removing gateway-side scheduling.
- Two DuckLake instances can use metadata schemas in the same PostgreSQL
  database and separate S3 prefixes. The test used `public` and `lake_b`.
  This proves the topology, not tenant-grade authorization: production roles
  and ownership still need to be isolated.
- A logical dump/restore of the DuckLake catalog into `lakehouse_restore`
  successfully read the original object store and returned 14,004 rows across
  eight snapshots. This proves the catalog/data separation, but recovery still
  requires every referenced Parquet object to remain present.

## Architectural implications

1. **DuckLake is a DuckDB extension, not a PostgreSQL extension.** It belongs
   in the standalone DuckDB query image. The CNPG image only needs the normal
   PostgreSQL catalog database.
2. **Separate compute is justified.** Read jobs, catalog instances, and object
   storage have independent lifecycles and resource limits.
3. **The provider should own durability contracts.** It should provision
   catalog schema/database, object prefix, credentials, pinned versions,
   retention, and recovery metadata.
4. **A query plugin should own DuckDB workers.** It can consume the provider's
   connection contract and add gateway, autoscaling, query admission, and UI.
5. **Do not promise general lake PITR from catalog PITR alone.** Retention and
   cleanup must not delete Parquet files still referenced by a recoverable
   catalog backup.
6. **`pg_duckdb` and standalone compute are complementary.** `pg_duckdb` is a
   PostgreSQL-side ingestion/export path. A dedicated `pg_ducklake` extension
   now appears to provide the more direct PostgreSQL/DuckLake workflow, but it
   was not tested in this spike and is separate from `provider-ducklake`.

## Recommended next slice

Implement a small controller prototype around this proven contract:

- one catalog database or owned schema per lakehouse,
- one S3 prefix per lakehouse,
- one scoped PostgreSQL role and object credential,
- status containing canonical DuckDB attach configuration,
- readiness checks from disposable DuckDB jobs,
- retention metadata that records the oldest protected catalog/object
  generation.

Do not start with Explorer, autoscaling, or quotas. First make creation,
attachment, credential rotation, deletion, and restore deterministic.

## Cleanup

Delete the Kubernetes workloads and then the LKE cluster after retaining any
evidence that should be kept:

```sh
kubectl delete namespace ducklake-spike
helm uninstall cnpg -n cnpg-system
```

The cloud cluster itself is `741404`; delete it only when the throwaway
experiment is no longer needed.
