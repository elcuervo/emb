"""just bench-cpu-modal: exercise automatic CPU admission on four capped vCPUs."""

import json
import math
import os
import random
import struct
import subprocess
import time
from concurrent.futures import ThreadPoolExecutor
from contextlib import contextmanager
from pathlib import Path

import modal

app = modal.App("emb-cpu-smoke")
image = None
if modal.is_local():
    root = Path(__file__).resolve().parents[2]
    image = (
        modal.Image.from_dockerfile(
            root / "Dockerfile",
            context_dir=root,
            ignore=["**", "!cmd/**", "!internal/**", "!VERSION", "!go.mod", "!go.sum", "!.github/versions.env"],
            build_args={"TARGETARCH": "amd64"},
            add_python="3.12",
        )
        .entrypoint(["/bin/sh", "-c", 'exec "$@"', "sh"])
        .pip_install("redis==5.2.1")
    )

models = modal.Volume.from_name("emb-cpu-smoke-models", create_if_missing=True)
SIG = "dedd1e35000301332db9d8d769b3c0f9d5af72ad"
E5 = "1ec9243030a27d1a115d5c340572074c125b58b2"
PORT = 16379
CONFIG = f"""listen: 127.0.0.1:{PORT}
cache: 64MB
models:
  sig:
    onnx: /models/{SIG}/text_model_int8.onnx
    normalize: true
    pad_output: true
    max_length: 64
    workers: 2
    intra_op_threads: 1
    preload: true
  e5:
    onnx: /models/{E5}/model.onnx
    pooling: mean
    normalize: true
    max_length: 512
    workers: 1
    intra_op_threads: 2
    preload: true
"""


def download(repo, revision, graph):
    from urllib.request import urlretrieve

    directory = Path("/models") / revision
    directory.mkdir(exist_ok=True)
    for name in ("tokenizer.json", "onnx/" + graph):
        dest = directory / Path(name).name
        if not dest.exists():
            tmp = dest.with_suffix(f".{os.getpid()}.part")
            urlretrieve(f"https://huggingface.co/{repo}/resolve/{revision}/{name}", tmp)
            tmp.replace(dest)


def fields(client, *cmd):
    reply = iter(client.execute_command(*cmd))
    return {k.decode(): v for k, v in zip(reply, reply, strict=True)}


def check_pair(reference, text, pair):
    original = reference.setdefault(text, pair)
    for i, blob in enumerate(pair):
        values = struct.unpack("<768f", blob)
        assert all(map(math.isfinite, values)) and any(values), text
        if blob != original[i]:
            expected = struct.unpack("<768f", original[i])
            assert i == 1 and max(abs(a - b) for a, b in zip(expected, values)) <= 1e-4, text


def exercise(client, arm, reference):
    def stats():
        return fields(client, "EMB.STATS")

    def layout():
        return [(m["workers"], m["intra_op_threads"]) for m in
                (fields(client, "EMB.INFO", name) for name in ("sig", "e5"))]

    start = stats()
    base = 4 if arm == "four" else 3
    assert start["cpu_capacity"] == 4 and start["cpu_budget"] == base, start
    assert layout() == [(2, 1), (1, 2)], layout()
    results = {}
    with ThreadPoolExecutor(16) as workers:
        def submit(text):
            return (workers.submit(client.execute_command, "EMB", "sig", text),
                    workers.submit(client.execute_command, "EMB", "e5", "query: " + text))

        def search(text, due=None):
            if due is None:
                due = time.monotonic()
            else:
                time.sleep(max(0, due - time.monotonic()))
            pair = tuple(f.result() for f in submit(text))
            return (time.monotonic() - due) * 1000, pair

        hot = "sunlit mountain lake"
        check_pair(reference, hot, search(hot)[1])
        for wave in range(2):
            # Demand must reactivate after a cache-only lull. Four simultaneous
            # searches followed by a pause create contention with CPU headroom.
            before = stats()
            assert before["cpu_budget"] == base, before
            for j in range(8):
                tick = time.monotonic()
                texts = [f"coastal road {wave} {j} {i}" for i in range(4)]
                for text, pair in zip(texts, [submit(t) for t in texts]):
                    check_pair(reference, text, tuple(f.result() for f in pair))
                time.sleep(max(0, tick + 0.4 - time.monotonic()))
            raised = stats()
            expected = 3 if arm == "three" else 4
            assert raised["cpu_budget"] == expected and raised["cpu_peak_tokens"] == expected, raised
            assert fields(client, "EMB.INFO", "sig")["cpu_budget"] == expected
            assert raised["cpu_admission_waiters"] == 0 and raised["cpu_active_tokens"] == 0
            if wave == 0:
                # Identical arrivals for each arm. Include scheduling delay in p95.
                inputs = [hot] * 42 + [f"forest at sunrise near lake {i}" for i in range(78)]
                rng = random.Random(648)
                rng.shuffle(inputs)
                # Regular spacing hides contention. Normalize seeded exponential
                # gaps so each arm sees the same five seconds of arrivals.
                arrivals = [0.0]
                for _ in range(len(inputs) - 1):
                    arrivals.append(arrivals[-1] + rng.expovariate(1))
                with ThreadPoolExecutor(8) as clients:
                    epoch = time.monotonic()
                    due = [epoch + gap / arrivals[-1] * (len(inputs) - 1) / 24 for gap in arrivals]
                    replies = list(clients.map(search, inputs, due))
                after = stats()
                assert after["cache_hits"] - raised["cache_hits"] == 84, after
                for text, (_, pair) in zip(inputs, replies):
                    check_pair(reference, text, pair)
                latencies = sorted(ms for ms, _ in replies)
                results["mixed_p95_ms"] = round(latencies[math.ceil(0.95 * len(latencies)) - 1], 2)
                results["mixed_wait_ms"] = (after["cpu_admission_wait_us"] - raised["cpu_admission_wait_us"]) / 1000
            else:
                inputs = [f"urban winter portrait {i}" for i in range(96)]
                with ThreadPoolExecutor(8) as clients:
                    epoch = time.monotonic()
                    replies = list(clients.map(search, inputs))
                    results["burst_searches_s"] = round(len(inputs) / (time.monotonic() - epoch), 2)
                for text, (_, pair) in zip(inputs, replies):
                    check_pair(reference, text, pair)
            idle = stats()
            for _ in range(16):
                check_pair(reference, hot, search(hot)[1])
                time.sleep(0.25)
            drained = stats()
            assert drained["cache_hits"] - idle["cache_hits"] == 32
            assert drained["cpu_budget"] == base and drained["cpu_peak_tokens"] == expected, drained
            assert drained["cpu_admission_timeouts"] == 0 and drained["cpu_active_tokens"] == 0, drained
            assert drained["admission_refusals"] == 0 and drained["total_errors"] == 0, drained
            assert layout() == [(2, 1), (1, 2)]
            results[f"wave_{wave}"] = [base, raised["cpu_budget"], drained["cpu_budget"]]
    results["throttled_us"] = drained["cpu_throttle_usec"] - start["cpu_throttle_usec"]
    return results


def prepare_models():
    download("onnx-community/siglip2-base-patch16-224-ONNX", SIG, "text_model_int8.onnx")
    download("Xenova/multilingual-e5-base", E5, "model.onnx")
    models.commit()


@contextmanager
def server(port, extra=""):
    import redis

    path = Path(f"/tmp/cpu-smoke-{port}.yaml")
    path.write_text(CONFIG.replace(f":{PORT}", f":{port}") + extra + "\n")
    proc = subprocess.Popen(["emb", "-config", str(path)], env={**os.environ, "GOMAXPROCS": "4"})
    try:
        with redis.Redis(port=port, socket_timeout=10) as client:
            deadline = time.monotonic() + 90
            while True:
                try:
                    if client.ping():
                        break
                except redis.ConnectionError:
                    if proc.poll() is not None or time.monotonic() >= deadline:
                        raise
                    time.sleep(0.1)
            yield client
    finally:
        proc.terminate()
        proc.wait(timeout=30)


@app.function(image=image, cpu=(4, 4), memory=16384, timeout=720, volumes={"/models": models})
def smoke():
    prepare_models()
    results, reference = {}, {}
    for arm, extra in (("three", "cpu_reserve: 1"), ("auto", ""), ("four", "cpu_budget: 4")):
        with server(PORT, extra) as client:
            results[arm] = exercise(client, arm, reference)
            print(arm, results[arm], flush=True)
    assert results["three"]["mixed_wait_ms"] > 0, "fixed control did not exercise admission"
    assert results["four"]["mixed_wait_ms"] == 0, "paired widths should fit in four slots"
    return results


@app.local_entrypoint()
def main():
    print(json.dumps(smoke.remote(), indent=2))
