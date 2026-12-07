#!/bin/bash

# Environment variables sourced by the `make test-integration*` targets before
# running chainsaw. Use it to pin the operator/engine versions your tests run
# against so they are reproducible locally and in CI.
#
# Reference values in chainsaw test files via ($values) bindings or plain
# environment substitution in `script:` steps.

export PROVIDER_ROOT_PATH=${PROVIDER_ROOT_PATH:-${PWD}}
echo "PROVIDER_ROOT_PATH=${PROVIDER_ROOT_PATH}"

export DUCKDB_VERSION=${DUCKDB_VERSION:-"1.5.6"}
echo "DUCKDB_VERSION=${DUCKDB_VERSION}"

export MINIO_SERVER_VERSION=${MINIO_SERVER_VERSION:-"RELEASE.2025-04-22T22-12-26Z"}
echo "MINIO_SERVER_VERSION=${MINIO_SERVER_VERSION}"

export MINIO_CLIENT_VERSION=${MINIO_CLIENT_VERSION:-"RELEASE.2025-02-08T19-14-21Z"}
echo "MINIO_CLIENT_VERSION=${MINIO_CLIENT_VERSION}"
