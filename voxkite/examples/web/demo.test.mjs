import test from 'node:test';
import assert from 'node:assert/strict';
import { createDemo } from './demo.mjs';

const deferred = () => { let resolve, reject; const promise = new Promise((a, b) => { resolve = a; reject = b; }); return { promise, resolve, reject }; };
const tick = () => new Promise(resolve => setImmediate(resolve));
function setup(startRecording) {
  const elements = Object.fromEntries(['form', 'token', 'model', 'start', 'finish', 'cancel', 'status', 'output'].map(id => [id, { value: '', textContent: '', disabled: false, listeners: {}, addEventListener(type, fn) { this.listeners[type] = fn; }, fire(type) { this.listeners[type]?.({ preventDefault() {} }); } }]));
  const window = { listeners: {}, addEventListener(type, fn) { this.listeners[type] = fn; }, fire(type) { this.listeners[type](); } };
  elements.model.value = 'sensevoice-int8'; elements.token.value = 'secret';
  createDemo({ elements, window, startRecording });
  return { e: elements, window };
}
function handle() { const result = deferred(); let finishes = 0, cancels = 0; return { result: result.promise, resolve: result.resolve, reject: result.reject, finish() { finishes++; }, cancel() { cancels++; }, get finishes() { return finishes; }, get cancels() { return cancels; } }; }

test('connection cancellation rejects late handle and preserves newer session', async () => {
  const first = deferred(), second = deferred(); let calls = 0, signal;
  const { e } = setup(args => { signal = args.signal; assert.equal(args.token, 'secret'); return ++calls === 1 ? first.promise : second.promise; });
  e.start.fire('click'); assert.equal(e.token.value, ''); assert.equal(e.start.disabled, true); assert.equal(e.finish.disabled, true); assert.equal(e.cancel.disabled, false);
  e.start.fire('click'); assert.equal(calls, 1); e.cancel.fire('click'); assert.equal(signal.aborted, true);
  e.token.value = 'secret'; e.start.fire('click'); const current = handle(); second.resolve(current); await tick();
  const late = handle(); first.resolve(late); await tick(); assert.equal(late.cancels, 1); assert.equal(e.finish.disabled, false);
  late.resolve({ type: 'session.completed', payload: { raw_text: 'old' } }); await tick(); assert.notEqual(e.output.textContent, 'old');
});

test('finish, cancellation, remote errors and pagehide', async () => {
  const handles = []; const { e, window } = setup(() => { const h = handle(); handles.push(h); return Promise.resolve(h); });
  e.start.fire('click'); await tick(); e.finish.fire('click'); e.finish.fire('click'); assert.equal(handles[0].finishes, 1); assert.equal(e.finish.disabled, true);
  e.cancel.fire('click'); assert.equal(handles[0].cancels, 1); handles[0].resolve({ type: 'session.completed', payload: { raw_text: 'ignored' } }); await tick(); assert.equal(e.output.textContent, '');
  e.token.value = 'secret'; e.start.fire('click'); await tick(); handles[1].reject(new Error('secret')); await tick(); assert.equal(e.status.textContent, '录音失败。'); assert.equal(e.start.disabled, false);
  e.token.value = 'secret'; e.start.fire('click'); await tick(); window.fire('pagehide'); assert.equal(handles[2].cancels, 1);
});

test('missing credentials do not start a recording', () => {
  let calls = 0;
  const { e } = setup(() => { calls++; return Promise.resolve(handle()); });
  e.token.value = ' ';
  e.start.fire('click');
  e.token.value = 'secret';
  e.model.value = ' ';
  e.start.fire('click');
  assert.equal(calls, 0);
  assert.equal(e.start.disabled, false);
  assert.equal(e.status.textContent, '请填写模型和 inference 令牌。');
});

test('a server cancellation displays the canceled state', async () => {
  const h = handle();
  const { e } = setup(() => Promise.resolve(h));
  e.start.fire('click');
  await tick();
  h.resolve({ type: 'session.canceled', payload: {} });
  await tick();
  assert.equal(e.status.textContent, '已取消。');
  assert.equal(e.start.disabled, false);
});

test('completed raw text is rendered as text and form submission is prevented', async () => {
  const h = handle(); const { e } = setup(() => Promise.resolve(h)); let prevented = false;
  e.form.listeners.submit({ preventDefault() { prevented = true; } }); assert.equal(prevented, true);
  e.start.fire('click'); await tick(); h.resolve({ type: 'session.completed', payload: { raw_text: '  <b>原文</b>\n' } }); await tick();
  assert.equal(e.output.textContent, '  <b>原文</b>\n'); assert.match(e.status.textContent, /完成（模型 sensevoice-int8，耗时/); assert.equal(e.start.disabled, false);
});

test('optional panels reuse the in-memory token and release replaced TTS audio', async () => {
  const ids = ['wavFile', 'wavFileName', 'wavModel', 'wavLanguage', 'wavMode', 'wavPurpose', 'wavTranscribe', 'wavStatus', 'wavRaw', 'wavSelected', 'wavWarnings', 'ttsText', 'ttsModel', 'ttsVoice', 'ttsSpeed', 'ttsSubmit', 'ttsStatus', 'ttsAudio', 'rewriteTextInput', 'rewriteMode', 'rewriteStyle', 'rewriteSubmit', 'rewriteStatus', 'rewriteRaw', 'rewriteNormalized', 'rewriteSelected', 'rewriteWarnings', 'embeddingModel', 'embeddingProfile', 'embeddingDimensions', 'embeddingInput', 'embeddingSubmit', 'embeddingStatus', 'embeddingSummary', 'embeddingFull', 'checkConnection', 'connectionStatus', 'clearToken', 'tokenStatus'];
  const elements = Object.fromEntries(['form', 'token', 'model', 'start', 'finish', 'cancel', 'status', 'output', ...ids].map(id => [id, { value: '', textContent: '', disabled: false, hidden: false, src: '', files: [], listeners: {}, addEventListener(type, fn) { this.listeners[type] = fn; }, fire(type) { this.listeners[type]?.({ preventDefault() {} }); }, removeAttribute() {} }]));
  const window = { listeners: {}, addEventListener(type, fn) { this.listeners[type] = fn; } };
  elements.model.value = 'mock-asr'; elements.token.value = 'secret';
  elements.wavModel.value = 'mock-asr'; elements.wavLanguage.value = 'auto'; elements.wavMode.value = 'raw'; elements.wavPurpose.value = 'general';
  elements.wavFile.files = [{ name: 'a.wav', size: 4 }];
  elements.ttsText.value = '你好'; elements.ttsModel.value = 'kokoro-int8-multi-lang-v1_1'; elements.ttsVoice.value = 'af_maple'; elements.ttsSpeed.value = '';
  elements.rewriteTextInput.value = '今天 天气 很好'; elements.rewriteMode.value = 'smart'; elements.rewriteStyle.value = '';
  elements.embeddingModel.value = 'qwen3-embedding-0.6b-q8_0'; elements.embeddingProfile.value = 'raw-v1'; elements.embeddingDimensions.value = ''; elements.embeddingInput.value = '你好';
  const seenTokens = [];
  let releases = 0;
  createDemo({
    elements, window, urlApi: undefined,
    startRecording: () => Promise.resolve(handle()),
    fetchHealth: async () => ({ healthz: true, readyz: true }),
    transcribeWav: async args => { seenTokens.push(args.token); assert.equal(args.file.name, 'a.wav'); return { raw_text: '你好', selected_text: '你好', warnings: [] }; },
    synthesizeSpeech: async args => { seenTokens.push(args.token); return { url: `blob:${seenTokens.length}`, blob: { size: 9 }, released: false, release() { releases++; } }; },
    rewriteText: async args => { seenTokens.push(args.token); return { raw_text: '今天 天气 很好', normalized_text: '今天 天气 很好', selected_text: '今天天气很好。', warnings: ['rewriter failed: UNAVAILABLE'] }; },
    encodeEmbedding: async args => { seenTokens.push(args.token); return { model: 'm', version: 'v', vector_space_id: 'vxs1:x', profile: 'raw-v1', dimensions: 2, embeddings: [[0.5, 0.25]] }; },
  });
  await tick(); await tick();
  assert.match(elements.connectionStatus.textContent, /连接正常/);
  elements.wavTranscribe.fire('click'); await tick();
  assert.equal(elements.token.value, '');
  assert.equal(elements.wavRaw.textContent, '你好');
  elements.ttsSubmit.fire('click'); await tick();
  assert.equal(elements.ttsAudio.src.startsWith('blob:'), true);
  elements.ttsSubmit.fire('click'); await tick();
  assert.equal(releases, 1);
  elements.rewriteSubmit.fire('click'); await tick();
  assert.equal(elements.rewriteSelected.textContent, '今天天气很好。');
  assert.match(elements.rewriteStatus.textContent, /warnings/);
  elements.embeddingSubmit.fire('click'); await tick();
  assert.match(elements.embeddingSummary.textContent, /vxs1:x/);
  assert.match(elements.embeddingFull.textContent, /vector_space_id/);
  assert.deepEqual(seenTokens, ['secret', 'secret', 'secret', 'secret', 'secret']);
  window.listeners.pagehide();
  assert.equal(releases, 2);
});

test('refreshModels fills selects and defaults, and the LLM panel runs the selected model', async () => {
  const ids = ['form', 'token', 'model', 'start', 'finish', 'cancel', 'status', 'output', 'clearToken', 'tokenStatus', 'checkConnection', 'connectionStatus', 'refreshModels', 'modelsStatus', 'wavModel', 'ttsModel', 'ttsVoice', 'embeddingModel', 'llmModel', 'llmPrompt', 'llmSubmit', 'llmStatus', 'llmOutput'];
  const makeSelect = () => ({
    value: '', textContent: '', disabled: false, options: [], listeners: {},
    addEventListener(type, fn) { this.listeners[type] = fn; },
    fire(type) { this.listeners[type]?.({ preventDefault() {} }); },
    replaceChildren(...opts) { this.options = opts; this.value = opts[0]?.value ?? ''; },
  });
  const elements = Object.fromEntries(ids.map(id => [id, ['model', 'wavModel', 'ttsModel', 'ttsVoice', 'embeddingModel', 'llmModel'].includes(id) ? makeSelect() : { value: '', textContent: '', disabled: false, listeners: {}, addEventListener(type, fn) { this.listeners[type] = fn; }, fire(type) { this.listeners[type]?.({ preventDefault() {} }); } }]));
  const window = { listeners: {}, addEventListener(type, fn) { this.listeners[type] = fn; }, fire(type) { this.listeners[type](); } };
  elements.token.value = 'secret';
  elements.llmPrompt.value = '你是谁？';
  let llmArgs = null;
  createDemo({
    elements, window,
    startRecording: () => Promise.resolve(handle()),
    fetchHealth: async () => ({ healthz: true, readyz: true }),
    fetchDemoModels: async ({ token }) => {
      assert.equal(token, 'secret');
      return {
        asr: [{ id: 'sensevoice-int8', default: true }, { id: 'parakeet-tdt-0.6b-v3-int8' }],
        tts: [{ id: 'kokoro-int8-multi-lang-v1_1', default: true, voices: ['af_maple', 'zf_001'] }],
        embedding: [{ id: 'qwen3-embedding-0.6b-q8_0' }, { id: 'embeddinggemma-300m-q8_0', default: true }],
        llm: [{ id: 'qwen3-0.6b-q4-k-m' }, { id: 'qwen3.5-0.8b-q4-k-m', default: true }],
      };
    },
    generateLLM: async args => { llmArgs = args; return { model: args.model, text: '我是 <b>Qwen</b>。' }; },
  });
  await tick();
  elements.refreshModels.fire('click');
  await tick(); await tick();
  assert.deepEqual(elements.model.options.map(o => o.value), ['sensevoice-int8', 'parakeet-tdt-0.6b-v3-int8']);
  assert.equal(elements.wavModel.value, 'sensevoice-int8');
  assert.equal(elements.embeddingModel.value, 'embeddinggemma-300m-q8_0');
  assert.equal(elements.llmModel.value, 'qwen3.5-0.8b-q4-k-m');
  assert.deepEqual(elements.ttsVoice.options.map(o => o.value), ['af_maple', 'zf_001']);
  assert.match(elements.modelsStatus.textContent, /ASR 2/);
  elements.llmModel.value = 'qwen3-0.6b-q4-k-m';
  elements.llmSubmit.fire('click');
  await tick(); await tick();
  assert.equal(llmArgs.model, 'qwen3-0.6b-q4-k-m');
  assert.equal(llmArgs.prompt, '你是谁？');
  assert.equal(elements.llmOutput.textContent, '我是 <b>Qwen</b>。');
  assert.match(elements.llmStatus.textContent, /模型 qwen3-0\.6b-q4-k-m，耗时/);
});
