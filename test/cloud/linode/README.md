# Linode Object Storage certification

This manual certification is the evidence source for the `linode` capability
row in the provider support matrix. It uses a throwaway bucket and
bucket-limited access key, and destroys both after the run.

## Run

Install Docker and `jq`, then provide a Linode API token with Object Storage
read/write permission:

```bash
LINODE_TOKEN=... make test-cloud-linode
```

The optional `LINODE_OBJECT_STORAGE_REGION` selects an Object Storage region
and defaults to the currently supported `us-ord` endpoint.

The run:

1. creates a uniquely named bucket and a key limited to that bucket;
2. writes a DuckLake catalog through DuckDB 1.4.4 and verifies the retained
   objects;
3. reads and extends the same lake with DuckDB 1.5.6 over TLS;
4. restores the PostgreSQL catalog into a second, independent PostgreSQL
   container and verifies the old and new data through the restored catalog;
5. performs parallel reads with two fresh DuckDB processes; and
6. removes every test object, the bucket, the limited key and all containers.

It records sanitized evidence under `.conformance-evidence/linode`. The
evidence contains component versions and check results, never bucket names,
endpoints, credentials, catalog contents or account identifiers.

The Phase 3 cross-cluster recovery evidence is recorded separately in
[`evidence/cross-cluster-2026-12-21.json`](evidence/cross-cluster-2026-12-21.json).
That drill imported the catalog Backup into an independent OpenEverest
cluster, restored a new DuckLake Instance against retained Linode Object
Storage data, and verified the table and checksum from a read-only endpoint.

## Claim boundary

Passing this suite verifies basic TLS lifecycle, concurrent reads, and
retained-object recovery for the currently tested DuckDB versions. It does not
certify prefix-level IAM isolation because the key is limited at bucket scope.
It does not verify versioning, delete markers, lifecycle rules, object lock,
replication, KMS, STS/workload identity, or every Linode Object Storage
cluster. Those cells remain `unknown`.
