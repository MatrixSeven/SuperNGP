# Build context: the clean, checksummed staging directory from scripts/docker.sh.
FROM debian:bookworm-slim AS base
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates tzdata \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /opt/superngp
COPY LICENSE ./
LABEL org.opencontainers.image.source="https://github.com/MatrixSeven/SuperNGP" \
      org.opencontainers.image.licenses="AGPL-3.0-only"

FROM base AS master
# The daily OpenResty job verifies and repacks vendor RPMs for BOTH Worker architectures.
RUN apt-get update && apt-get install -y --no-install-recommends rpm rpm2cpio cpio zip \
    && rm -rf /var/lib/apt/lists/*
ARG TARGETARCH
COPY master-linux-${TARGETARCH} /usr/local/bin/master
COPY VERSION SHA256SUMS worker-linux-amd64 worker-linux-arm64 ./bin/
COPY nginx/ ./bin/nginx/
COPY --chmod=755 master-entrypoint.sh /usr/local/bin/
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/master-entrypoint.sh"]

FROM base AS worker
RUN apt-get update && apt-get install -y --no-install-recommends tini \
    && rm -rf /var/lib/apt/lists/*
ARG TARGETARCH
COPY worker-linux-${TARGETARCH} /usr/local/bin/worker
COPY static/nginx-${TARGETARCH} /usr/local/bin/nginx
ENTRYPOINT ["/usr/bin/tini", "--", "/usr/local/bin/worker", "container", "--data-dir", "/data"]
