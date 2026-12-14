"""Run OpenAI SDK model discovery and WAV transcription against a local Voxkite Serve."""

import argparse
import json
from pathlib import Path
import time
from urllib.parse import urlsplit

import httpx
from openai import APIStatusError, OpenAI


def model_fields(model, language):
    return [("model", (None, model)), ("language", (None, language))]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--url", required=True, help="local Serve URL without /openai/v1")
    parser.add_argument("--token-file", type=Path, required=True)
    parser.add_argument("--wav", type=Path, required=True)
    parser.add_argument("--model", default="sensevoice-int8")
    parser.add_argument("--language", default="zh")
    args = parser.parse_args()
    base = args.url.rstrip("/")
    if urlsplit(base).hostname not in {"127.0.0.1", "::1", "localhost"}:
        parser.error("--url must be a loopback address")
    token = json.loads(args.token_file.read_text())["inference"]
    wav = args.wav.read_bytes()
    audio_part = ("file", ("sample.wav", wav, "audio/wav"))
    compat = base + "/openai/v1/audio/transcriptions"

    with OpenAI(base_url=base + "/openai/v1", api_key=token, max_retries=0, timeout=30) as sdk:
        listed = sdk.models.list().data
        assert args.model in {model.id for model in listed}
        model = sdk.models.retrieve(args.model)
        assert model.object == "model" and model.created == 0 and model.owned_by == "voxkite"
        print(json.dumps({"models": [item.id for item in listed], "selected": model.id}))
        try:
            sdk.models.retrieve("voxkite-missing-model")
        except APIStatusError as err:
            assert err.status_code == 404 and err.code == "model_not_found"
            assert err.type == "invalid_request_error" and err.param is None
            assert err.response.headers.get("x-request-id")
        else:
            raise AssertionError("missing model should return 404")
        params = {"file": audio_part[1], "model": model.id, "language": args.language}
        start = time.monotonic()
        result = sdk.audio.transcriptions.create(**params)
        print(json.dumps({"sdk": "json", "text": result.text,
                          "ms": round((time.monotonic() - start) * 1000)}, ensure_ascii=False))
        assert result.text.strip()
        assert sdk.audio.transcriptions.create(**params, response_format="text", stream=False) == result.text

        try:
            sdk.audio.transcriptions.create(**params, stream=True)
        except APIStatusError as err:
            assert err.status_code == 400 and err.code == "unsupported_parameter"
            assert "use stream=false" in str(err)
        else:
            raise AssertionError("the streaming request should have failed")
        print("PASS: explicit stream=false and stream=true rejection")

        for extra, status in [({"prompt": "unsupported"}, 400),
                              ({"file": ("sample.wav", wav[:45], "audio/wav")}, 400)]:
            try:
                sdk.audio.transcriptions.create(**(params | extra))
            except APIStatusError as err:
                assert err.status_code == status, err.status_code
                assert err.code == "invalid_parameter" and err.type == "invalid_request_error"
            else:
                raise AssertionError("the SDK request should have failed")

    with httpx.Client(headers={"Authorization": "Bearer " + token}, timeout=30, trust_env=False) as client:
        model, language = model_fields(args.model, args.language)
        for position, parts in [("first", [audio_part, model, language]),
                                ("middle", [model, audio_part, language]),
                                ("last", [model, language, audio_part])]:
            response = client.post(compat, files=parts)
            response.raise_for_status()
            assert response.json() == {"text": result.text}
            print(json.dumps({"position": position, "status": response.status_code}))
        response = client.post(base + "/v1/audio/transcriptions",
                               files=[model, language, ("mode", (None, "raw")), audio_part])
        response.raise_for_status()
        assert response.json() == {"text": result.text}
        response = client.post(compat, headers={"Authorization": "Bearer invalid"},
                               files=[model, audio_part])
        assert response.status_code == 401
        assert response.json()["error"]["type"] == "authentication_error"
        native = client.get(base + "/v1/models")
        native.raise_for_status()
        assert args.model in {entry["id"] for entry in native.json()["models"]}
        print("PASS: JSON and text, all field orders, native raw parity, invalid requests and auth")


if __name__ == "__main__":
    main()
