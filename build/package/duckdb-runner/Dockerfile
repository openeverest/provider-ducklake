FROM duckdb/duckdb@sha256:6f42e04517e2445b525d105dcfd12ef774c30d29f7e124c72daaf655fcffc0bb AS duckdb

FROM debian:bookworm-slim

RUN apt-get update && \
    apt-get install -y --no-install-recommends ca-certificates && \
    rm -rf /var/lib/apt/lists/*

COPY --from=duckdb /duckdb /usr/bin/duckdb

ENTRYPOINT ["/usr/bin/duckdb"]
