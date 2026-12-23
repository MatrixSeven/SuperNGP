# scripts/docker.sh prepares one clean context per CPU.
FROM alpine:3.22@sha256:14358309a308569c32bdc37e2e0e9694be33a9d99e68afb0f5ff33cc1f695dce
RUN apk add --no-cache tini tzdata ca-certificates
WORKDIR /opt/superngp
LABEL org.opencontainers.image.source="https://github.com/MatrixSeven/SuperNGP" \
      org.opencontainers.image.licenses="AGPL-3.0-only"
COPY LICENSE ./
COPY master /usr/local/bin/master
COPY bin/ ./bin/
ARG TARGETARCH
ARG NGINX_VERSION
RUN ln -s "/opt/superngp/bin/worker-linux-$TARGETARCH" /usr/local/bin/worker \
 && ln -s "/opt/superngp/bin/nginx/nginx-linux-$TARGETARCH-$NGINX_VERSION" /usr/local/bin/nginx
COPY --chmod=755 entrypoint.sh /usr/local/bin/
ENTRYPOINT ["/sbin/tini", "--", "/usr/local/bin/entrypoint.sh"]
CMD ["master"]
