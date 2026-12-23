#!/usr/bin/env python3
"""Run a CUDA smoke test and rough benchmark on Modal.

Builds Dockerfile.cuda remotely, mounts models/minilm, starts emb directly
inside the GPU container (no Docker-in-Docker), checks the resolved provider,
architecture, reply shape, and batch determinism, then compares CUDA and CPU
latency/throughput in the same container.

Requires:
    nix develop .#server
    modal token new
    # a Modal workspace with a payment method for GPU functions

Usage:
    just bench-gpu-modal            # T4
    just bench-gpu-modal L4
    modal run bench/gpu/modal_smoke.py --gpu T4
"""

from __future__ import annotations

import json
import math
import os
import platform
import shutil
import socket
import struct
import subprocess
import time
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

import modal

_HERE = Path(__file__).resolve()
ROOT = _HERE.parents[2] if len(_HERE.parents) > 2 else _HERE.parent
MODEL_NAME = "minilm"
MODEL_DIM = 384
PORT = 16379
EMB_BIN = "/usr/local/bin/emb"
CONFIG_PATH = "/tmp/emb-gpu-smoke.yaml"
LOG_PATH = "/tmp/emb-gpu-smoke.log"

image = (
    modal.Image.from_dockerfile(
        str(ROOT / "Dockerfile.cuda"),
        context_dir=str(ROOT),
        add_python="3.12",
    )
    # Dockerfile.cuda's ENTRYPOINT starts emb directly; Modal requires an
    # entrypoint that execs the arguments it passes for the Python runtime.
    .entrypoint(["/bin/sh", "-c", 'exec "$@"', "sh"])
    .add_local_dir(str(ROOT / "models" / "minilm"), "/models/minilm")
)

app = modal.App("emb-gpu-smoke")


class _RespClient:
    """Minimal RESP2 client so the script needs no Python Redis package."""

    def __init__(self, host: str, port: int, timeout: float = 180.0) -> None:
        self._sock = socket.create_connection((host, port), timeout=min(timeout, 5.0))
        self._sock.settimeout(timeout)
        self._file = self._sock.makefile("rb")

    def close(self) -> None:
        try:
            self._file.close()
        finally:
            self._sock.close()

    def ping(self) -> bool:
        return self.command("PING") == b"PONG"

    def command(self, *args: object) -> object:
        parts = [f"*{len(args)}\r\n".encode()]
        for arg in args:
            data = arg if isinstance(arg, bytes) else str(arg).encode()
            parts.append(b"$" + str(len(data)).encode() + b"\r\n" + data + b"\r\n")
        self._sock.sendall(b"".join(parts))
        return self._read()

    def _read(self) -> object:
        line = self._file.readline()
        if not line:
            raise ConnectionError("connection closed by emb")
        prefix, body = line[:1], line[1:-2]
        if prefix == b"+":
            return body
        if prefix == b"-":
            raise RuntimeError(body.decode("utf-8", errors="replace"))
        if prefix == b":":
            return int(body)
        if prefix == b"$":
            size = int(body)
            if size < 0:
                return None
            data = self._file.read(size)
            if len(data) != size:
                raise ConnectionError("short RESP bulk string")
            crlf = self._file.read(2)
            if crlf != b"\r\n":
                raise ConnectionError("malformed RESP bulk string terminator")
            return data
        if prefix == b"*":
            count = int(body)
            if count < 0:
                return None
            return [self._read() for _ in range(count)]
        raise ConnectionError(f"unexpected RESP prefix: {line!r}")


def _text(value: object) -> str:
    if isinstance(value, bytes):
        return value.decode("utf-8", errors="replace")
    return str(value)


def _config(provider: str, overrides: dict[str, object] | None = None) -> str:
    overrides = overrides or {}
    lines = [
        f'listen: "127.0.0.1:{PORT}"',
        "models:",
        f"  {MODEL_NAME}:",
        "    onnx: /models/minilm/model.onnx",
        "    tokenizer: /models/minilm/tokenizer.json",
        f"    dim: {MODEL_DIM}",
        "    max_length: 128",
        "    pooling: mean",
        "    normalize: true",
        f"    execution_provider: {provider}",
        f"    cuda_device_id: {overrides.get('cuda_device_id', 0)}",
        "    preload: true",
    ]
    for key in ("workers", "script_workers", "tokenize_workers", "intra_op_threads", "inter_op_threads"):
        if key in overrides:
            lines.append(f"    {key}: {overrides[key]}")
    if "allow_spinning" in overrides:
        lines.append(f"    allow_spinning: {str(bool(overrides['allow_spinning'])).lower()}")
    if "execution_mode" in overrides:
        lines.append(f"    execution_mode: {overrides['execution_mode']}")
    batching = overrides.get("batching")
    if isinstance(batching, dict):
        lines.append("    batching:")
        for key, value in batching.items():
            lines.append(f"      {key}: {value}")
    return "\n".join(lines) + "\n"


def _gpu_info() -> list[str] | None:
    exe = shutil.which("nvidia-smi")
    if not exe:
        return None
    try:
        out = subprocess.check_output(
            [
                exe,
                "--query-gpu=name,compute_cap,driver_version,memory.total",
                "--format=csv,noheader",
            ],
            text=True,
            timeout=15,
        )
        return [line.strip() for line in out.splitlines() if line.strip()]
    except Exception as exc:  # pragma: no cover - host dependent
        return [f"nvidia-smi failed: {exc}"]


def _info(r: _RespClient) -> dict[str, object]:
    reply = r.command("EMB.INFO", MODEL_NAME)
    if not isinstance(reply, list) or len(reply) % 2:
        raise RuntimeError(f"unexpected EMB.INFO reply: {reply!r}")
    fields = {}
    for key, value in zip(reply[0::2], reply[1::2]):
        fields[_text(key)] = _text(value) if isinstance(value, bytes) else value
    return fields


def _values(reply: object) -> list[float]:
    if not isinstance(reply, list) or len(reply) != 6:
        raise RuntimeError(f"unexpected VALUES reply: {reply!r}")
    fields = {_text(reply[i]): reply[i + 1] for i in range(0, 6, 2)}
    if _text(fields.get("dtype")) != "FLOAT":
        raise RuntimeError(f"VALUES dtype = {fields.get('dtype')!r}, want FLOAT")
    shape = fields.get("shape")
    if shape != [1, MODEL_DIM]:
        raise RuntimeError(f"VALUES shape = {shape!r}, want [1, {MODEL_DIM}]")
    raw = fields.get("values")
    if not isinstance(raw, list) or len(raw) != MODEL_DIM:
        raise RuntimeError(
            f"VALUES has {len(raw) if isinstance(raw, list) else '?'} values, want {MODEL_DIM}"
        )
    values = [float(v) for v in raw]
    if not all(math.isfinite(v) for v in values):
        raise RuntimeError("VALUES contains a non-finite number")
    return values


def _vector(blob: object) -> tuple[float, ...]:
    if not isinstance(blob, bytes) or len(blob) != MODEL_DIM * 4:
        size = len(blob) if isinstance(blob, bytes) else type(blob).__name__
        raise RuntimeError(f"EMB BLOB reply has size {size}, want {MODEL_DIM * 4}")
    return struct.unpack(f"<{MODEL_DIM}f", blob)


def _check_batch(r: _RespClient, texts: list[str], tolerance: float) -> float:
    solo = [r.command("EMB", MODEL_NAME, text) for text in texts]
    batched = r.command("EMB", MODEL_NAME, *texts)
    if not isinstance(batched, list) or len(batched) != len(texts):
        raise RuntimeError(f"expected {len(texts)} embeddings in batch")
    worst = 0.0
    for index, (expected, actual) in enumerate(zip(solo, batched)):
        a, b = _vector(expected), _vector(actual)
        if not tolerance and expected != actual:
            raise RuntimeError(f"batch row {index} is not byte-exact")
        for x, y in zip(a, b):
            diff = abs(x - y)
            if not math.isfinite(diff) or diff > tolerance:
                raise RuntimeError(f"batch row {index} drift {diff} exceeds {tolerance}")
            worst = max(worst, diff)
    return worst


def _stats(samples_ms: list[float]) -> dict[str, float]:
    ordered = sorted(samples_ms)

    def pct(p: float) -> float:
        idx = min(len(ordered) - 1, max(0, math.ceil(p * len(ordered)) - 1))
        return ordered[idx]

    return {
        "n": len(samples_ms),
        "p50_ms": pct(0.50),
        "p95_ms": pct(0.95),
        "p99_ms": pct(0.99),
    }


def _start(provider: str, overrides: dict[str, object] | None = None):
    Path(CONFIG_PATH).write_text(_config(provider, overrides))
    log_file = open(LOG_PATH, "w")
    proc = subprocess.Popen(
        [EMB_BIN, "-config", CONFIG_PATH],
        stdout=log_file,
        stderr=subprocess.STDOUT,
    )
    deadline = time.time() + 180
    last_err = None
    while time.time() < deadline:
        if proc.poll() is not None:
            log_file.close()
            raise RuntimeError(
                f"emb exited during startup ({proc.returncode}):\n"
                + Path(LOG_PATH).read_text(errors="replace")[-8000:]
            )
        client = None
        try:
            client = _RespClient("127.0.0.1", PORT)
            if client.ping():
                return proc, client, log_file
        except Exception as exc:
            last_err = f"{type(exc).__name__}: {exc}"
        if client is not None:
            client.close()
        time.sleep(0.5)
    proc.kill()
    log_file.close()
    raise RuntimeError(
        f"emb did not answer PING within 180s (last error: {last_err}):\n"
        + Path(LOG_PATH).read_text(errors="replace")[-8000:]
    )


def _stop(proc, client, log_file) -> None:
    try:
        client.close()
    except Exception:
        pass
    if proc.poll() is None:
        proc.terminate()
        try:
            proc.wait(timeout=30)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()
    log_file.close()


def _benchmark(
    provider: str,
    requests: int,
    overrides: dict[str, object] | None = None,
    require_batching: bool = True,
    label: str = "",
) -> dict[str, object]:
    proc, r, log_file = _start(provider, overrides)
    try:
        deadline = time.time() + 180
        while True:
            info = _info(r)
            if info.get("execution_provider_resolved") != "pending":
                break
            if time.time() >= deadline:
                raise RuntimeError("model did not resolve an execution provider within 180s")
            time.sleep(0.5)
        resolved = info.get("execution_provider_resolved")
        reason = info.get("execution_provider_reason", "")
        determinism = info.get("batch_determinism")
        tolerance = float(info.get("batch_determinism_tolerance", "0") or 0)

        if provider in ("cuda", "auto"):
            if resolved != "cuda":
                raise RuntimeError(
                    f"{provider} requested but provider resolved to {resolved!r} ({reason!r})"
                )
            if "arch sm_" not in str(reason):
                raise RuntimeError(f"CUDA reason did not include an SM arch: {reason!r}")
            if require_batching and determinism != "passed":
                raise RuntimeError(
                    f"batch_determinism = {determinism!r}, want 'passed' "
                    f"(server log: {Path(LOG_PATH).read_text(errors='replace')[-2000:]})"
                )
        elif resolved != "cpu":
            raise RuntimeError(f"CPU requested but provider resolved to {resolved!r}")

        r.command("EMB.CACHE.FLUSH", MODEL_NAME)

        values = _values(r.command("EMB", MODEL_NAME, "VALUES", "hello world"))
        if len(values) != MODEL_DIM:
            raise RuntimeError(f"VALUES returned {len(values)} values, want {MODEL_DIM}")

        max_diff = _check_batch(r, ["determinism probe text", "second text"], tolerance)
        if resolved == "cuda":
            # Exercise more than the two-row probe: TF32 drift depends on
            # shape and can affect rows other than the first.
            prefixes = ["red tree", "green dog", "black cat", "blue sky",
                        "book white", "water bird", "time green", "sun ice"]
            for widths in ([44] * 8, [12, 44, 128, 13, 45, 127, 44, 128]):
                texts = [prefix + " a" * (n - 4) for prefix, n in zip(prefixes, widths)]
                max_diff = max(max_diff, _check_batch(r, texts, tolerance))

        for _ in range(10):
            r.command("EMB", MODEL_NAME, "hello world")

        # Sequential single-text latency.
        sequential_ms: list[float] = []
        start = time.perf_counter()
        for _ in range(requests):
            t0 = time.perf_counter()
            _vector(r.command("EMB", MODEL_NAME, "hello world"))
            sequential_ms.append((time.perf_counter() - t0) * 1000)
        sequential_wall = time.perf_counter() - start
        sequential = _stats(sequential_ms)
        sequential["requests_per_s"] = len(sequential_ms) / sequential_wall

        # Batched command throughput (8 texts batched into one EMB request).
        batch_size = 8
        batch_ms: list[float] = []
        batch_rounds = max(10, requests // batch_size)
        texts = ["hello world"] * batch_size
        start = time.perf_counter()
        for _ in range(batch_rounds):
            t0 = time.perf_counter()
            reply = r.command("EMB", MODEL_NAME, *texts)
            if not isinstance(reply, list) or len(reply) != batch_size:
                raise RuntimeError(f"batched EMB returned {reply!r}")
            for item in reply:
                _vector(item)
            batch_ms.append((time.perf_counter() - t0) * 1000)
        batch_wall = time.perf_counter() - start
        batch = _stats(batch_ms)
        batch["batches_per_s"] = batch_rounds / batch_wall if batch_wall else 0.0
        batch["texts_per_s"] = batch_rounds * batch_size / batch_wall if batch_wall else 0.0

        # Concurrent single-text throughput at 4 and 16 clients.
        def concurrent_arm(concurrency: int) -> dict[str, object]:
            per_worker = max(1, requests // concurrency)

            def worker(_: int) -> list[float]:
                c = _RespClient("127.0.0.1", PORT)
                samples = []
                try:
                    c.ping()
                    for _ in range(per_worker):
                        t0 = time.perf_counter()
                        _vector(c.command("EMB", MODEL_NAME, "hello world"))
                        samples.append((time.perf_counter() - t0) * 1000)
                finally:
                    c.close()
                return samples

            start = time.perf_counter()
            with ThreadPoolExecutor(max_workers=concurrency) as pool:
                all_samples = [
                    s for chunk in pool.map(worker, range(concurrency)) for s in chunk
                ]
            wall = time.perf_counter() - start
            stats = _stats(all_samples)
            stats["requests_per_s"] = len(all_samples) / wall if wall else 0.0
            stats["concurrency"] = concurrency
            return stats

        effective = {
            key: info.get(key)
            for key in (
                "workers",
                "intra_op_threads",
                "tokenize_workers",
                "batching_timeout_ms",
                "batch_determinism",
            )
        }
        return {
            "label": label,
            "provider_requested": provider,
            "requested": overrides or {},
            "execution_provider_resolved": resolved,
            "execution_provider_reason": reason,
            "batch_determinism": determinism,
            "batch_determinism_tolerance": tolerance,
            "max_determinism_diff": max_diff,
            "dim": MODEL_DIM,
            "effective": effective,
            "sequential": sequential,
            "batch_8": batch,
            "concurrent_4": concurrent_arm(4),
            "concurrent_16": concurrent_arm(16),
        }
    except Exception:
        try:
            print(
                f"--- emb server log ({provider}) ---\n"
                + Path(LOG_PATH).read_text(errors="replace")[-8000:]
            )
        except Exception:
            pass
        raise
    finally:
        _stop(proc, r, log_file)


def _host(gpu: str) -> dict[str, object]:
    return {
        "modal_gpu": gpu,
        "nvidia_smi": _gpu_info(),
        "platform": platform.platform(),
        "cpu_count": os.cpu_count(),
    }


_SWEEP_ARMS = [
    ("cpu-default", "cpu", {}, True),
    ("cuda-auto", "auto", {}, True),
    ("cuda-default", "cuda", {}, True),
    ("cuda-intra1", "cuda", {"intra_op_threads": 1}, True),
    ("cuda-intra4", "cuda", {"intra_op_threads": 4}, True),
    ("cuda-intra8", "cuda", {"intra_op_threads": 8}, True),
    ("cuda-tokenize8", "cuda", {"tokenize_workers": 8}, True),
    ("cuda-intra8-tokenize8", "cuda", {"intra_op_threads": 8, "tokenize_workers": 8}, True),
    (
        "cuda-intra8-tokenize8-spin-off",
        "cuda",
        {"intra_op_threads": 8, "tokenize_workers": 8, "allow_spinning": False},
        True,
    ),
    ("cuda-batch-off", "cuda", {"batching": {"timeout": 0}}, False),
]

_METRIC_PATHS = (
    ("sequential", "p50_ms"),
    ("sequential", "p95_ms"),
    ("sequential", "p99_ms"),
    ("sequential", "requests_per_s"),
    ("batch_8", "p50_ms"),
    ("batch_8", "p95_ms"),
    ("batch_8", "p99_ms"),
    ("batch_8", "batches_per_s"),
    ("batch_8", "texts_per_s"),
    ("concurrent_4", "p50_ms"),
    ("concurrent_4", "p99_ms"),
    ("concurrent_4", "requests_per_s"),
    ("concurrent_16", "p50_ms"),
    ("concurrent_16", "p99_ms"),
    ("concurrent_16", "requests_per_s"),
)


def _median_result(samples: list[dict[str, object]]) -> dict[str, object]:
    merged = dict(samples[0])
    for section, metric in _METRIC_PATHS:
        values = sorted(float(sample[section][metric]) for sample in samples)
        mid = len(values) // 2
        median = values[mid] if len(values) % 2 else (values[mid - 1] + values[mid]) / 2
        merged[section] = {**merged[section], metric: median}
    merged["samples"] = len(samples)
    return merged


@app.function(image=image, timeout=1800, memory=8192)
def smoke(gpu: str, requests: int = 200) -> dict[str, object]:
    result: dict[str, object] = {"host": _host(gpu)}
    result["cuda"] = _benchmark("cuda", requests, label="cuda-default")
    result["cpu_baseline"] = _benchmark("cpu", requests, label="cpu-default")
    return result


@app.function(image=image, timeout=1800, memory=8192)
def sweep(gpu: str, requests: int = 200, rounds: int = 1) -> dict[str, object]:
    result: dict[str, object] = {"host": _host(gpu), "rounds": max(1, rounds), "arms": {}}
    samples: dict[str, list[dict[str, object]]] = {name: [] for name, _, _, _ in _SWEEP_ARMS}
    for round_index in range(max(1, rounds)):
        offset = round_index % len(_SWEEP_ARMS)
        ordered = _SWEEP_ARMS[offset:] + _SWEEP_ARMS[:offset]
        for name, provider, overrides, require_batching in ordered:
            samples[name].append(
                _benchmark(
                    provider,
                    requests,
                    overrides=overrides,
                    require_batching=require_batching,
                    label=name,
                )
            )
    result["arms"] = {name: _median_result(samples[name]) for name in samples}
    return result


@app.local_entrypoint()
def main(gpu: str = "T4", requests: int = 200, mode: str = "smoke", rounds: int = 1):
    if mode == "sweep":
        result = sweep.with_options(gpu=gpu).remote(
            gpu=gpu, requests=requests, rounds=rounds
        )
    elif mode == "smoke":
        result = smoke.with_options(gpu=gpu).remote(gpu=gpu, requests=requests)
    else:
        raise SystemExit(f"unknown mode {mode!r}; use smoke or sweep")
    print(json.dumps(result, indent=2, sort_keys=True))
