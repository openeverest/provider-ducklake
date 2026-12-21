#!/usr/bin/env bash
set -euo pipefail

: "${LINODE_TOKEN:?LINODE_TOKEN is required}"

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
region="${LINODE_OBJECT_STORAGE_REGION:-us-ord}"
suffix="${GITHUB_RUN_ID:-local}-$(date +%s)"
bucket="ducklake-phase3-${suffix}"
network="ducklake-linode-${suffix}"
catalog="ducklake-linode-catalog-${suffix}"
restored="ducklake-linode-restored-${suffix}"
key_id=""
created_bucket=false
created_key=false
work="$(mktemp -d)"
cleanup_done=false
docker_cmd=(docker)

api() {
	local method="$1"
	local path="$2"
	local data="${3:-}"
	local args=(-fsS -X "$method" -H "Authorization: Bearer ${LINODE_TOKEN}" \
		-H 'Content-Type: application/json')
	if [[ -n "$data" ]]; then
		args+=(-d "$data")
	fi
	curl "${args[@]}" "https://api.linode.com/v4${path}"
}

delete_with_retry() {
	local path="$1"
	local attempt
	local status
	for attempt in $(seq 1 20); do
		if api DELETE "$path" >/dev/null 2>&1; then
			return 0
		fi
		status="$(curl -sS -o /dev/null -w '%{http_code}' \
			-H "Authorization: Bearer ${LINODE_TOKEN}" \
			"https://api.linode.com/v4${path}")"
		if [[ "$status" == "404" ]]; then
			return 0
		fi
		sleep 2
	done
	return 1
}

cleanup() {
	local status=$?
	local cleanup_failed=0
	$cleanup_done && return "$status"
	cleanup_done=true
	set +e
	if "${docker_cmd[@]}" network inspect "$network" >/dev/null 2>&1; then
		if [[ -n "${access_key:-}" && -n "${secret_key:-}" && -n "${endpoint:-}" ]]; then
			"${docker_cmd[@]}" run --rm --network "$network" \
				-e MC_HOST_ducklake="https://${access_key}:${secret_key}@${endpoint}" \
				minio/mc:RELEASE.2025-02-08T19-14-21Z \
				rm --recursive --force "ducklake/${bucket}" >/dev/null 2>&1
		fi
		"${docker_cmd[@]}" rm -f "$catalog" "$restored" >/dev/null 2>&1
		"${docker_cmd[@]}" network rm "$network" >/dev/null 2>&1
	fi
	if $created_key; then
		delete_with_retry "/object-storage/keys/${key_id}" || true
	fi
	if $created_bucket; then
		delete_with_retry "/object-storage/buckets/${region}/${bucket}" || true
	fi
	if $created_key || $created_bucket; then
		for attempt in $(seq 1 90); do
			key_present=false
			bucket_present=false
			if $created_key &&
				api GET "/object-storage/keys?page_size=500" |
					jq -e --arg label "$bucket-rw" \
						'any(.data[]; .label == $label)' >/dev/null; then
				key_present=true
			fi
			if $created_bucket &&
				api GET "/object-storage/buckets?page_size=500" |
					jq -e --arg label "$bucket" \
						'any(.data[]; .label == $label)' >/dev/null; then
				bucket_present=true
			fi
			if ! $key_present && ! $bucket_present; then
				break
			fi
			sleep 3
		done
		if $key_present; then
			echo "Object Storage key cleanup did not converge" >&2
			cleanup_failed=1
		fi
		if $bucket_present; then
			echo "Object Storage bucket cleanup did not converge" >&2
			cleanup_failed=1
		fi
	fi
	rm -rf "$work"
	if (( status == 0 && cleanup_failed != 0 )); then
		echo "certification passed, but cloud cleanup failed" >&2
		status=1
	fi
	trap - EXIT
	exit "$status"
}
trap cleanup EXIT

for command in curl docker jq; do
	command -v "$command" >/dev/null || {
		echo "$command is required" >&2
		exit 1
	}
done
if ! docker info >/dev/null 2>&1 && sudo -n docker info >/dev/null 2>&1; then
	docker_cmd=(sudo -n docker)
fi

bucket_json="$(api POST /object-storage/buckets \
	"$(jq -cn --arg label "$bucket" --arg region "$region" \
		'{label:$label,region:$region}')")"
created_bucket=true
endpoint="$(jq -er '.s3_endpoint // .endpoint // .hostname' <<<"$bucket_json")"
region="${LINODE_OBJECT_STORAGE_REGION:-$(jq -r '.region // empty' <<<"$bucket_json")}"
region="${region:-us-ord}"

key_json="$(api POST /object-storage/keys \
	"$(jq -cn --arg label "$bucket-rw" --arg region "$region" \
		--arg bucket "$bucket" \
		'{label:$label,bucket_access:[{bucket_name:$bucket,region:$region,permissions:"read_write"}]}')")"
key_id="$(jq -er '.id' <<<"$key_json")"
created_key=true
access_key="$(jq -er '.access_key' <<<"$key_json")"
secret_key="$(jq -er '.secret_key' <<<"$key_json")"

"${docker_cmd[@]}" network create "$network" >/dev/null
for name in "$catalog" "$restored"; do
	"${docker_cmd[@]}" run -d --rm --network "$network" --name "$name" \
		-e POSTGRES_DB=ducklake -e POSTGRES_USER=postgres \
		-e POSTGRES_PASSWORD=phase3-test postgres:17-alpine >/dev/null
done
for name in "$catalog" "$restored"; do
	until "${docker_cmd[@]}" exec "$name" pg_isready -U postgres -d ducklake >/dev/null 2>&1; do
		sleep 1
	done
done

duckdb_run() {
	local version="$1"
	local database_host="$2"
	local sql="$3"
	local migration=""
	if [[ "$version" == "1.5.6" ]]; then
		migration=", AUTOMATIC_MIGRATION true"
	fi
	"${docker_cmd[@]}" run --rm --network "$network" \
		-e S3_ACCESS_KEY_ID="$access_key" \
		-e S3_SECRET_ACCESS_KEY="$secret_key" \
		"duckdb/duckdb:${version}" /duckdb -bail -c "$(
			cat <<EOF
INSTALL httpfs;
INSTALL postgres;
INSTALL ducklake;
LOAD httpfs;
LOAD postgres;
LOAD ducklake;
CREATE SECRET catalog_secret (
  TYPE postgres, HOST '$database_host', PORT 5432,
  DATABASE 'ducklake', USER 'postgres', PASSWORD 'phase3-test'
);
CREATE SECRET storage_secret (
  TYPE s3, KEY_ID getenv('S3_ACCESS_KEY_ID'),
  SECRET getenv('S3_SECRET_ACCESS_KEY'), REGION '$region',
  ENDPOINT '$endpoint', URL_STYLE 'path', USE_SSL true
);
ATTACH 'ducklake:postgres:' AS lake (
  DATA_PATH 's3://$bucket/phase3/',
  META_SECRET 'catalog_secret',
  METADATA_SCHEMA 'ducklake_phase3'${migration}
);
$sql
EOF
		)"
}

duckdb_run 1.4.4 "$catalog" \
	"CREATE TABLE lake.compatibility_probe AS SELECT 1::BIGINT AS sequence, 144::BIGINT AS version_minor;"
"${docker_cmd[@]}" exec "$catalog" pg_dump -U postgres -d ducklake -Fc >"$work/before-upgrade.dump"
duckdb_run 1.5.6 "$catalog" \
	"SELECT CASE WHEN count(*) = 1 AND min(version_minor) = 144 THEN 1 ELSE error('upgrade read failed') END FROM lake.compatibility_probe; INSERT INTO lake.compatibility_probe VALUES (2, 156);"

"${docker_cmd[@]}" exec -i "$restored" pg_restore -U postgres -d ducklake --clean --if-exists --no-owner --no-privileges \
	<"$work/before-upgrade.dump" >/dev/null
duckdb_run 1.4.4 "$restored" \
	"SELECT CASE WHEN count(*) = 1 AND sum(version_minor) = 144 THEN 1 ELSE error('restored-catalog rollback read failed') END FROM lake.compatibility_probe;"
duckdb_run 1.5.6 "$restored" \
	"SELECT CASE WHEN count(*) = 1 THEN 1 ELSE error('post-rollback upgrade read failed') END FROM lake.compatibility_probe;" \
	>/dev/null

parallel_log="$work/parallel.log"
duckdb_run 1.5.6 "$restored" \
	"SELECT CASE WHEN count(*) = 1 THEN 1 ELSE error('parallel read A failed') END FROM lake.compatibility_probe;" \
	>"$parallel_log" 2>&1 &
reader_a=$!
duckdb_run 1.5.6 "$restored" \
	"SELECT CASE WHEN sum(sequence) = 1 THEN 1 ELSE error('parallel read B failed') END FROM lake.compatibility_probe;" \
	>>"$parallel_log" 2>&1 &
reader_b=$!
wait "$reader_a"
wait "$reader_b"

evidence="$root/.conformance-evidence/linode/${GITHUB_RUN_ID:-local}-${GITHUB_RUN_ATTEMPT:-0}"
mkdir -p "$evidence"
{
	echo "schema=openeverest-ducklake-linode-evidence/v1"
	echo "git_commit=$(git -C "$root" rev-parse HEAD)"
	echo "backend=linode-object-storage"
	echo "old_duckdb_version=1.4.4"
	echo "new_duckdb_version=1.5.6"
	echo "basic_tls_lifecycle=passed"
	echo "cross_minor_upgrade=passed"
	echo "cross_minor_rollback=passed"
	echo "restored_catalog_read=passed"
	echo "parallel_reads=passed"
	echo "result=success"
	echo "captured_at=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
} >"$evidence/metadata.env"

echo "Linode Object Storage certification passed; sanitized evidence written."
