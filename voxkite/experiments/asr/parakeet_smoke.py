"""Exercise explicitly installed Parakeet through native CLI and HTTP."""

import argparse
from concurrent.futures import ThreadPoolExecutor
import json
import os
from pathlib import Path
import secrets
import subprocess
import sys
import tempfile
import time

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "llm"))
from s06_02_native import free_port, ready, running, transcribe


PARAKEET = "parakeet-tdt-0.6b-v3-int8"
SENSEVOICE = "sensevoice-int8"


def run(args, directory, mode):
    config = directory / f"{mode}.yaml"
    creds = directory / "credentials.json"
    creds.touch(mode=0o600)
    token = secrets.token_urlsafe(32)
    creds.write_text(json.dumps({"inference": token, "admin": secrets.token_urlsafe(32)}))
    config.write_text(f"runtime: {{mode: {mode}}}\nmodels: {{local_parakeet: true}}\nasr: {{itn: false}}\n")
    env = ["--catalog", args.catalog, "--model-cache", args.store, "--config", config]
    wav = args.wav.read_bytes()
    if mode == "embedded":
        output = subprocess.check_output([args.binaries / "voxkite", "transcribe", args.wav, *env,
                                          "--model", PARAKEET, "--language", "en", "--purpose",
                                          "assessment", "--format", "json"], text=True, timeout=30)
        doc = json.loads(output)
        assert not doc.get("synthetic", False) and doc["transcript"]["raw_text"], doc
        print("CLI", doc["transcript"]["raw_text"], flush=True)

    port = free_port()
    base = f"http://127.0.0.1:{port}"
    command = [args.binaries / "voxkite", "serve", *env, "--worker-path", args.binaries / "voxkite-worker",
               "--host", "127.0.0.1", "--port", str(port), "--token-file", creds]
    log = directory / f"{mode}.log"
    with running(command, log) as process:
        try:
            ready(base + "/readyz", process)

            def recognize(model, lang="en", path="/v1/audio/transcriptions"):
                return transcribe(base, token, wav, lang, mode="raw", purpose="assessment", model=model, path=path)

            results = [recognize(model) for model in (SENSEVOICE, PARAKEET, PARAKEET, SENSEVOICE)]
            for result in results:
                assert result["http"] == 200 and result["purpose"] == "assessment", result
                assert result["raw_text"] and result["selected_text"] == result["raw_text"], result
                assert not result.get("rewritten_text"), result

            compat = recognize(PARAKEET, path="/openai/v1/audio/transcriptions")
            assert compat["http"] == 200 and compat["text"] == results[1]["raw_text"], compat
            invalid = recognize(PARAKEET, "fr")
            assert invalid["http"] == 422 and invalid["error"]["code"] == "UNSUPPORTED", invalid
            started = time.monotonic()
            with ThreadPoolExecutor(max_workers=2) as pool:
                mixed = list(pool.map(recognize, (PARAKEET, SENSEVOICE)))
            mixed_wall_ms = round(1000 * (time.monotonic() - started))
            assert [x.get("raw_text") for x in mixed] == [results[1]["raw_text"], results[0]["raw_text"]], mixed
            if args.sdk_test:
                subprocess.run([args.sdk_test, "-test.v", "-test.run", "^TestLocalParakeetSDK$"],
                               check=True, timeout=45, env=os.environ | {
                                   "VOXKITE_PARAKEET_SDK": "1", "VOXKITE_PARAKEET_URL": base,
                                   "VOXKITE_PARAKEET_TOKEN_FILE": str(creds),
                                   "VOXKITE_PARAKEET_WAV": str(args.wav),
                               })
            rss = subprocess.check_output(["ps", "-o", "rss=", "-p", str(process.pid)], text=True).strip()
            print(json.dumps({"mode": mode, "inputs": [SENSEVOICE, PARAKEET, PARAKEET, SENSEVOICE],
                              "raw": [x["raw_text"] for x in results],
                              "serial_ms": [x["ms"] for x in results],
                              "mixed_ms": [x["ms"] for x in mixed], "mixed_wall_ms": mixed_wall_ms,
                              "parent_rss_kib": int(rss), "unsupported": invalid["error"]["code"]}), flush=True)
        except Exception:
            print(log.read_text(), flush=True)
            raise
    assert process.returncode == 0


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("binaries", "catalog", "store", "wav"):
        parser.add_argument("--" + name, type=Path, required=True)
    parser.add_argument("--sdk-test", type=Path)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="voxkite-parakeet-") as tmp:
        for mode in ("embedded", "worker"):
            run(args, Path(tmp), mode)


if __name__ == "__main__":
    main()
