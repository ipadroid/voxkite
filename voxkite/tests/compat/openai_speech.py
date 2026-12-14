"""Verify OpenAI SDK speech against a local Voxkite Serve with TTS enabled."""

import argparse
from array import array
from io import BytesIO
import json
from pathlib import Path
import sys
import time
from urllib.parse import urlsplit
import wave

import httpx
from openai import APIStatusError, OpenAI

MODEL = "kokoro-int8-multi-lang-v1_1"
VOICE = "af_maple"
SHORT = "The train leaves at nine."
LONG = ("The train leaves at nine. Please bring your ticket. "
        "The next stop is by the river. The doors will open on your left. "
        "Thank you for riding with us.")


def expect_error(client, params, status, code):
    try:
        client.audio.speech.create(**params)
    except APIStatusError as error:
        assert (error.status_code, error.code) == (status, code), error
        assert error.response.headers.get("x-request-id")
    else:
        raise AssertionError(f"expected HTTP {status} {code}")
    print(json.dumps({"status": status, "code": code}))


def check_pcm(pcm):
    assert len(pcm) >= 2 and len(pcm) % 2 == 0
    samples = array("h")
    samples.frombytes(pcm)
    if sys.byteorder != "little":
        samples.byteswap()
    peak = max(map(abs, samples))
    assert peak > 100
    return {"samples": len(samples), "seconds": round(len(samples) / 24000, 3), "peak": peak}


def check_wav(data):
    with wave.open(BytesIO(data)) as audio:
        assert (audio.getframerate(), audio.getnchannels(), audio.getsampwidth()) == (24000, 1, 2)
        pcm = audio.readframes(audio.getnframes())
        assert len(pcm) == 2 * audio.getnframes()
        return check_pcm(pcm)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--url", required=True, help="local Serve URL without /openai/v1")
    parser.add_argument("--token-file", type=Path, required=True)
    parser.add_argument("--worker", action="store_true", help="assert Worker refuses TTS")
    args = parser.parse_args()
    base = args.url.rstrip("/")
    if urlsplit(base).hostname not in {"127.0.0.1", "::1", "localhost"}:
        parser.error("--url must be a loopback address")
    token = json.loads(args.token_file.read_text())["inference"]
    params = {"model": MODEL, "voice": VOICE, "input": SHORT}
    with OpenAI(base_url=base + "/openai/v1", api_key=token, max_retries=0, timeout=45) as client:
        if args.worker:
            expect_error(client, params | {"response_format": "wav"}, 422, "unsupported_parameter")
            return
        for fmt, source, content_type in [
            ("wav", SHORT, "audio/wav"),
            ("pcm", LONG, "application/octet-stream"),
        ]:
            start = time.monotonic()
            with client.audio.speech.with_streaming_response.create(
                **(params | {"input": source}), response_format=fmt, stream_format="audio",
            ) as response:
                assert response.headers["content-type"] == content_type
                data = response.read()
                assert len(data) == int(response.headers["content-length"])
            elapsed_ms = round((time.monotonic() - start) * 1000)
            details = check_wav(data) if fmt == "wav" else check_pcm(data)
            print(json.dumps({"format": fmt, "input": source, "bytes": len(data),
                              "ms": elapsed_ms, **details}))
        expect_error(client, params, 422, "unsupported_parameter")
        expect_error(client, params | {"response_format": "mp3"}, 422, "unsupported_parameter")
        expect_error(client, params | {"response_format": "wav", "voice": "alloy"}, 422, "unsupported_parameter")

    with httpx.Client(timeout=45, trust_env=False) as client:
        response = client.post(base + "/v1/audio/speech", json=params,
                               headers={"Authorization": "Bearer " + token})
        response.raise_for_status()
        assert response.headers["content-type"] == "audio/wav"
        print(json.dumps({"native_default": "wav", "bytes": len(response.content), **check_wav(response.content)}))
        response = client.post(base + "/openai/v1/audio/speech",
                               json=params | {"response_format": "wav"})
        assert response.status_code == 401
        assert response.json()["error"]["code"] == "invalid_api_key"
        print(json.dumps({"status": 401, "code": "invalid_api_key"}))


if __name__ == "__main__":
    main()
