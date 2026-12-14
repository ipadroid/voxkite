"""Exercise the production ASR, VAD and Qwen paths over local HTTP on macOS."""

import argparse
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import secrets
import socket
import subprocess
import tempfile
from threading import Thread
import time
from urllib.error import HTTPError, URLError
from urllib.parse import urlsplit
from urllib.request import Request, urlopen


HERE = Path(__file__).resolve().parent
MODEL = "sensevoice-int8"


def free_port():
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        return listener.getsockname()[1]


@contextmanager
def running(args, log_path):
    with log_path.open("wb") as log:
        process = subprocess.Popen(args, stdout=log, stderr=subprocess.STDOUT)
        try:
            yield process
        finally:
            if process.poll() is None:
                process.terminate()
                try:
                    process.wait(timeout=15)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()
                    raise RuntimeError(f"forced process cleanup: {log_path}")


def ready(url, process=None):
    deadline = time.monotonic() + 45
    while time.monotonic() < deadline:
        if process is not None and process.poll() is not None:
            raise RuntimeError(f"process exited {process.returncode} before {url} was ready")
        try:
            with urlopen(url, timeout=1) as response:
                if response.status == 200:
                    return
        except (URLError, TimeoutError):
            time.sleep(0.2)
    raise RuntimeError(f"readiness timeout: {url}")


def send(base, path, token, data, content_type):
    headers = {"Authorization": "Bearer " + token, "Content-Type": content_type}
    start = time.monotonic()
    try:
        response = urlopen(Request(base + path, data=data, headers=headers), timeout=35)
    except HTTPError as error:
        response = error
    with response:
        body = json.load(response)
        return {"http": response.status, "ms": round((time.monotonic() - start) * 1000), **body}


def transcribe(base, token, audio, language, mode="smart", purpose="general",
               model=MODEL, path="/v1/audio/transcriptions"):
    boundary = secrets.token_hex(16)
    fields = dict(model=model, language=language)
    if path.startswith("/openai/"):
        fields["response_format"] = "json"
    else:
        fields.update(mode=mode, purpose=purpose, response_format="voxkite_verbose")
    form = b"".join(
        f'--{boundary}\r\nContent-Disposition: form-data; name="{key}"\r\n\r\n{value}\r\n'.encode()
        for key, value in fields.items()
    )
    form += (
        f'--{boundary}\r\nContent-Disposition: form-data; name="file"; filename="sample.wav"\r\n'
        'Content-Type: audio/wav\r\n\r\n'
    ).encode() + audio + f"\r\n--{boundary}--\r\n".encode()
    return send(base, path, token, form,
                f"multipart/form-data; boundary={boundary}")


def rewrite(base, token, text):
    return send(base, "/v1/text/rewrite", token,
                json.dumps({"text": text, "mode": "smart"}).encode(), "application/json")


def speech_audio(sample, work):
    aiff = work / "utterance.aiff"
    wav = work / "utterance.wav"
    voice = {"zh": "Tingting", "en": "Samantha"}[sample["language"]]
    subprocess.run(["say", "-v", voice, "-o", aiff, sample["input"]], check=True, timeout=15)
    subprocess.run(["ffmpeg", "-v", "error", "-y", "-i", aiff, "-af", "apad=pad_dur=0.35",
                    "-ac", "1", "-ar", "16000", "-c:a", "pcm_s16le", wav],
                   check=True, timeout=15)
    return wav.read_bytes()


@contextmanager
def serve(args, mode, endpoint, timeout, work, label):
    port = free_port()
    base = f"http://127.0.0.1:{port}"
    token = secrets.token_urlsafe(32)
    creds = work / "credentials.json"
    creds.write_text(json.dumps({"inference": token, "admin": secrets.token_urlsafe(32)}))
    creds.chmod(0o600)
    config = work / "serve.yaml"
    config.write_text(f"""
asr: {{provider: sherpa, model: {MODEL}, device: cpu, threads: 2, language: auto, itn: true}}
vad: {{provider: silero, threads: 1}}
text:
  cleanup:
    enabled: true
    provider: llamacpp
    endpoint: {json.dumps(endpoint)}
    timeout: {timeout}
    temperature: 0.0
    api_key_env: {json.dumps(args.api_key_env)}
""")
    command = [args.binaries / "voxkite", "serve", "--runtime", mode,
               "--worker-path", args.binaries / "voxkite-worker", "--config", config,
               "--catalog", HERE.parents[1] / "models/catalog.json", "--model-cache", args.store,
               "--host", "127.0.0.1", "--port", str(port), "--token-file", creds]
    log = args.output / f"{mode}-{label}.log"
    with running(command, log) as process:
        try:
            ready(base + "/readyz", process)
            yield base, token
        except Exception:
            print(f"Serve log: {log}", flush=True)
            raise
    if process.returncode != 0:
        raise RuntimeError(f"unclean {mode} exit {process.returncode}: {log}")


@contextmanager
def failing_provider():
    class Handler(BaseHTTPRequestHandler):
        def do_POST(self):
            self.rfile.read(int(self.headers["Content-Length"]))
            if self.server.delay:
                time.sleep(3)
                return
            self.send_error(503, "synthetic-upstream-private-detail")

        def log_message(self, *_):
            pass

    with ThreadingHTTPServer(("127.0.0.1", 0), Handler) as server:
        server.delay = False
        thread = Thread(target=server.serve_forever)
        thread.start()
        try:
            yield server, f"http://127.0.0.1:{server.server_port}"
        finally:
            server.shutdown()
            thread.join()


def check_result(result, original=None):
    assert result["http"] == 200 and result.get("raw_text"), result
    if original is not None:
        assert result["raw_text"] == original, result
    if result.get("rewritten_text"):
        assert result["selected_text"] == result["rewritten_text"], result
        return True
    assert result.get("warnings") and result["selected_text"] == result["raw_text"], result
    return False


def local_endpoint(value):
    try:
        url = urlsplit(value)
        port = url.port
    except ValueError as error:
        raise argparse.ArgumentTypeError("invalid llama-server endpoint") from error
    if (url.scheme != "http" or url.hostname != "127.0.0.1" or not port
            or url.username is not None or url.path not in ("", "/")
            or url.query or url.fragment):
        raise argparse.ArgumentTypeError("use http://127.0.0.1:<port> for llama-server")
    return f"http://127.0.0.1:{port}"


def record(output, mode, scenario, kind, result, sample):
    row = dict(id=sample["id"], mode=mode, scenario=scenario, kind=kind,
               input=sample["input"], result=result)
    output.write(json.dumps(row, ensure_ascii=False) + "\n")
    output.flush()


def exercise(args, endpoint, work, output):
    ready(endpoint + "/health")
    samples = [json.loads(line) for line in (HERE / "fixtures/s06-02-acceptance.jsonl").read_text().splitlines()]
    assert len(samples) == 20 and len({sample["id"] for sample in samples}) == 20
    audio = {sample["id"]: speech_audio(sample, work) for sample in samples}

    for mode in ("embedded", "worker"):
        success = {"smart": 0, "rewrite": 0}
        with serve(args, mode, endpoint, "20s", work, "real") as (base, token):
            for sample in samples:
                raw = audio[sample["id"]]
                for kind, result, original in (
                    ("smart", transcribe(base, token, raw, sample["language"]), None),
                    ("rewrite", rewrite(base, token, sample["input"]), sample["input"]),
                ):
                    record(output, mode, "real", kind, result, sample)
                    success[kind] += check_result(result, original)
            sample = samples[0]
            assessment = transcribe(base, token, audio[sample["id"]], sample["language"],
                                    mode="raw", purpose="assessment")
            record(output, mode, "assessment", "raw", assessment, sample)
            assert assessment["http"] == 200 and assessment["purpose"] == "assessment", assessment
            assert assessment["raw_text"] and assessment["selected_text"] == assessment["raw_text"], assessment
            assert not assessment.get("rewritten_text"), assessment

        assert all(success.values()), (mode, success)
        print(f"{mode}: accepted model output {success} across 20 inputs", flush=True)

        with failing_provider() as (provider, unavailable):
            with serve(args, mode, unavailable, "400ms", work, "faults") as (base, token):
                for scenario in ("upstream-503", "upstream-timeout"):
                    provider.delay = scenario == "upstream-timeout"
                    for kind, result, original in (
                        ("smart", transcribe(base, token, audio[sample["id"]], sample["language"]), None),
                        ("rewrite", rewrite(base, token, sample["input"]), sample["input"]),
                    ):
                        record(output, mode, scenario, kind, result, sample)
                        assert not check_result(result, original), result
                        assert "synthetic-upstream-private-detail" not in json.dumps(result), result
                        if provider.delay:
                            assert 300 <= result["ms"] < 2500, result
                bad = send(base, "/v1/text/rewrite", token, b"{}", "application/json")
                record(output, mode, "invalid-request", "rewrite", bad, sample)
                assert bad["http"] == 400 and bad["error"]["code"] == "INVALID_ARGUMENT", bad
        print(f"{mode}: HTTP 503 and timeout fallback, assessment/raw, HTTP 400 verified", flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binaries", type=Path, required=True)
    parser.add_argument("--store", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--endpoint", type=local_endpoint, help="running local llama-server root URL")
    parser.add_argument("--llama-server", type=Path)
    parser.add_argument("--gguf", type=Path)
    parser.add_argument("--api-key-env", default="")
    args = parser.parse_args()
    if not args.endpoint and not (args.llama_server and args.gguf):
        parser.error("provide --endpoint or both --llama-server and --gguf")
    if args.api_key_env and not os.environ.get(args.api_key_env):
        parser.error("--api-key-env names an unset or empty variable")
    args.output.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="voxkite-s0602-") as work:
        with (args.output / "results.jsonl").open("x", encoding="utf-8") as output:
            if args.endpoint:
                exercise(args, args.endpoint, Path(work), output)
            else:
                port = free_port()
                endpoint = f"http://127.0.0.1:{port}"
                command = [args.llama_server, "--host", "127.0.0.1", "--port", str(port),
                           "--reasoning", "off", "-c", "2048", "-t", "4", "-np", "1", "-ngl", "0",
                           "-m", args.gguf]
                with running(command, args.output / "llama.log") as process:
                    ready(endpoint + "/health", process)
                    exercise(args, endpoint, Path(work), output)


if __name__ == "__main__":
    main()
