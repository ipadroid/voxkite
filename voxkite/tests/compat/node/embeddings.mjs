import assert from "node:assert/strict";
import { performance } from "node:perf_hooks";
import OpenAI from "openai";

const model = "qwen3-embedding-0.6b-q8_0";
const input = ["A small synthetic sentence.", "你好，世界。", "Another different test sentence."];
const client = new OpenAI({
  baseURL: process.env.VOXKITE_URL.replace(/\/$/, "") + "/openai/v1",
  apiKey: process.env.VOXKITE_TOKEN,
  timeout: 45000,
  maxRetries: 0,
});
const start = performance.now();
const { data: floats, response } = await client.embeddings
  .create({ model, input, encoding_format: "float" }).withResponse();
const encoded = await client.embeddings.create({ model, input, encoding_format: "base64" });
assert.equal(floats.object, "list");
assert.equal(floats.model, model);
assert.deepEqual(floats.data.map(({ index }) => index), [0, 1, 2]);
assert.deepEqual(floats.usage, { prompt_tokens: 17, total_tokens: 17 });
assert.deepEqual(encoded.usage, floats.usage);
for (const [index, item] of encoded.data.entries()) {
  assert.equal(item.object, "embedding");
  assert.equal(item.index, index);
  const bytes = Buffer.from(item.embedding, "base64");
  assert.equal(bytes.length, 4096);
  const vector = floats.data[index].embedding;
  assert.ok(Math.abs(Math.hypot(...vector) - 1) < 1e-5);
  for (let i = 0; i < 1024; i++) {
    assert.equal(bytes.readFloatLE(i * 4), Math.fround(vector[i]));
  }
}
assert.match(response.headers.get("x-voxkite-vector-space-id"), /^vxs1:/);
assert.ok(response.headers.get("x-voxkite-model-version"));
await assert.rejects(client.embeddings.create({ model, input: input[0], dimensions: 256 }),
  (error) => error.status === 422 && error.code === "unsupported_parameter");
console.log(`Node: 3 x 1024, 17 tokens, first=${floats.data[0].embedding.slice(0, 3)}, ${Math.round(performance.now()-start)}ms`);
