"""Verify each pinned model using real Embedded and Worker HTTP calls."""

import argparse
import base64
import json
import math
from pathlib import Path
import secrets
import struct
import subprocess
import tempfile
import time
from urllib.request import urlopen

from serve_smoke import INPUTS, request
from worker_smoke import census, eventually, worker_tree


MODELS = {
    "qwen3-embedding-0.6b-q8_0": 1024,
    "qwen3-embedding-0.6b-q4_k_m": 1024,
    "embeddinggemma-300m-q8_0": 768,
}
PROFILES = ("raw-v1", "retrieval-query-v1", "retrieval-document-v1")


def verify(base, token, model, dimensions):
    path = "/v1/embedding/encode"
    spaces = {}
    for profile in PROFILES:
        payload = {"model": model, "profile": profile, "input": INPUTS}
        started = time.monotonic()
        status, result = request(base, path, token, payload)
        assert status == 200, (status, result)
        elapsed = 1000 * (time.monotonic() - started)
        assert result["model"] == model and result["profile"] == profile and result["dimensions"] == dimensions
        vectors = result["embeddings"]
        assert len(vectors) == len(INPUTS)
        assert all(len(row) == dimensions and abs(math.hypot(*row) - 1) < 1e-5 for row in vectors)
        tokens = result["usage"]["prompt_tokens"]
        assert tokens > 0 and tokens == result["usage"]["total_tokens"]
        status, singles = request(base, path, token, payload | {"input": [INPUTS[1]]})
        assert status == 200 and math.dist(vectors[1], singles["embeddings"][0]) < 1e-4, (status, model, profile)
        if profile == "raw-v1":
            status, compat = request(base, "/openai/v1/embeddings", token,
                                     {"model": model, "input": INPUTS, "encoding_format": "base64"})
            assert status == 200 and compat["usage"] == result["usage"], (status, compat)
            assert [row["index"] for row in compat["data"]] == list(range(len(INPUTS)))
            for row, native in zip(compat["data"], vectors, strict=True):
                assert base64.b64decode(row["embedding"], validate=True) == struct.pack(f"<{dimensions}f", *native)
        spaces[profile] = result["vector_space_id"]
        print(json.dumps(dict(model=model, profile=profile, dim=dimensions, tokens=tokens,
                              space=spaces[profile], ms=round(elapsed), first=vectors[0][:3])), flush=True)
    assert spaces["retrieval-query-v1"] == spaces["retrieval-document-v1"] != spaces["raw-v1"]
    status, result = request(base, path, token, payload | {"dimensions": 32})
    assert status == 422 and result["error"]["code"] == "UNSUPPORTED", (status, result)
    status, result = request(base, path, token, payload | {"input": [" a" * 1100]})
    assert status == 429 and result["error"]["code"] == "RESOURCE_EXHAUSTED", (status, result)
    return spaces


def run(args, work, mode, model, dimensions):
    import socket

    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    token = secrets.token_urlsafe(32)
    credentials = work / "tokens.json"
    credentials.touch(mode=0o600)
    credentials.write_text(json.dumps({"inference": token, "admin": secrets.token_urlsafe(32)}))
    cfg = work / "config.yaml"
    cfg.write_text(f"runtime: {{mode: {mode}}}\nembedding: {{enabled: true, model: {model}}}\n")
    cmd = [args.binaries / "voxkite", "serve", "--config", cfg, "--catalog", args.catalog,
           "--model-cache", args.store, "--worker-path", args.binaries / "voxkite-worker",
           "--host", "127.0.0.1", "--port", str(port), "--token-file", credentials]
    base = f"http://127.0.0.1:{port}"
    with (work / "serve.log").open("w+") as log:
        child = subprocess.Popen(cmd, stdout=log, stderr=log)
        try:
            def ready():
                assert child.poll() is None, child.returncode
                try:
                    with urlopen(base + "/readyz", timeout=1) as response:
                        return response.status == 200
                except OSError:
                    return False

            eventually(ready)
            result = verify(base, token, model, dimensions)
            if mode == "worker":
                pids = set(eventually(lambda: worker_tree(child.pid)))
            else:
                pids = {pid for pid, (parent, name) in census().items()
                        if parent == child.pid and name.endswith("llama-server")}
                assert len(pids) == 1
        except Exception:
            log.seek(0)
            print(log.read(), flush=True)
            raise
        finally:
            if child.poll() is None:
                child.terminate()
                try:
                    child.wait(timeout=20)
                except subprocess.TimeoutExpired:
                    child.kill()
                    child.wait()
                    raise
    assert child.returncode == 0
    eventually(lambda: not (pids & census().keys()))
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("binaries", "catalog", "store"):
        parser.add_argument("--" + name, type=Path, required=True)
    parser.add_argument("--model", choices=MODELS, action="append")
    args = parser.parse_args()
    seen = set()
    with tempfile.TemporaryDirectory(prefix="voxkite-embedding-matrix-") as directory:
        work = Path(directory)
        for model in args.model or MODELS:
            print("Embedded", model, flush=True)
            embedded = run(args, work, "embedded", model, MODELS[model])
            print("Worker", model, flush=True)
            assert run(args, work, "worker", model, MODELS[model]) == embedded
            assert embedded["raw-v1"] not in seen
            seen.add(embedded["raw-v1"])


if __name__ == "__main__":
    main()
