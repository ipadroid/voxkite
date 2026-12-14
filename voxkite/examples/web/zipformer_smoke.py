"""Opt-in Chrome smoke for a local native Zipformer demo service.

Pass a mono PCM16 WAV containing speech followed by at least 3 s of silence.
Chrome feeds the file through its microphone device and the real AudioWorklet.
"""
import argparse
import json
import time
from pathlib import Path
from urllib.parse import urlsplit
import wave

from playwright.sync_api import expect, sync_playwright


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--url", required=True, help="Loopback service origin")
    parser.add_argument("--credentials", required=True, type=Path)
    parser.add_argument("--wav", required=True, type=Path)
    parser.add_argument("--model", default="zipformer-streaming-zh-en")
    parser.add_argument("--segments", type=int, default=1)
    args = parser.parse_args()
    origin = urlsplit(args.url)
    if origin.scheme != "http" or origin.hostname not in ("localhost", "127.0.0.1") or origin.path not in ("", "/"):
        parser.error("--url must be the loopback HTTP origin")
    with wave.open(str(args.wav), "rb") as wav:
        if (wav.getnchannels(), wav.getsampwidth(), wav.getframerate()) != (1, 2, 16000):
            parser.error("--wav must be mono PCM16 at 16 kHz")
        seconds = wav.getnframes() / 16000
    token = json.loads(args.credentials.read_text())["inference"]

    with sync_playwright() as playwright:
        browser = playwright.chromium.launch(channel="chrome", args=[
            "--use-fake-ui-for-media-stream", "--use-fake-device-for-media-stream",
            f"--use-file-for-fake-audio-capture={args.wav.resolve()}%noloop",
        ])
        try:
            page = browser.new_page()
            events = []

            def receive(frame):
                if isinstance(frame, str):
                    event = json.loads(frame)
                    events.append((time.monotonic(), event))

            page.on("websocket", lambda socket: socket.on("framereceived", receive))
            page.goto(args.url.rstrip("/") + "/demo/")
            page.locator("#token").fill(token)
            page.locator("#refreshModels").click()
            expect(page.locator(f'#model option[value="{args.model}"]')).to_have_count(1, timeout=10000)
            expect(page.locator(f'#wavModel option[value="{args.model}"]')).to_have_count(0)
            page.locator("#model").select_option(args.model)
            page.locator("#start").click()
            expect(page.locator("#status")).to_contain_text("正在录音", timeout=20000)
            deadline = time.monotonic() + seconds + 10
            finals = []
            while len(finals) < args.segments and time.monotonic() < deadline:
                page.wait_for_timeout(100)
                finals = [event["payload"]["text"] for _, event in events if event["type"] == "transcript.final"]
            assert len(finals) >= args.segments, (finals, page.locator("#status").inner_text())
            expect(page.locator("#liveTranscript")).to_contain_text("已确认片段：")

            created_at, created = next((when, event) for when, event in events if event["type"] == "session.created")
            assert created["payload"]["streaming"] == "true_streaming", created["payload"]
            partial_at, partial = next(
                (when, event) for when, event in events
                if event["type"] == "transcript.partial" and event["payload"]["text"].strip()
            )
            assert all(text.strip() for text in finals)
            assert not any(event["type"] == "session.completed" for _, event in events)
            page.locator("#finish").click()
            expect(page.locator("#status")).to_contain_text("完成", timeout=20000)
            transcript = page.locator("#output").inner_text()
            assert all(text in transcript for text in finals), (finals, transcript)
            print(json.dumps({
                "streaming": created["payload"]["streaming"],
                "first_partial_seconds_after_created": round(partial_at - created_at, 3),
                "first_partial": partial["payload"]["text"], "final_before_finish": finals,
                "completed": transcript,
            }, ensure_ascii=False))
        finally:
            browser.close()


if __name__ == "__main__":
    main()
