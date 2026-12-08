FROM duckdb/duckdb@sha256:6f42e04517e2445b525d105dcfd12ef774c30d29f7e124c72daaf655fcffc0bb AS duckdb

FROM debian:bookworm-slim@sha256:e67eeead736ff7bbe258ef088bff683635c561b1fcfefad0806c1df4ab49ce0e

COPY --from=duckdb /duckdb /usr/bin/duckdb
COPY --from=duckdb /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/

ENV HOME=/tmp/duckdb-home \
    XDG_CACHE_HOME=/tmp/duckdb-home/.cache

USER 65532:65532

ENTRYPOINT ["/usr/bin/duckdb"]
