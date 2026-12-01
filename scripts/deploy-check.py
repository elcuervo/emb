#!/usr/bin/env python3
"""Compare a deployed sandbox bridge and DNS service with this repository.

Exit codes: 0 current, 1 stale (a version or preset digest differs), 2
unreachable or malformed. The distinction matters: a stale deploy is a
deployment to repeat, an unreachable or wrong-document one may just be the
network (or the wrong service answering).

The expected preset set comes from `website/repl/sandbox.yaml`'s `scripts:`
entries — the same config the bridge loads — so a preset the sandbox
deliberately does not preload is not reported missing.
"""

import argparse
import hashlib
import json
import pathlib
import re
import sys
import time
import urllib.error
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parent.parent
REPL = ROOT / "website" / "repl"
SANDBOX_CONFIG = REPL / "sandbox.yaml"

# A `scripts:` item is either a bare path or a `path:` mapping.
SCRIPT_ITEM = re.compile(r"^\s*-\s+(?:path:\s*)?([\w./-]+\.lua)\s*$", re.MULTILINE)
# The DNS service answers a bare version; anything else is the wrong document.
DNS_VERSION = re.compile(r"^v?\d+\.\d+\.\d+(?:[.-][0-9A-Za-z.-]+)?$")
# A probe that shared the upstream connection with a command answers busy, so
# one retry keeps the verification from being decided by a visitor.
STATUS_RETRY_DELAY = 0.5


class Unreachable(Exception):
    """The endpoint did not answer at all."""


class Malformed(Exception):
    """The endpoint answered, but not with the document it publishes."""


def fetch(url: str, timeout: float = 10.0) -> bytes:
    request = urllib.request.Request(url, headers={"User-Agent": "emb-deploy-check"})
    with urllib.request.urlopen(request, timeout=timeout) as response:
        return response.read()


def configured_presets() -> list[pathlib.Path]:
    """The preset files the sandbox config preloads, in config order."""
    label = SANDBOX_CONFIG.relative_to(ROOT) if SANDBOX_CONFIG.is_relative_to(ROOT) else SANDBOX_CONFIG
    listed = SCRIPT_ITEM.findall(SANDBOX_CONFIG.read_text(encoding="utf-8"))
    if not listed:
        raise SystemExit(f"{label} lists no scripts:")
    paths = []
    for rel in listed:
        path = REPL / rel
        if not rel.startswith("presets/") or not path.is_file():
            raise SystemExit(
                f"{label} lists {rel}, which is not a preset file under website/repl/presets/"
            )
        paths.append(path)
    return paths


def local_presets() -> set[str]:
    return {hashlib.sha1(path.read_bytes()).hexdigest() for path in configured_presets()}


def _bridge_status(url: str) -> dict:
    try:
        payload = fetch(url)
    except (urllib.error.URLError, TimeoutError, OSError) as err:
        raise Unreachable(f"{url}: {err}") from err
    try:
        status = json.loads(payload)
    except ValueError as err:
        raise Malformed(f"{url} did not return JSON") from err
    if not isinstance(status, dict) or not isinstance(status.get("presets"), list):
        raise Malformed(f"{url} did not return a status document")
    return status


def bridge_status(url: str, need_version: bool) -> dict:
    status = _bridge_status(url)
    if need_version and not status.get("version"):
        time.sleep(STATUS_RETRY_DELAY)
        status = _bridge_status(url)
    return status


def digests(status: dict) -> set[str]:
    return {entry.get("sha") for entry in status["presets"] if isinstance(entry, dict)}


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--bridge", default="https://cli.emb.is")
    # dns.emb.is is a delegation and carries no TLS (docs/dns.md); the HTTP
    # surface the certificate covers is zone.emb.is.
    parser.add_argument("--dns", default="https://zone.emb.is")
    parser.add_argument("--presets-only", action="store_true")
    parser.add_argument("--skip-dns", action="store_true")
    args = parser.parse_args()

    version = (ROOT / "VERSION").read_text().strip()
    bridge_status_url = f"{args.bridge.rstrip('/')}/api/status"
    try:
        status = bridge_status(bridge_status_url, need_version=not args.presets_only)
    except Unreachable as err:
        print(f"unreachable: {err}")
        return 2
    except Malformed as err:
        print(f"malformed: {err}")
        return 2

    local = local_presets()
    live = digests(status)
    if missing := local - live:
        print(f"stale: bridge is missing {len(missing)} preset(s) from the sandbox config")
        return 1
    if extra := live - local:
        print(f"stale: bridge serves {len(extra)} preset(s) absent from the sandbox config")
        return 1

    if args.presets_only:
        print(f"ok: bridge serves the {len(local)} configured presets")
        return 0

    live_version = status.get("version")
    if not live_version:
        print(f"malformed: {bridge_status_url} reported no version ({status.get('version_error', 'unknown')})")
        return 2
    if live_version != version:
        print(f"stale: bridge reports {live_version}, repository is {version}")
        return 1

    if not args.skip_dns:
        dns_url = f"{args.dns.rstrip('/')}/version"
        try:
            dns_version = fetch(dns_url).decode("utf-8", "replace").strip()
        except (urllib.error.URLError, TimeoutError, OSError) as err:
            print(f"unreachable: {dns_url}: {err}")
            return 2
        if not DNS_VERSION.match(dns_version):
            print(f"malformed: {dns_url} did not return a version")
            return 2
        if dns_version != version:
            print(f"stale: DNS reports {dns_version}, repository is {version}")
            return 1

    if args.skip_dns:
        print(f"ok: bridge serves {version} with the {len(local)} configured presets")
    else:
        print(f"ok: bridge and DNS serve {version} with the {len(local)} configured presets")
    return 0


if __name__ == "__main__":
    sys.exit(main())
