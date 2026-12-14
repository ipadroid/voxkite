"""Exercise macOS Worker-owned Qwen3.5 and the native Smart/Rewrite routes."""

import argparse
import json
import os
from pathlib import Path
import secrets
import signal
import subprocess
import tempfile
import time

from s06_02_native import check_result, free_port, ready, rewrite, running, transcribe


def processes():
    rows = subprocess.check_output(["ps", "-axo", "pid=,ppid=,stat=,comm="], text=True)
    for row in rows.splitlines():
        pid, parent, status, command = row.split(maxsplit=3)
        if not status.startswith("Z"):
            yield int(pid), int(parent), command


def owned_tree(server):
    rows = list(processes())
    for pid, parent, command in rows:
        if parent == server and command.endswith("/voxkite-worker"):
            for owner, owner_parent, owner_cmd in rows:
                if owner_parent == pid and owner_cmd.endswith("/voxkite-worker"):
                    for model, model_parent, model_cmd in rows:
                        if model_parent == owner and model_cmd.endswith("/llama-server"):
                            return pid, owner, model


def retired(old):
    end = time.monotonic() + 15
    while time.monotonic() < end:
        if not old.intersection(pid for pid, _, _ in processes()):
            return
        time.sleep(0.1)
    raise AssertionError("model owner or process still running")


def run(args, work, timeout):
    normal = timeout != "1ms"
    token = secrets.token_urlsafe(32)
    token_file = work / "tokens.json"
    token_file.touch(mode=0o600)
    token_file.write_text(json.dumps({"inference": token, "admin": secrets.token_urlsafe(32)}))
    cfg = work / "worker.yaml"
    cfg.write_text(f"""
runtime: {{mode: worker}}
text:
  cleanup:
    enabled: true
    provider: llamacpp
    model: qwen3.5-0.8b-q4-k-m
    timeout: {timeout}
    threads: 4
    ctx_size: 2048
    temperature: 0.0
""")
    port = free_port()
    base = f"http://127.0.0.1:{port}"
    command = [args.binaries / "voxkite", "serve", "--config", cfg, "--model-cache", args.store,
               "--catalog", args.catalog, "--worker-path", args.binaries / "voxkite-worker",
               "--token-file", token_file, "--host", "127.0.0.1", "--port", str(port)]
    log = work / "serve.log"
    sentence = "今天 天气 很 好"
    pids = set()
    with running(command, log) as server:
        try:
            ready(base + "/readyz", server)
            result = rewrite(base, token, sentence)
            assert check_result(result, sentence) is normal, result
            print(f"Worker Rewrite {timeout}: {json.dumps(result, ensure_ascii=False)}", flush=True)
            if normal:
                tree = owned_tree(server.pid)
                assert tree is not None
                pids.update(tree)
                smart = transcribe(base, token, args.wav.read_bytes(), "zh")
                assert check_result(smart) and owned_tree(server.pid) == tree, smart
                print("Worker Smart: " + json.dumps(smart, ensure_ascii=False), flush=True)
                os.kill(tree[1], signal.SIGSTOP)
                try:
                    os.kill(tree[0], signal.SIGKILL)
                    end = time.monotonic() + 1.5
                    while time.monotonic() < end:
                        workers = {pid for pid, parent, cmd in processes()
                                   if parent == server.pid and cmd.endswith("/voxkite-worker")}
                        assert not workers.difference({tree[0]}), "replacement started before cleanup"
                        time.sleep(0.025)
                    assert tree[2] in {pid for pid, _, _ in processes()}, "old model already gone"
                    assert not workers, "old Worker was not reaped"
                    print("Reaped Worker; no replacement during 1.5 s of held model cleanup", flush=True)
                finally:
                    os.kill(tree[1], signal.SIGCONT)
                retired(pids)
                ready(base + "/readyz", server)
                replacement = rewrite(base, token, sentence)
                assert check_result(replacement, sentence), replacement
                new = owned_tree(server.pid)
                assert new is not None and pids.isdisjoint(new)
                pids.update(new)
                print("Worker restart: " + json.dumps(replacement, ensure_ascii=False), flush=True)
        except Exception:
            print(log.read_text(), flush=True)
            raise
    assert server.returncode == 0
    retired(pids)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("binaries", "catalog", "store", "wav"):
        parser.add_argument("--" + name, type=Path, required=True)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="voxkite-worker-llm-") as tmp:
        for timeout in ("25s", "1ms"):
            run(args, Path(tmp), timeout)
