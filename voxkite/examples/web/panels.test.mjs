import test from 'node:test';
import assert from 'node:assert/strict';
import {
  ApiError,
  describeApiError,
  encodeEmbedding,
  fetchDemoModels,
  fetchHealth,
  generateLLM,
  formatEmbeddingSummary,
  rewriteText,
  splitEmbeddingInput,
  synthesizeSpeech,
  transcribeWav,
} from './panels.mjs';

const origin = 'http://127.0.0.1:18080';

function jsonResponse(status, body) {
  return {
    ok: status >= 200 && status < 300,
    status,
    async json() { return body; },
    async text() { return JSON.stringify(body); },
    async blob() { return new Blob(['x'], { type: 'application/json' }); },
  };
}

function captureFetch(handler) {
  const calls = [];
  const fetchImpl = async (url, init) => {
    calls.push({ url: String(url), init });
    return handler(url, init);
  };
  return { calls, fetchImpl };
}

test('transcribeWav puts every field before the file and sends the bearer token', async () => {
  const { calls, fetchImpl } = captureFetch(async () => jsonResponse(200, {
    raw_text: '你好', selected_text: '你好', mode: 'raw', purpose: 'general', segments: [], warnings: [],
  }));
  const file = new Blob(['RIFF'], { type: 'audio/wav' });
  const result = await transcribeWav({
    token: 'tok', model: 'mock-asr', language: 'auto', mode: 'raw', purpose: 'general',
    file, fetchImpl, origin,
  });
  assert.equal(result.raw_text, '你好');
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, `${origin}/v1/audio/transcriptions`);
  assert.equal(calls[0].init.method, 'POST');
  assert.equal(calls[0].init.headers.Authorization, 'Bearer tok');
  assert.equal(calls[0].init.redirect, 'error');
  const form = calls[0].init.body;
  assert.deepEqual([...form.entries()].map(([k]) => k), ['model', 'language', 'response_format', 'mode', 'purpose', 'file']);
  assert.equal(form.get('model'), 'mock-asr');
  assert.equal(form.get('response_format'), 'voxkite_verbose');
});

test('transcribeWav surfaces backend code, status and a credential hint without a token', async () => {
  const { fetchImpl } = captureFetch(async () => jsonResponse(401, {
    error: { code: 'UNAUTHENTICATED', message: 'missing or invalid credentials' },
  }));
  await assert.rejects(
    transcribeWav({ token: 'zxq-token-value', model: 'm', file: new Blob(['x']), fetchImpl, origin }),
    err => {
      assert.ok(err instanceof ApiError);
      assert.equal(err.status, 401);
      assert.equal(err.code, 'UNAUTHENTICATED');
      assert.match(err.hint, /inference/);
      assert.doesNotMatch(`${err.message} ${err.hint}`, /zxq-token-value/);
      return true;
    },
  );
});

test('transcribeWav refuses to call the network without token, model or file', async () => {
  let calls = 0;
  const fetchImpl = async () => { calls++; return jsonResponse(200, {}); };
  await assert.rejects(transcribeWav({ token: '', model: 'm', file: new Blob(['x']), fetchImpl, origin }), /令牌/);
  await assert.rejects(transcribeWav({ token: 't', model: ' ', file: new Blob(['x']), fetchImpl, origin }), /模型/);
  await assert.rejects(transcribeWav({ token: 't', model: 'm', file: null, fetchImpl, origin }), /WAV/);
  assert.equal(calls, 0);
});

test('synthesizeSpeech sends the documented JSON body and releases the object URL once', async () => {
  const created = [], revoked = [];
  const urlApi = {
    createObjectURL(blob) { created.push(blob); return 'blob:fake-1'; },
    revokeObjectURL(url) { revoked.push(url); },
  };
  const blob = new Blob(['wav'], { type: 'audio/wav' });
  const { calls, fetchImpl } = captureFetch(async () => ({
    ok: true, status: 200,
    async blob() { return blob; },
    async json() { throw new Error('no json'); },
  }));
  const audio = await synthesizeSpeech({
    token: 'tok', input: '你好', model: 'kokoro-int8-multi-lang-v1_1', voice: 'af_maple',
    speed: 1.2, fetchImpl, urlApi, origin,
  });
  assert.equal(audio.url, 'blob:fake-1');
  assert.equal(audio.blob, blob);
  assert.equal(created.length, 1);
  assert.equal(calls[0].url, `${origin}/v1/audio/speech`);
  assert.deepEqual(JSON.parse(calls[0].init.body), {
    input: '你好', model: 'kokoro-int8-multi-lang-v1_1', voice: 'af_maple', speed: 1.2, response_format: 'wav',
  });
  audio.release();
  audio.release();
  assert.deepEqual(revoked, ['blob:fake-1']);
  assert.equal(audio.released, true);
});

test('synthesizeSpeech errors explain the tts.enabled switch and never leak the token', async () => {
  const { fetchImpl } = captureFetch(async () => jsonResponse(422, {
    error: { code: 'UNSUPPORTED', message: 'the request asks for an unsupported capability' },
  }));
  await assert.rejects(
    synthesizeSpeech({ token: 'sekret', input: 'hi', voice: 'af_maple', fetchImpl, urlApi: { createObjectURL: () => 'blob:x', revokeObjectURL() {} }, origin }),
    err => {
      assert.equal(err.status, 422);
      assert.match(err.hint, /tts\.enabled/);
      assert.doesNotMatch(`${err.message} ${err.hint}`, /sekret/);
      return true;
    },
  );
});

test('rewriteText sends only smart/rewrite payloads and maps 503 to the cleanup switch', async () => {
  const { calls, fetchImpl } = captureFetch(async () => jsonResponse(200, {
    raw_text: '今天 天气 很好', normalized_text: '今天 天气 很好', rewritten_text: '今天天气很好。',
    selected_text: '今天天气很好。', warnings: [],
  }));
  const out = await rewriteText({ token: 'tok', text: '今天 天气 很好', mode: 'rewrite', style: 'concise', fetchImpl, origin });
  assert.equal(out.selected_text, '今天天气很好。');
  assert.deepEqual(JSON.parse(calls[0].init.body), {
    text: '今天 天气 很好', mode: 'rewrite', style: 'concise', purpose: 'general',
  });

  const down = captureFetch(async () => jsonResponse(503, { error: { code: 'UNAVAILABLE', message: 'service unavailable' } }));
  await assert.rejects(
    rewriteText({ token: 'tok', text: 'x', mode: 'smart', fetchImpl: down.fetchImpl, origin }),
    err => { assert.equal(err.status, 503); assert.match(err.hint, /text\.cleanup\.enabled/); return true; },
  );
});

test('encodeEmbedding splits lines, omits empty dimensions and parses the vector space', async () => {
  const { calls, fetchImpl } = captureFetch(async () => jsonResponse(200, {
    model: 'qwen3-embedding-0.6b-q8_0', version: '370f', vector_space_id: 'vxs1:abc',
    profile: 'raw-v1', dimensions: 3, embeddings: [[0.1, -0.2, 0.3], [0.4, 0.5, 0.6]],
    usage: { prompt_tokens: 9, total_tokens: 9 },
  }));
  const inputs = splitEmbeddingInput(' 你好，世界。\n\nAnother sentence. \n');
  assert.deepEqual(inputs, ['你好，世界。', 'Another sentence.']);
  const out = await encodeEmbedding({
    token: 'tok', model: 'qwen3-embedding-0.6b-q8_0', input: inputs, profile: 'raw-v1', fetchImpl, origin,
  });
  assert.equal(out.vector_space_id, 'vxs1:abc');
  const body = JSON.parse(calls[0].init.body);
  assert.equal(body.model, 'qwen3-embedding-0.6b-q8_0');
  assert.equal(body.profile, 'raw-v1');
  assert.equal('dimensions' in body, false);
  assert.deepEqual(body.input, inputs);
  const withDims = captureFetch(async () => jsonResponse(200, { embeddings: [[1]] }));
  await encodeEmbedding({ token: 't', model: 'm', input: ['x'], dimensions: 8, fetchImpl: withDims.fetchImpl, origin });
  assert.equal(JSON.parse(withDims.calls[0].init.body).dimensions, 8);
});

test('encodeEmbedding 404 explains the embedding.enabled mount switch', async () => {
  const { fetchImpl } = captureFetch(async () => jsonResponse(404, { error: { code: 'MODEL_NOT_FOUND', message: 'no such endpoint' } }));
  await assert.rejects(
    encodeEmbedding({ token: 't', model: 'm', input: ['x'], fetchImpl, origin }),
    err => { assert.match(err.hint, /embedding\.enabled/); return true; },
  );
});

test('formatEmbeddingSummary shows dimension, space id and a small sample only', () => {
  const text = formatEmbeddingSummary({
    model: 'qwen3-embedding-0.6b-q8_0', version: '370f', vector_space_id: 'vxs1:abc',
    profile: 'raw-v1', dimensions: 1024,
    embeddings: [[-0.042732444, 0.1, 0.2, 0.3, 0.4]],
    usage: { prompt_tokens: 17, total_tokens: 17 },
  });
  assert.match(text, /1024/);
  assert.match(text, /vxs1:abc/);
  assert.match(text, /-0\.042732/);
  assert.doesNotMatch(text, /0\.4/);
});

test('fetchHealth reports healthz and readyz without credentials', async () => {
  const seen = [];
  const fetchImpl = async url => {
    seen.push(String(url));
    return { ok: !String(url).endsWith('/readyz'), status: String(url).endsWith('/readyz') ? 503 : 200, async json() { return {}; } };
  };
  const health = await fetchHealth({ fetchImpl, origin });
  assert.equal(health.healthz, true);
  assert.equal(health.readyz, false);
  assert.deepEqual(seen, [`${origin}/healthz`, `${origin}/readyz`]);
});

test('fetchHealth with no arguments uses the global fetch and page origin', async () => {
  const original = globalThis.fetch;
  const seen = [];
  globalThis.fetch = async url => { seen.push(String(url)); return { ok: true, status: 200 }; };
  try {
    const health = await fetchHealth();
    assert.deepEqual(health, { healthz: true, readyz: true });
    assert.equal(seen.length, 2);
  } finally {
    globalThis.fetch = original;
  }
});

test('describeApiError covers forbidden origins and missing models distinctly', () => {
  assert.match(describeApiError(403, 'FORBIDDEN', 'transcribe'), /allowed_origins/);
  assert.match(describeApiError(404, 'MODEL_NOT_FOUND', 'transcribe'), /models pull/);
  assert.match(describeApiError(401, 'UNAUTHENTICATED', 'speech'), /inference/);
});

test('panel and demo sources never persist tokens to web storage', async () => {
  const { readFile } = await import('node:fs/promises');
  for (const name of ['panels.mjs', 'demo.mjs']) {
    const source = await readFile(new URL(`./${name}`, import.meta.url), 'utf8');
    assert.doesNotMatch(source, /localStorage|sessionStorage|document\.cookie/);
  }
});

test('fetchDemoModels sends inference bearer on a same-origin GET and maps 503', async () => {
  const { calls, fetchImpl } = captureFetch(async () => jsonResponse(200, {
    asr: [{ id: 'sensevoice-int8', default: true }], tts: [], embedding: [], llm: [{ id: 'qwen3-0.6b-q4-k-m' }],
  }));
  const out = await fetchDemoModels({ token: 'tok', fetchImpl, origin });
  assert.equal(out.asr[0].id, 'sensevoice-int8');
  assert.equal(calls[0].url, `${origin}/v1/demo/models`);
  assert.equal(calls[0].init.method, 'GET');
  assert.equal(calls[0].init.headers.Authorization, 'Bearer tok');
  await assert.rejects(fetchDemoModels({ token: ' ', fetchImpl, origin }), /令牌/);
  const down = captureFetch(async () => jsonResponse(503, { error: { code: 'UNAVAILABLE', message: 'service unavailable' } }));
  await assert.rejects(
    fetchDemoModels({ token: 'tok', fetchImpl: down.fetchImpl, origin }),
    err => { assert.equal(err.status, 503); assert.match(err.hint, /不会下载/); return true; },
  );
});

test('generateLLM posts only model and prompt and maps model errors', async () => {
  const { calls, fetchImpl } = captureFetch(async () => jsonResponse(200, { model: 'qwen3.5-0.8b-q4-k-m', text: '你好，我是模型。' }));
  const out = await generateLLM({ token: 'tok', model: 'qwen3.5-0.8b-q4-k-m', prompt: '你是谁？', fetchImpl, origin });
  assert.equal(out.text, '你好，我是模型。');
  assert.equal(calls[0].url, `${origin}/v1/demo/llm/generate`);
  assert.deepEqual(JSON.parse(calls[0].init.body), { model: 'qwen3.5-0.8b-q4-k-m', prompt: '你是谁？' });
  await assert.rejects(generateLLM({ token: 'tok', model: ' ', prompt: 'x', fetchImpl, origin }), /模型/);
  await assert.rejects(generateLLM({ token: 'tok', model: 'm', prompt: ' ', fetchImpl, origin }), /prompt/);
  const missing = captureFetch(async () => jsonResponse(404, { error: { code: 'MODEL_NOT_FOUND', message: 'the model was not found' } }));
  await assert.rejects(
    generateLLM({ token: 'tok', model: 'm', prompt: 'x', fetchImpl: missing.fetchImpl, origin }),
    err => { assert.equal(err.status, 404); assert.match(err.hint, /不会自动下载/); return true; },
  );
});
