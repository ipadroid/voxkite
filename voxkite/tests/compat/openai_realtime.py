"""Run OpenAI SDK 1.109.1 manual-commit Realtime transcription against local Voxkite Serve."""

import asyncio
import base64
import json
import os
from pathlib import Path
from urllib.parse import urlsplit
import wave

from openai import AsyncOpenAI

MODEL = "zipformer-streaming-zh-en"
CHUNK_MS = 100
SAMPLE_RATE = 24000
CHUNK_BYTES = SAMPLE_RATE * 2 * CHUNK_MS // 1000  # 24kHz mono PCM16 = 4800 bytes / 100ms


def session_update_payload(rate: int = SAMPLE_RATE, language: str | None = None) -> dict:
    transcription: dict[str, str] = {"model": MODEL}
    if language is not None:
        transcription["language"] = language
    return {
        "type": "transcription",
        "audio": {
            "input": {
                "format": {"type": "audio/pcm", "rate": rate},
                "transcription": transcription,
                "turn_detection": None,
            }
        },
    }


def load_pcm24k(wav_path: Path) -> bytes:
    with wave.open(str(wav_path), "rb") as wf:
        if wf.getnchannels() != 1 or wf.getsampwidth() != 2 or wf.getframerate() != SAMPLE_RATE:
            raise ValueError("VOXKITE_WS_WAV must be 24kHz mono PCM16 WAV")
        pcm = wf.readframes(wf.getnframes())
    if not pcm:
        raise ValueError("VOXKITE_WS_WAV has no audio frames")
    return pcm


def ws_base_from_http(http_url: str) -> tuple[str, str]:
    base = http_url.rstrip("/")
    parsed = urlsplit(base)
    if parsed.hostname not in {"127.0.0.1", "::1", "localhost"}:
        raise ValueError("VOXKITE_WS_URL must be a loopback address")
    if parsed.path not in {"", "/"}:
        raise ValueError("VOXKITE_WS_URL must not include a path")
    scheme = "wss" if parsed.scheme == "https" else "ws"
    return base, f"{scheme}://{parsed.netloc}/openai/v1"


async def run_transcription_round(client: AsyncOpenAI, pcm: bytes) -> dict:
    deltas: list[str] = []
    committed_item_id: str | None = None
    completed_event = None
    completed_count = 0

    async with client.realtime.connect(
        model=MODEL,
        extra_query={"intent": "transcription"},
    ) as conn:
        created = await conn.recv()
        assert created.type == "session.created", f"unexpected event: {created.type}"

        await conn.session.update(session=session_update_payload())
        updated = await conn.recv()
        assert updated.type == "session.updated", f"unexpected event: {updated.type}"

        for offset in range(0, len(pcm), CHUNK_BYTES):
            b64 = base64.b64encode(pcm[offset : offset + CHUNK_BYTES]).decode("ascii")
            await conn.input_audio_buffer.append(audio=b64)
            # 按 2 倍速发送，避免突发压满 embedded 队列
            await asyncio.sleep(CHUNK_MS / 2000.0)

        await conn.input_audio_buffer.commit()

        async for event in conn:
            if event.type == "input_audio_buffer.committed":
                committed_item_id = event.item_id
                assert committed_item_id
            elif event.type == "conversation.item.input_audio_transcription.delta":
                assert committed_item_id and event.item_id == committed_item_id
                assert event.content_index == 0
                assert event.delta != ""
                deltas.append(event.delta)
            elif event.type == "conversation.item.input_audio_transcription.completed":
                assert committed_item_id and event.item_id == committed_item_id
                assert event.content_index == 0
                assert event.usage is not None and event.usage.type == "duration"
                assert event.usage.seconds > 0
                completed_count += 1
                completed_event = event
            elif event.type == "error":
                raise AssertionError(f"unexpected server error: {event.error.code}")

    assert completed_count == 1 and completed_event is not None, f"completed_count={completed_count}"
    assert len(deltas) >= 2, f"expected >=2 non-empty deltas, got {len(deltas)}"
    assert "".join(deltas) == completed_event.transcript
    assert completed_event.transcript.strip() != ""
    return {
        "deltas": len(deltas),
        "transcript_chars": len(completed_event.transcript),
        "duration_s": completed_event.usage.seconds,
    }


async def run_error_check(client: AsyncOpenAI) -> str:
    async with client.realtime.connect(
        model=MODEL,
        extra_query={"intent": "transcription"},
    ) as conn:
        created = await conn.recv()
        assert created.type == "session.created"
        await conn.send({"type": "session.update", "session": session_update_payload(rate=16000)})
        err_ev = await conn.recv()
        assert err_ev.type == "error", f"expected error event, got {err_ev.type}"
        return str(err_ev.error.code)


async def run_explicit_language_rejection_check(client: AsyncOpenAI) -> str:
    async with client.realtime.connect(
        model=MODEL,
        extra_query={"intent": "transcription"},
    ) as conn:
        created = await conn.recv()
        assert created.type == "session.created"
        await conn.send({"type": "session.update", "session": session_update_payload(language="zh")})
        ev = await conn.recv()
        assert ev.type == "error", f"expected error event for explicit zh, got {ev.type}"
        return str(ev.error.code)


async def run_disconnect_recovery(client: AsyncOpenAI, pcm: bytes) -> dict:
    # 先建立连接并在未 commit 时主动断开
    async with client.realtime.connect(
        model=MODEL,
        extra_query={"intent": "transcription"},
    ) as conn:
        created = await conn.recv()
        assert created.type == "session.created"
        await conn.session.update(session=session_update_payload())
        updated = await conn.recv()
        assert updated.type == "session.updated"
        b64 = base64.b64encode(pcm[:CHUNK_BYTES]).decode("ascii")
        await conn.input_audio_buffer.append(audio=b64)
        await asyncio.sleep(0.05)

    # 断开后新连接应可正常完成完整转写
    return await run_transcription_round(client, pcm)


async def main() -> None:
    http_url = os.environ["VOXKITE_WS_URL"]
    token_file = Path(os.environ["VOXKITE_WS_TOKEN_FILE"])
    wav_path = Path(os.environ["VOXKITE_WS_WAV"])

    base_http, base_ws = ws_base_from_http(http_url)
    token = json.loads(token_file.read_text())["inference"]
    pcm = load_pcm24k(wav_path)

    client = AsyncOpenAI(
        api_key=token,
        base_url=base_http + "/openai/v1",
        websocket_base_url=base_ws,
        max_retries=0,
        timeout=30,
    )
    try:
        first = await run_transcription_round(client, pcm)
        rate_err = await run_error_check(client)
        lang_err = await run_explicit_language_rejection_check(client)
        recovered = await run_disconnect_recovery(client, pcm)
        print(
            json.dumps(
                {
                    "round1": first,
                    "rate_16k_rejected": rate_err,
                    "explicit_zh_rejected": lang_err,
                    "recovered": recovered,
                }
            )
        )
    finally:
        await client.close()


if __name__ == "__main__":
    asyncio.run(main())
