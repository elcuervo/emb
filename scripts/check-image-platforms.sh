#!/usr/bin/env bash
# Assert that a pushed image lists exactly the expected OS/architecture
# platforms (for example "linux/amd64" or "linux/amd64,linux/arm64").
#
# BuildKit attestation manifests carry platform unknown/unknown and are ignored.
# Single-manifest images are checked through their image config instead of an
# index manifest list.
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "usage: $0 <image-ref> <os/arch[,os/arch...]>" >&2
  exit 2
fi

image="$1"
expected="$2"
for cmd in docker python3; do
  command -v "$cmd" >/dev/null 2>&1 || { echo "error: $cmd is required" >&2; exit 2; }
done

manifest_json="$(docker buildx imagetools inspect --format '{{json .Manifest}}' "$image")"
image_json="$(docker buildx imagetools inspect --format '{{json .Image}}' "$image")"

MANIFEST_JSON="$manifest_json" IMAGE_JSON="$image_json" python3 - "$image" "$expected" <<'PY'
import json
import os
import sys

image = sys.argv[1]
expected = sorted({part.strip() for part in sys.argv[2].split(",") if part.strip()})
if not expected:
    print("error: expected platform list is empty", file=sys.stderr)
    raise SystemExit(2)

manifest = json.loads(os.environ["MANIFEST_JSON"])
actual_set = set()
manifests = manifest.get("manifests")
if manifests is not None:
    for entry in manifests:
        platform = entry.get("platform") or {}
        os_name = platform.get("os") or ""
        arch = platform.get("architecture") or ""
        if os_name in ("", "unknown") or arch in ("", "unknown"):
            continue
        actual_set.add(f"{os_name}/{arch}")
else:
    image_data = json.loads(os.environ.get("IMAGE_JSON") or "{}")
    if isinstance(image_data, dict) and "os" in image_data and "architecture" in image_data:
        actual_set.add(f"{image_data['os']}/{image_data['architecture']}")
    elif isinstance(image_data, dict):
        for platform in image_data:
            if "/" in platform and not platform.startswith("unknown/"):
                actual_set.add(platform)

actual = sorted(actual_set)
if actual != expected:
    print(
        f"error: {image} platforms {','.join(actual) or '<none>'}; want {','.join(expected)}",
        file=sys.stderr,
    )
    raise SystemExit(1)
print(f"✓ {image} platforms: {','.join(actual)}")
PY
