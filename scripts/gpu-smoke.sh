#!/usr/bin/env bash
# Guarded GPU runtime smoke test for the CUDA image (linux/amd64).
#
# This verifies the CUDA execution provider actually initializes and serves on
# a real NVIDIA GPU host; CI image builds prove only image assembly and cannot
# test driver initialization. Requires a Docker host with the NVIDIA container
# toolkit (`--gpus all`) and redis-cli on the host.
#
# Usage:
#   scripts/gpu-smoke.sh <image> <model-dir> <config-file> <model-name>
#
# The config file is mounted at /etc/emb/config.yaml; its model paths must
# point inside the mounted model directory (/models). The model must declare
# execution_provider: auto or cuda.
set -euo pipefail

IMAGE="${1:-}"
MODEL_DIR="${2:-}"
CONFIG="${3:-}"
MODEL_NAME="${4:-}"
EXPECT_PROVIDER="${EXPECT_PROVIDER:-cuda}"

if [ -z "$IMAGE" ] || [ -z "$MODEL_DIR" ] || [ -z "$CONFIG" ] || [ -z "$MODEL_NAME" ]; then
  echo "usage: $0 <image> <model-dir> <config-file> <model-name>" >&2
  exit 2
fi
for bin in docker redis-cli; do
  if ! command -v "$bin" >/dev/null 2>&1; then
    echo "error: $bin is required" >&2
    exit 2
  fi
done
if ! docker info --format '{{json .Runtimes}}' 2>/dev/null | grep -q nvidia; then
  echo "error: Docker has no NVIDIA runtime configured; install nvidia-container-toolkit" >&2
  exit 2
fi
if ! docker run --rm --gpus all --entrypoint sh "$IMAGE" -c 'test -e /dev/nvidia0 || ls /dev/nvidia* >/dev/null 2>&1'; then
  echo "error: no NVIDIA GPU visible to Docker (--gpus all)" >&2
  exit 2
fi

container="emb-gpu-smoke-$$"
cleanup() { docker rm -f "$container" >/dev/null 2>&1 || true; }
trap cleanup EXIT

docker run -d --name "$container" --gpus all \
  -p 127.0.0.1:16379:6379 \
  -v "$MODEL_DIR:/models:ro" \
  -v "$CONFIG:/etc/emb/config.yaml:ro" \
  "$IMAGE" >/dev/null

echo "waiting for RESP PING..."
ready=false
for _ in $(seq 1 60); do
  if [ "$(redis-cli -p 16379 ping 2>/dev/null || true)" = "PONG" ]; then
    ready=true
    break
  fi
  sleep 2
done
if [ "$ready" != "true" ]; then
  echo "error: emb did not answer PING; container logs:" >&2
  docker logs "$container" >&2 || true
  exit 1
fi

# A unique input avoids a restored-cache hit: EMB must execute an uncached
# inference, and -e fails the script on a RESP error. EMB.INFO then proves the
# resolved provider is CUDA rather than a silent CPU fallback.
nonce="gpu-smoke-$(date +%s 2>/dev/null || echo 0)-$$"
reply=$(redis-cli -e --raw -p 16379 EMB "$MODEL_NAME" VALUES "gpu smoke $nonce")
if [ -z "$reply" ] || ! printf '%s\n' "$reply" | grep -qx 'FLOAT'; then
  echo "error: EMB did not return a FLOAT VALUES envelope" >&2
  exit 1
fi
info=$(redis-cli -e --raw -p 16379 EMB.INFO "$MODEL_NAME")
echo "$info"

resolved=$(printf '%s\n' "$info" | awk 'c&&c--{print; exit} $0=="execution_provider_resolved"{c=1}')
if [ "$resolved" != "$EXPECT_PROVIDER" ]; then
  echo "error: execution_provider_resolved=${resolved:-<missing>}, want $EXPECT_PROVIDER" >&2
  exit 1
fi
dim=$(printf '%s\n' "$info" | awk 'c&&c--{print; exit} $0=="dim"{c=1}')
if ! [[ "${dim:-}" =~ ^[1-9][0-9]*$ ]]; then
  echo "error: EMB.INFO dim=${dim:-<missing>} is not a positive integer" >&2
  exit 1
fi
values=$(printf '%s\n' "$reply" | awk 'f && /^[-+]?([0-9]+([.][0-9]*)?|[.][0-9]+)([eE][-+]?[0-9]+)?$/{n++} $0=="values"{f=1} END{print n+0}')
if [ "$values" -ne "$dim" ]; then
  echo "error: EMB returned $values value(s), want model dim $dim" >&2
  exit 1
fi
if ! printf '%s\n' "$info" | grep -q '^batch_determinism_tolerance$'; then
  echo "error: EMB.INFO is missing batch_determinism_tolerance" >&2
  exit 1
fi
echo "GPU smoke passed: provider=$resolved dim=$dim"
