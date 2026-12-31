"""just bench-connections-modal: paired search traffic through a connection-pinning proxy."""

import asyncio
import json
import random
from contextlib import ExitStack
from pathlib import Path

import modal
from modal_cpu import PORT, fields, image, models, prepare_models, server

app = modal.App("emb-connection-smoke")
client_image = None
if modal.is_local():
    root = Path(__file__).resolve().parents[2]
    client_image = (
        image.apt_install("libyaml-0-2", "libffi8", "libgmp10")
        .dockerfile_commands("COPY --from=ruby:3.4.9-slim-bookworm /usr/local/ /usr/local/")
        .run_commands("gem install --no-document connection_pool:2.5.5 redis-client:0.30.0 batch-loader:2.0.6")
        .add_local_python_source("modal_cpu")
        .add_local_dir(root / "gems/emb/lib", "/client")
        .add_local_file(Path(__file__).with_name("connections.rb"), "/connections.rb")
    )


async def pipe(reader, writer):
    try:
        while data := await reader.read(65536):
            writer.write(data)
            await writer.drain()
    finally:
        writer.close()


async def replay(nodes, split, lifetime, seed):
    rng = random.Random(seed)
    initial = [i for i, count in enumerate(split) for _ in range(count)]
    rng.shuffle(initial)
    opened = 0

    async def pin(reader, writer):
        # Only initial placement is prescribed. A new flow can land on ANY node,
        # including the one it just left. Never route by command or by load.
        nonlocal opened
        index = initial.pop() if initial else rng.randrange(len(nodes))
        opened += 1
        source, sink = await asyncio.open_connection("127.0.0.1", PORT + index)
        await asyncio.gather(pipe(reader, sink), pipe(source, writer))

    def counters():
        return [fields(c, "EMB.STATS") for c in nodes]

    for node, sockets in zip(nodes, split, strict=True):
        node.execute_command("EMB.CACHE.FLUSH")
        if sockets:  # A newly added replica starts with an empty cache.
            for i in range(5):
                node.execute_command("EMB", "sig", f"sunlit lake {i}")
                node.execute_command("EMB", "e5", f"query: sunlit lake {i}")
    prev = counters()
    rows = []
    options = {"connection_lifetime": lifetime} if lifetime else {}
    async with await asyncio.start_server(pin, "127.0.0.1", 16400):
        proc = await asyncio.create_subprocess_exec(
            "ruby", "-I/client", "/connections.rb", json.dumps(options),
            stdout=asyncio.subprocess.PIPE, stdin=asyncio.subprocess.PIPE,
        )
        try:
            while line := await proc.stdout.readline():
                row = json.loads(line)
                now = counters()

                def diff(key):
                    return [n[key] - p[key] for n, p in zip(now, prev)]

                misses, hits = diff("cache_misses"), diff("cache_hits")
                counts = [a + b for a, b in zip(misses, hits)]
                assert sum(counts) == row["n"] * 2, counts
                assert not any(diff("total_errors")) and not any(diff("admission_refusals"))
                row.update(commands=counts, connections=opened, top_pct=round(100 * max(counts) / sum(counts), 2),
                           hits_pct=round(100 * sum(hits) / sum(counts), 2))
                print(row, flush=True)
                rows.append(row)
                prev = now
                proc.stdin.write(b"ok\n")
            assert await proc.wait() == 0 and len(rows) == 3 and not initial
        finally:
            if proc.returncode is None:
                proc.kill()
                await proc.wait()
    if lifetime == "adaptive":
        # Equal service times need not create new flows, even after scale-out.
        assert opened < 2 * sum(split), f"adaptive churn: {opened} sockets"
    elif lifetime:
        assert opened >= 2 * sum(split) and min(rows[-1]["commands"]) > 0, rows
    else:
        assert opened == sum(split)
        assert [bool(n) for n in rows[-1]["commands"]] == [bool(n) for n in split]
    return rows


@app.function(image=client_image, cpu=(20, 20), memory=32768, timeout=900, volumes={"/models": models})
def run(seed):
    prepare_models()
    with ExitStack() as stack:
        nodes = [stack.enter_context(server(PORT + i)) for i in range(5)]
        assert all(fields(c, "EMB.STATS")["cpu_capacity"] == 4 for c in nodes)
        results = []
        for i, split in enumerate(([30, 24, 20, 16, 10], [20] * 5, [25, 25, 25, 25, 0])):
            # Rotate arm order; six seconds accelerates only the timed control.
            arms = [None, 6, "adaptive"]
            for lifetime in arms[i:] + arms[:i]:
                print(f"split={split} lifetime={lifetime}", flush=True)
                rows = asyncio.run(replay(nodes, split, lifetime, seed + i))
                results.append(dict(split=split, seed=seed + i, lifetime=lifetime, rows=rows))
        return results


@app.local_entrypoint()
def main(seed: int = 648):
    print(json.dumps(run.remote(seed), indent=2))
