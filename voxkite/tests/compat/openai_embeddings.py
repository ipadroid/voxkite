"""Exercise the pinned Python OpenAI SDK against a real Voxkite Qwen server."""

import math
import os
import struct
import time

from openai import OpenAI, UnprocessableEntityError

MODEL = "qwen3-embedding-0.6b-q8_0"
INPUT = ["A small synthetic sentence.", "你好，世界。", "Another different test sentence."]


def main():
    with OpenAI(
        base_url=os.environ["VOXKITE_URL"].rstrip("/") + "/openai/v1",
        api_key=os.environ["VOXKITE_TOKEN"], timeout=45, max_retries=0,
    ) as client:
        start = time.monotonic()
        response = client.embeddings.with_raw_response.create(
            model=MODEL, input=INPUT, encoding_format="float",
        )
        result = response.parse()
        encoded = client.embeddings.create(model=MODEL, input=INPUT)
        assert result.model == MODEL and result.object == "list"
        assert [item.index for item in result.data] == [0, 1, 2]
        assert result.usage.prompt_tokens == result.usage.total_tokens == 17
        assert encoded.usage == result.usage
        for floats, default in zip(result.data, encoded.data, strict=True):
            assert floats.object == "embedding" and len(floats.embedding) == 1024
            assert abs(math.hypot(*floats.embedding) - 1) < 1e-5
            packed = struct.pack("<1024f", *floats.embedding)
            assert list(struct.unpack("<1024f", packed)) == default.embedding
        assert response.headers["X-Voxkite-Vector-Space-ID"].startswith("vxs1:")
        assert response.headers["X-Voxkite-Model-Version"]
        try:
            client.embeddings.create(model=MODEL, input=INPUT[0], dimensions=256)
        except UnprocessableEntityError as error:
            assert error.code == "unsupported_parameter", error.code
        else:
            raise AssertionError("unsupported dimension was accepted")
        print(f"Python: 3 x 1024, 17 tokens, first={result.data[0].embedding[:3]}, {time.monotonic()-start:.3f}s")


if __name__ == "__main__":
    main()
