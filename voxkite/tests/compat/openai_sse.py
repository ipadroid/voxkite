"""Verify OpenAI SDK incremental SSE transcription against a local Voxkite Serve."""

import json
import os
from pathlib import Path
import time
from urllib.parse import urlsplit

from openai import OpenAI


def require_env(name):
    value = os.environ.get(name, "").strip()
    if not value:
        raise RuntimeError(f"missing required environment variable: {name}")
    return value


def main():
    base = require_env("VOXKITE_SSE_URL").rstrip("/")
    parsed = urlsplit(base)
    if parsed.scheme != "http" or parsed.hostname not in {"127.0.0.1", "::1", "localhost"} or parsed.path:
        raise RuntimeError("VOXKITE_SSE_URL must be a loopback http://host:port URL without path")

    token_file = Path(require_env("VOXKITE_SSE_TOKEN_FILE"))
    wav_file = Path(require_env("VOXKITE_SSE_WAV"))
    token = json.loads(token_file.read_text(encoding="utf-8"))["inference"]
    if not token:
        raise RuntimeError("missing inference token in VOXKITE_SSE_TOKEN_FILE")
    wav_bytes = wav_file.read_bytes()

    started = time.monotonic()
    first_delta_ms = None
    deltas = []
    done_texts = []

    with OpenAI(base_url=base + "/openai/v1", api_key=token, max_retries=0, timeout=60) as sdk:
        stream = sdk.audio.transcriptions.create(
            file=(wav_file.name, wav_bytes, "audio/wav"),
            model="zipformer-streaming-zh-en",
            stream=True,
        )
        for event in stream:
            if event.type == "transcript.text.delta":
                if event.delta:
                    if first_delta_ms is None:
                        first_delta_ms = round((time.monotonic() - started) * 1000)
                    deltas.append(event.delta)
            elif event.type == "transcript.text.done":
                done_texts.append(event.text)

    total_ms = round((time.monotonic() - started) * 1000)
    assert len(deltas) >= 2, f"expected >= 2 non-empty deltas, got {len(deltas)}"
    assert len(done_texts) == 1, f"expected 1 done event, got {len(done_texts)}"
    assert done_texts[0], "expected non-empty done text"
    assert "".join(deltas) == done_texts[0], "assembled deltas must equal done text"

    print(json.dumps({
        "sdk": "python",
        "model": "zipformer-streaming-zh-en",
        "deltas": len(deltas),
        "text_len": len(done_texts[0]),
        "first_delta_ms": first_delta_ms,
        "total_ms": total_ms,
    }))


if __name__ == "__main__":
    main()
