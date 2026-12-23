#!/bin/sh
set -eu
case "${1:-}" in
  worker)
    shift
    exec worker container --data-dir /data "$@"
    ;;
  master) shift ;;
  backup|reset-password)
    cmd=$1
    shift
    exec master "$cmd" --data-dir /data "$@"
    ;;
esac
exec master --listen :8080 --data-dir /data --artifacts-dir /opt/superngp/bin \
  --public-url "${NGP_PUBLIC_URL:-}" "$@"
