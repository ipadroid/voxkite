import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import OpenAI, { toFile } from "openai";

const [url, tokenFile, wavFile, mode] = process.argv.slice(2);
const base = new URL(url);
assert(["127.0.0.1", "[::1]", "localhost"].includes(base.hostname));
assert(["embedded", "worker"].includes(mode));
const token = JSON.parse(await readFile(tokenFile, "utf8")).inference;
assert(token);
const settings = {
  baseURL: new URL("/openai/v1", base).href,
  apiKey: token,
  maxRetries: 0,
  timeout: 60_000,
};
const client = new OpenAI(settings);

async function expectError(call, status, code) {
  await assert.rejects(call, (error) =>
    error instanceof OpenAI.APIError && error.status === status &&
    error.code === code && Boolean(error.headers?.get("x-request-id")));
  console.log(JSON.stringify({ status, code }));
}

const models = await client.models.list();
assert(models.data.some(({ id }) => id === "sensevoice-int8"));
const model = await client.models.retrieve("sensevoice-int8");
assert.deepEqual([model.id, model.object, model.owned_by], ["sensevoice-int8", "model", "voxkite"]);
await expectError(() => client.models.retrieve("voxkite-missing-model"), 404, "model_not_found");
const unauthorized = new OpenAI({ ...settings, apiKey: "invalid" });
await expectError(() => unauthorized.models.list(), 401, "invalid_api_key");

const wav = await readFile(wavFile);
const started = performance.now();
const transcript = await client.audio.transcriptions.create({
  file: await toFile(wav, "fixture.wav", { type: "audio/wav" }),
  model: model.id,
  language: "zh",
});
assert.equal(transcript.text, "今天天气很好。");
console.log(JSON.stringify({ model: model.id, text: transcript.text, ms: Math.round(performance.now() - started) }));

const speech = { model: "kokoro-int8-multi-lang-v1_1", voice: "af_maple", input: "The train leaves at nine." };
await expectError(() => client.audio.speech.create(speech), 422, "unsupported_parameter");
speech.response_format = "wav";
if (mode === "worker") {
  await expectError(() => client.audio.speech.create(speech), 422, "unsupported_parameter");
} else {
  const started = performance.now();
  const response = await client.audio.speech.create(speech);
  assert.equal(response.headers.get("content-type"), "audio/wav");
  const audio = Buffer.from(await response.arrayBuffer());
  assert(audio.length > 44);
  assert.equal(audio.toString("ascii", 0, 4), "RIFF");
  assert.equal(audio.toString("ascii", 8, 12), "WAVE");
  assert.equal(audio.readUInt16LE(22), 1);
  assert.equal(audio.readUInt32LE(24), 24000);
  assert.equal(audio.readUInt16LE(34), 16);
  assert.equal(audio.readUInt32LE(40), audio.length - 44);
  assert(audio.subarray(44).some((byte) => byte !== 0));
  console.log(JSON.stringify({ wav_bytes: audio.length, ms: Math.round(performance.now() - started) }));
}
