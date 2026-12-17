#!/bin/sh
# Container healthcheck for the emb RESP listener.
#
# Tries plaintext first, then TLS with certificate verification skipped for
# this loopback-only liveness probe. PING is authentication-exempt, so a
# configured password does not need to be exposed to the healthcheck.
set -eu

host="${EMB_HEALTHCHECK_HOST:-127.0.0.1}"
port="${EMB_HEALTHCHECK_PORT:-6379}"

probe() {
  timeout 2 redis-cli "$@" -h "$host" -p "$port" ping 2>/dev/null | grep -qx PONG
}

if probe; then
  exit 0
fi
if probe --tls --insecure; then
  exit 0
fi
exit 1
