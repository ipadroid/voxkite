import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { basename } from "node:path";
import OpenAI, { toFile } from "openai";

function requireEnv(name) {
  const value = (process.env[name] ?? "").trim();
  assert(value.length > 0, `missing required environment variable: ${name}`);
  return value;
}

const rawURL = requireEnv("VOXKITE_SSE_URL").replace(/\/+$/, "");
const base = new URL(rawURL);
assert.equal(base.protocol, "http:");
assert(["127.0.0.1", "[::1]", "localhost"].includes(base.hostname));
assert.equal(base.pathname, "/");

const tokenFile = requireEnv("VOXKITE_SSE_TOKEN_FILE");
const wavFile = requireEnv("VOXKITE_SSE_WAV");
const token = JSON.parse(await readFile(tokenFile, "utf8")).inference;
assert(token, "missing inference token in VOXKITE_SSE_TOKEN_FILE");
const wav = await readFile(wavFile);

const client = new OpenAI({
  baseURL: new URL("/openai/v1", base).href,
  apiKey: token,
  maxRetries: 0,
  timeout: 60_000,
});

const started = performance.now();
let firstDeltaMs = null;
const deltas = [];
const doneTexts = [];

const stream = await client.audio.transcriptions.create({
  file: await toFile(wav, basename(wavFile), { type: "audio/wav" }),
  model: "zipformer-streaming-zh-en",
  stream: true,
});

for await (const event of stream) {
  if (event.type === "transcript.text.delta") {
    if (event.delta) {
      if (firstDeltaMs === null) {
        firstDeltaMs = Math.round(performance.now() - started);
      }
      deltas.push(event.delta);
    }
  } else if (event.type === "transcript.text.done") {
    doneTexts.push(event.text);
  }
}

const totalMs = Math.round(performance.now() - started);
assert(deltas.length >= 2, `expected >= 2 non-empty deltas, got ${deltas.length}`);
assert.equal(doneTexts.length, 1, `expected 1 done event, got ${doneTexts.length}`);
assert(doneTexts[0].length > 0, "expected non-empty done text");
assert.equal(deltas.join(""), doneTexts[0], "assembled deltas must equal done text");

console.log(JSON.stringify({
  sdk: "node",
  model: "zipformer-streaming-zh-en",
  deltas: deltas.length,
  text_len: doneTexts[0].length,
  first_delta_ms: firstDeltaMs,
  total_ms: totalMs,
}));
