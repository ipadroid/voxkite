"""Verify managed Qwen3.5 in the actual macOS text and audio HTTP paths."""

import argparse
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from pathlib import Path
import secrets
import tempfile
from threading import Thread

from s06_02_native import check_result, free_port, ready, rewrite, running, transcribe

MODEL = "qwen3.5-0.8b-q4-k-m"


@contextmanager
def service(args, directory, label, timeout="25s", endpoint=""):
    base = f"http://127.0.0.1:{free_port()}"
    token = secrets.token_urlsafe(32)
    token_file = directory / f"{label}.json"
    token_file.touch(mode=0o600)
    token_file.write_text(json.dumps({"inference": token, "admin": secrets.token_urlsafe(32)}))
    cfg = directory / f"{label}.yaml"
    cfg.write_text(f"""
runtime: {{mode: embedded}}
text:
  cleanup:
    enabled: true
    provider: llamacpp
    model: {MODEL}
    endpoint: {json.dumps(endpoint)}
    timeout: {timeout}
    threads: 4
    ctx_size: 2048
    temperature: 0.0
""")
    log = directory / f"{label}.log"
    command = [args.binary, "serve", "--config", cfg, "--model-cache", args.store,
               "--catalog", Path(__file__).resolve().parents[2] / "models/catalog.json",
               "--token-file", token_file, "--host", "127.0.0.1", "--port", base.rsplit(":", 1)[1]]
    with running(command, log) as process:
        try:
            ready(base + "/readyz", process)
            yield base, token
        except Exception:
            print(log.read_text())
            raise
    assert process.returncode == 0


@contextmanager
def flips_negation():
    class Handler(BaseHTTPRequestHandler):
        def do_POST(self):
            self.rfile.read(int(self.headers["Content-Length"]))
            self.server.calls += 1
            body = json.dumps({"choices": [{"message": {"content": "Restart the service."},
                                            "finish_reason": "stop"}]}).encode()
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_):
            pass

    with ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        server.calls = 0
        thread = Thread(target=server.serve_forever)
        thread.start()
        try:
            yield server, f"http://127.0.0.1:{server.server_port}"
        finally:
            server.shutdown()
            thread.join()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    parser.add_argument("--store", type=Path, required=True)
    parser.add_argument("--wav", type=Path, required=True)
    args = parser.parse_args()
    audio = args.wav.read_bytes()
    sentence = "今天 天气 很 好"
    with tempfile.TemporaryDirectory() as tmp:
        work = Path(tmp)
        with service(args, work, "managed") as address:
            simple = rewrite(*address, sentence)
            smart = transcribe(*address, audio, "zh")
            assert check_result(simple, sentence), simple
            assert check_result(smart), smart
            print("real Rewrite", json.dumps(simple, ensure_ascii=False))
            print("real Smart", json.dumps(smart, ensure_ascii=False))
        with service(args, work, "timeout", timeout="1ms") as address:
            timed = rewrite(*address, sentence)
            assert not check_result(timed, sentence), timed
            assert timed["ms"] < 3000, timed
            print("managed timeout", json.dumps(timed, ensure_ascii=False))
        with flips_negation() as (backend, endpoint):
            with service(args, work, "protection", endpoint=endpoint) as address:
                protected = rewrite(*address, "DON’T restart the service")
                assert not check_result(protected, "DON’T restart the service"), protected
                assert any("negation" in warning for warning in protected["warnings"]), protected
                assert backend.calls == 1
                assessment = transcribe(*address, audio, "zh", mode="raw", purpose="assessment")
                assert assessment["http"] == 200 and assessment["purpose"] == "assessment", assessment
                assert assessment["raw_text"] and assessment["selected_text"] == assessment["raw_text"]
                assert not assessment.get("rewritten_text") and backend.calls == 1, assessment
                print("forced guard and assessment", json.dumps([protected, assessment], ensure_ascii=False))


if __name__ == "__main__":
    main()
