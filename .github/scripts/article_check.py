"""Offline macOS article regression for make article-check. Only synthetic speech."""
import io
import json
import os
from pathlib import Path
import signal
import socket
import subprocess
import sys
import time
import tempfile
import wave

import httpx
from openai import OpenAI


MODEL = "parakeet-tdt-0.6b-v3-int8"
LINES = ["The sun was rising over the lake.", "We packed our books and walked to school."]
TEXT = " ".join(LINES)
ALIGN = "/v1/audio/alignments"
VERBOSE = ("response_format", "verbose_json")
WORD = ("timestamp_granularities[]", "word")
SEGMENT = ("timestamp_granularities[]", "segment")


def wav(pcm):
    data = io.BytesIO()
    with wave.open(data, "wb") as f:
        f.setparams((1, 2, 16000, 0, "NONE", "NONE"))
        f.writeframes(pcm)
    return data.getvalue()


def fixture(tmp):
    parts = []
    for line in LINES:
        subprocess.run(["say", "-v", "Samantha", "-r", "155", "-o", tmp / "line.aiff", line],
                       check=True, timeout=30)
        parts.append(subprocess.check_output([
            "ffmpeg", "-nostdin", "-v", "error", "-i", tmp / "line.aiff",
            "-ar", "16000", "-ac", "1", "-f", "s16le", "-"], timeout=30))
    gap = bytes(38400)
    pcm = parts[0] + gap + parts[1]
    (tmp / "article.wav").write_bytes(wav(pcm))
    return len(pcm) / 32000, (len(parts[0]) + len(gap) // 2) / 32000


def verify(tmp, port, duration, middle, bin_dir, mode):
    base = "http://127.0.0.1:" + port
    token = json.loads((tmp / (mode + ".json")).read_text())["inference"]
    audio = (tmp / "article.wav").read_bytes()
    with httpx.Client(base_url=base, trust_env=False, timeout=90) as client:
        def post(*extra, path="/v1/audio/transcriptions", model=MODEL,
                 status=200, data=audio, auth=True):
            fields = [("model", (None, model))] + [(k, (None, v)) for k, v in extra]
            fields.append(("file", ("sample.wav", data, "audio/wav")))
            headers = {"Authorization": "Bearer " + token} if auth else {}
            r = client.post(path, files=fields, headers=headers)
            assert r.status_code == status, (path, status, r.status_code)
            if status == 200:
                return r.json()
            assert "rising" not in r.text and "school" not in r.text

        old = post(("response_format", "voxkite_verbose"), ("mode", "raw"))
        assert "words" not in old and len(old["segments"]) == 2
        result = post(VERBOSE, WORD, SEGMENT)
        assert result["text"] == old["raw_text"] and len(result["segments"]) == 2
        assert abs(result["duration"] - duration) < 1e-6
        words = result["words"]
        assert [w["word"].lower() for w in words] == TEXT.lower().replace(".", "").split()
        last = 0
        for w in words:
            assert last <= w["start"] < w["end"] <= duration, (last, w)
            last = w["end"]
        assert words[6]["end"] < middle < words[7]["start"]
        aligned = post(("text", TEXT), path=ALIGN)
        assert aligned["matched_words"] == 15 and aligned["coverage"] == 1
        assert aligned["text"] == TEXT and len(aligned["sentences"]) == 2
        for item in aligned["words"] + aligned["sentences"]:
            assert item["start"] < item["end"]
            assert TEXT[item["start_char"]:item["end_char"]] == (item.get("word") or item["text"])
        for s, first, end in zip(aligned["sentences"], [0, 7], [6, 14]):
            assert s["start"] == words[first]["start"] and s["end"] == words[end]["end"]
        partial = post(("text", TEXT.replace("sun", "bright sun").replace("books", "maps")), path=ALIGN)
        assert [w["word"] for w in partial["words"] if w["start"] is w["end"] is None] == ["bright", "maps"]
        assert partial["coverage"] == 14 / 16
        print("15/15 words, sentence times", [(s["start"], s["end"]) for s in aligned["sentences"]],
              "partial coverage", partial["coverage"], flush=True)

        fallback = post(VERBOSE, model="sensevoice-int8")
        assert len(fallback["segments"]) == 2 and "words" not in fallback
        post(VERBOSE, WORD, model="sensevoice-int8", status=422)
        post(VERBOSE, WORD, model="sensevoice-int8", path="/openai/v1/audio/transcriptions", status=422)
        post(VERBOSE, WORD, WORD, status=400)
        post(WORD, status=400)
        post(VERBOSE, ("stream", "true"), path="/openai/v1/audio/transcriptions", status=400)
        post(("text", TEXT), path=ALIGN, auth=False, status=401)
        post(("text", "   "), path=ALIGN, status=400)
        post(("text", TEXT), path=ALIGN, model="sensevoice-int8", status=422)
        silent = post(("text", TEXT), path=ALIGN, data=wav(bytes(64000)))
        assert silent["coverage"] == 0 and len(silent["words"]) == 15
        assert all(w["start"] is w["end"] is None for w in silent["words"] + silent["sentences"])
        print("Silence, invalid requests, authorization and segment fallback passed", flush=True)

    with OpenAI(api_key=token, base_url=base + "/openai/v1", max_retries=0,
                http_client=httpx.Client(trust_env=False, timeout=90)) as sdk:
        answer = sdk.audio.transcriptions.create(
            file=("sample.wav", audio, "audio/wav"), model=MODEL, language="en",
            response_format="verbose_json", timestamp_granularities=["segment", "word"])
        assert len(answer.segments) == 2 and abs(answer.duration - duration) < 1e-6
        assert [w.model_dump() for w in answer.words] == words
        print("OpenAI Python SDK passed", flush=True)
    subprocess.run([bin_dir / "check-sdk", tmp, port, TEXT, mode], check=True, timeout=100)


def serve(tmp, mode, timing, bin_dir):
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        port = str(sock.getsockname()[1])
    credentials = tmp / (mode + ".json")
    store = Path(os.environ.get("VOXKITE_MODEL_CACHE",
                                Path.home() / "Library/Application Support/Voxkite/model-library/store"))
    args = [bin_dir / "voxkite", "serve", "--runtime", mode, "--host", "127.0.0.1", "--port", port,
            "--token-file", credentials, "--config", tmp / "config.yaml",
            "--catalog", Path("voxkite/models/catalog.json").resolve(), "--model-cache", store,
            "--asr-provider", "sherpa", "--vad-provider", "silero"]
    if mode == "worker":
        args.extend(["--worker-path", bin_dir / "voxkite-worker"])
    print("Checking", mode, flush=True)
    with (tmp / "service.log").open("wb") as log:
        server = subprocess.Popen(args, stdout=log, stderr=subprocess.STDOUT, start_new_session=True)
        try:
            deadline = time.monotonic() + 60
            while server.poll() is None and time.monotonic() < deadline:
                try:
                    if credentials.exists() and httpx.get("http://127.0.0.1:" + port + "/readyz",
                                                          timeout=1, trust_env=False).status_code == 200:
                        break
                except httpx.HTTPError:
                    pass
                time.sleep(0.2)
            else:
                raise RuntimeError("Check local Parakeet, Silero and SenseVoice installation")
            verify(tmp, port, *timing, bin_dir, mode)
        finally:
            if server.poll() is None:
                os.killpg(server.pid, signal.SIGINT)
                try:
                    server.wait(timeout=15)
                except subprocess.TimeoutExpired:
                    os.killpg(server.pid, signal.SIGKILL)
                    server.wait()
                    raise


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("Python assertions must be enabled")
    def terminate(signum, frame):
        raise SystemExit(128 + signum)

    for sig in (signal.SIGHUP, signal.SIGTERM):
        signal.signal(sig, terminate)
    with tempfile.TemporaryDirectory() as scratch:
        work = Path(scratch)
        (work / "config.yaml").write_text("models:\n  local_parakeet: true\n  parakeet_disable_itn: true\n")
        timing = fixture(work)
        for runtime in ("embedded", "worker"):
            serve(work, runtime, timing, Path(sys.argv[1]))
