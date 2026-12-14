"""Verify the real Voxkite CLI against an Embedded Serve with local Qwen Q8."""

import argparse
import json
import math
import os
from pathlib import Path
import subprocess
import tempfile
import time
from urllib.error import HTTPError
from urllib.parse import urlsplit
from urllib.request import Request, urlopen

MODEL = "qwen3-embedding-0.6b-q8_0"
INPUTS = ["A small synthetic sentence.", "你好，世界。", "Another different test sentence."]


def request(base, path, token, data=None):
    headers = {"Content-Type": "application/json"}
    if token is not None:
        headers["Authorization"] = "Bearer " + token
    body = json.dumps(data).encode() if data is not None else b""
    try:
        response = urlopen(Request(base + path, headers=headers, data=body), timeout=40)
    except HTTPError as error:
        response = error
    with response:
        return response.status, json.load(response)


def child_servers(parent):
    out = subprocess.check_output(["ps", "-axo", "pid=,ppid=,comm="], text=True)
    servers = set()
    for line in out.splitlines():
        pid, ppid, name = line.split(maxsplit=2)
        if int(ppid) == parent and name.endswith("/llama-server"):
            servers.add(int(pid))
    return servers


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--url", required=True)
    parser.add_argument("--token-file", type=Path, required=True)
    parser.add_argument("--binary", required=True)
    parser.add_argument("--serve-pid", type=int, required=True)
    args = parser.parse_args()
    base = args.url.rstrip("/")
    if urlsplit(base).hostname not in {"127.0.0.1", "::1", "localhost"}:
        parser.error("URL must use loopback")
    tokens = json.loads(args.token_file.read_text())
    path = "/v1/embedding/encode"
    payload = {"model": MODEL, "profile": "raw-v1", "input": INPUTS}
    assert not child_servers(args.serve_pid)
    expectations = [
        (None, payload, 401, "UNAUTHENTICATED"),
        (tokens["inference"], payload | {"model": "absent-model"}, 404, "MODEL_NOT_FOUND"),
    ]
    for token, data, status, code in expectations:
        got, result = request(base, path, token, data)
        assert got == status and result["error"]["code"] == code, (got, result)
    assert not child_servers(args.serve_pid)
    status, result = request(base, f"/v1/models/{MODEL}/download", tokens["admin"])
    assert status == 403 and result["error"]["code"] == "FORBIDDEN", (status, result)

    with tempfile.TemporaryDirectory() as directory:
        fixture = Path(directory) / "input.json"
        fixture.write_text(json.dumps(INPUTS, ensure_ascii=False))

        def encode():
            started = time.monotonic()
            output = subprocess.check_output(
                [args.binary, "embed", "--endpoint", base, "--model", MODEL,
                 "--profile", "raw-v1", "--input-file", str(fixture)],
                text=True, timeout=45, env=os.environ | {"VOXKITE_TOKEN": tokens["inference"]},
            )
            doc = json.loads(output)
            vectors = doc["embeddings"]
            assert doc["model"] == MODEL and doc["profile"] == "raw-v1" and doc["dimensions"] == 1024
            assert doc["usage"] == {"prompt_tokens": 17, "total_tokens": 17}
            assert len(vectors) == len(INPUTS) and len({tuple(v) for v in vectors}) == len(INPUTS)
            assert all(len(v) == 1024 and abs(math.hypot(*v) - 1) < 1e-5 for v in vectors)
            print(json.dumps({"model": doc["model"], "version": doc["version"], "dimensions": doc["dimensions"],
                              "space": doc["vector_space_id"], "usage": doc["usage"], "first_values": vectors[0][:3],
                              "ms": round((time.monotonic() - started) * 1000)}))
            return doc

        cold = encode()
        pids = child_servers(args.serve_pid)
        assert len(pids) == 1
        assert encode() == cold and child_servers(args.serve_pid) == pids
        status, result = request(base, path, tokens["inference"], payload | {"dimensions": 256})
        assert status == 422 and result["error"]["code"] == "UNSUPPORTED", (status, result)
        status, result = request(base, f"/v1/models/{MODEL}/unload", tokens["admin"])
        assert status == 202 and result.get("operation_id"), (status, result)
        assert not child_servers(args.serve_pid)
        assert encode() == cold
        restarted = child_servers(args.serve_pid)
        assert len(restarted) == 1 and restarted.isdisjoint(pids)

    print("PASS: real CLI, auth, model and dimension rejection, download policy, reuse, unload and reload")


if __name__ == "__main__":
    main()
