#!/usr/bin/env python3
"""Compare a deployed sandbox bridge and DNS service with this repository.

Exit codes: 0 current, 1 stale (a version or preset digest differs), 2
unreachable or malformed. The distinction matters: a stale deploy is a
deployment to repeat, an unreachable one may just be the network.
"""

import argparse
import hashlib
import json
import pathlib
import sys
import urllib.error
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parent.parent
PRESETS = ROOT / "website" / "repl" / "presets"


def fetch(url: str, timeout: float = 10.0) -> bytes:
    request = urllib.request.Request(url, headers={"User-Agent": "emb-deploy-check"})
    with urllib.request.urlopen(request, timeout=timeout) as response:
        return response.read()


def local_presets() -> set[str]:
    return {
        hashlib.sha1(path.read_bytes()).hexdigest()
        for path in PRESETS.glob("*.lua")
    }


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--bridge", default="https://cli.emb.is")
    parser.add_argument("--dns", default="https://dns.emb.is")
    parser.add_argument("--presets-only", action="store_true")
    parser.add_argument("--skip-dns", action="store_true")
    args = parser.parse_args()

    version = (ROOT / "VERSION").read_text().strip()
    bridge_status = f"{args.bridge.rstrip('/')}/api/status"
    try:
        status = json.loads(fetch(bridge_status))
    except (urllib.error.URLError, TimeoutError, OSError) as err:
        print(f"unreachable: {bridge_status}: {err}")
        return 2
    except ValueError:
        print(f"stale: {bridge_status} did not return JSON")
        return 1

    local = local_presets()
    live = {entry.get("sha") for entry in status.get("presets", [])}
    if missing := local - live:
        print(f"stale: bridge is missing {len(missing)} preset(s) from this repository")
        return 1
    if extra := live - local:
        print(f"stale: bridge serves {len(extra)} preset(s) absent from this repository")
        return 1

    if args.presets_only:
        print(f"ok: bridge serves the {len(local)} repository presets")
        return 0

    if live_version := status.get("version"):
        if live_version != version:
            print(f"stale: bridge reports {live_version}, repository is {version}")
            return 1
    else:
        print(f"stale: bridge did not report a version ({status.get('version_error', 'unknown')})")
        return 1

    if not args.skip_dns:
        dns_url = f"{args.dns.rstrip('/')}/version"
        try:
            dns_version = fetch(dns_url).decode().strip()
        except (urllib.error.URLError, TimeoutError, OSError) as err:
            print(f"unreachable: {dns_url}: {err}")
            return 2
        if dns_version != version:
            print(f"stale: DNS reports {dns_version}, repository is {version}")
            return 1

    print(f"ok: bridge and DNS serve {version} with the {len(local)} repository presets")
    return 0


if __name__ == "__main__":
    sys.exit(main())
