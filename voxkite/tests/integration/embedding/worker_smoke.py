"""Exercise the macOS worker's real Qwen embedding, crash cleanup and restart."""

import argparse
import base64
import json
import math
import os
from pathlib import Path
import secrets
import signal
import socket
import struct
import subprocess
import tempfile
import time
from urllib.request import Request, urlopen

from serve_smoke import INPUTS, MODEL, request


def eventually(check, seconds=45):
    deadline = time.monotonic() + seconds
    while time.monotonic() < deadline:
        result = check()
        if result:
            return result
        time.sleep(0.15)
    raise AssertionError("timed out waiting for worker state")


def census():
    output = subprocess.check_output(["ps", "-axo", "pid=,ppid=,stat=,comm="], text=True)
    rows = [line.split(maxsplit=3) for line in output.splitlines()]
    return {int(pid): (int(parent), name) for pid, parent, status, name in rows if not status.startswith("Z")}


def worker_tree(parent):
    rows = census()
    for worker, (worker_parent, name) in rows.items():
        if worker_parent != parent or not name.endswith("voxkite-worker"):
            continue
        for owner, (owner_parent, name) in rows.items():
            if owner_parent != worker or not name.endswith("voxkite-worker"):
                continue
            for llama, (llama_parent, name) in rows.items():
                if llama_parent == owner and name.endswith("llama-server"):
                    return worker, owner, llama


def run(args, work):
    creds = work / "tokens.json"
    token = secrets.token_urlsafe(32)
    with os.fdopen(os.open(creds, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w") as file:
        json.dump({"inference": token, "admin": secrets.token_urlsafe(32)}, file)
    cfg = work / "serve.yaml"
    cfg.write_text("runtime:\n  mode: worker\nembedding:\n  enabled: true\n")
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        port = listener.getsockname()[1]
    base = f"http://127.0.0.1:{port}"
    command = [args.binaries / "voxkite", "serve", "--config", cfg, "--worker-path",
               args.binaries / "voxkite-worker", "--catalog", args.catalog, "--model-cache",
               args.store, "--host", "127.0.0.1", "--port", str(port), "--token-file", creds]
    with (work / "serve.log").open("w") as log:
        process = subprocess.Popen(command, stdout=log, stderr=log)
        try:
            exercise(process, base, token)
        except Exception:
            print((work / "serve.log").read_text())
            raise
        finally:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=20)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()
                    raise
    assert process.returncode == 0
    logged = (work / "serve.log").read_text()
    assert token not in logged and not any(text in logged for text in INPUTS)


def exercise(process, base, token):
    def ready():
        if process.poll() is not None:
            raise AssertionError(f"Serve exited ({process.returncode})")
        try:
            with urlopen(Request(base + "/readyz"), timeout=1) as response:
                return response.status == 200
        except OSError:
            return False

    eventually(ready)
    path = "/v1/embedding/encode"
    payload = {"model": MODEL, "profile": "raw-v1", "input": INPUTS}
    assert not worker_tree(process.pid)
    for key, data, want_status, want_code in [
        (None, payload, 401, "UNAUTHENTICATED"),
        (token, payload | {"model": "absent"}, 404, "MODEL_NOT_FOUND"),
        (token, payload | {"profile": "unsupported"}, 400, "INVALID_ARGUMENT"),
        (token, payload | {"input": ["a" * (128 * 1024)]}, 413, "RESOURCE_EXHAUSTED"),
    ]:
        status, result = request(base, path, key, data)
        assert status == want_status and result["error"]["code"] == want_code, (status, result)
    assert not worker_tree(process.pid)

    def encode():
        started = time.monotonic()
        status, result = request(base, path, token, payload)
        assert status == 200, (status, result)
        assert result["model"] == MODEL and result["profile"] == "raw-v1"
        assert result["dimensions"] == 1024 and len(result["embeddings"]) == 3
        assert result["usage"] == {"prompt_tokens": 17, "total_tokens": 17}
        assert all(abs(math.hypot(*v) - 1) < 1e-5 for v in result["embeddings"])
        print(f"Worker: 3x1024; 17 tokens; first={result['embeddings'][0][:3]}; {time.monotonic()-started:.3f}s")
        return result

    first = encode()
    tree = eventually(lambda: worker_tree(process.pid))
    assert encode() == first and worker_tree(process.pid) == tree
    status, result = request(base, "/openai/v1/embeddings", token,
                             {"model": MODEL, "input": INPUTS, "encoding_format": "base64"})
    assert status == 200 and result["usage"] == first["usage"], (status, result)
    assert [row["index"] for row in result["data"]] == [0, 1, 2]
    for row, vector in zip(result["data"], first["embeddings"], strict=True):
        assert base64.b64decode(row["embedding"]) == struct.pack("<1024f", *vector)
    status, error = request(base, path, token, payload | {"dimensions": 256})
    assert status == 422 and error["error"]["code"] == "UNSUPPORTED", (status, error)

    os.kill(tree[0], signal.SIGKILL)
    eventually(lambda: not (set(tree) & census().keys()))
    eventually(ready)
    assert encode() == first
    replacement = eventually(lambda: worker_tree(process.pid))
    assert set(tree).isdisjoint(replacement)

    process.terminate()
    process.wait(timeout=20)
    eventually(lambda: not (set(replacement) & census().keys()))
    print("PASS: negotiated stdio, route validation, worker restart and llama-server cleanup")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binaries", type=Path, required=True)
    parser.add_argument("--store", type=Path, required=True)
    parser.add_argument("--catalog", type=Path, required=True)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory() as temp:
        run(args, Path(temp))


if __name__ == "__main__":
    main()
