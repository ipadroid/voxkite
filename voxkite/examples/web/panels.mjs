// Same-origin API helpers for the /demo/ panels.
//
// Every helper talks only to the page's own origin, sends the inference
// token (held in memory by the page) as a Bearer credential, and turns a
// backend error body into an ApiError whose hint explains how to enable
// the missing capability. Error text returned here is built from the
// fixed backend code/message only; it never contains the token, the
// request body text, or a local path.

export class ApiError extends Error {
  constructor(status, code, message, hint) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code || '';
    this.hint = hint || '';
  }
}

// describeApiError maps an HTTP status / backend code to a Chinese hint
// that names the configuration switch or file the operator must check.
// `feature` is one of: transcribe, speech, rewrite, embedding, health,
// llm, demoModels.
export function describeApiError(status, code, feature) {
  if (status === 401 || code === 'UNAUTHENTICATED') {
    return '令牌缺失或错误：请填写凭据文件（--token-file 指向的 credentials.json）里 inference 的值；页面只把令牌留在内存，刷新页面后需重新填写。';
  }
  if (status === 403 || code === 'FORBIDDEN') {
    return '来源或权限被拒绝：确认页面 origin 已原样写入配置的 server.allowed_origins（与浏览器地址的 scheme、host、port 完全一致），且使用 inference 令牌。';
  }
  if (code === 'MODEL_NOT_FOUND' && feature === 'embedding') {
    return 'Embedding 接口未挂载：需要在配置中设置 embedding.enabled: true 并选用已安装的 embedding 模型后重启服务。';
  }
  if (code === 'MODEL_NOT_FOUND' && feature === 'rewrite') {
    return 'Rewrite 接口未挂载：确认 text.cleanup.enabled 已开启并重启服务。';
  }
  if (status === 422 && feature === 'speech') {
    return 'TTS 未启用或没有可用合成模型：需要在配置中设置 tts.enabled: true（provider sherpa、model kokoro-int8-multi-lang-v1_1），先用 models pull 下载并 models verify 校验该模型后重启。';
  }
  if (status === 503 && feature === 'rewrite') {
    return 'Rewrite 未挂载或未就绪：需要在配置中设置 text.cleanup.enabled: true，选择已安装的 LLM 模型（默认 qwen3-0.6b-q4-k-m；macOS 上也可显式选已安装的 qwen3.5-0.8b-q4-k-m）后重启；模型缺失时先 models pull 并 models verify。';
  }
  if (status === 503 && feature === 'embedding') {
    return 'Embedding 未就绪：确认 embedding.enabled: true、所选 embedding 模型已 models pull 并 models verify，且 /readyz 可用后重试。';
  }
  if (feature === 'llm' && code === 'MODEL_NOT_FOUND') {
    return '该生成模型未安装或不支持：点“刷新模型列表”只会列出已安装模型；缺失时先用 models pull <id> 下载并 models verify 校验。页面不会自动下载或改用其它模型。';
  }
  if (feature === 'llm' && status === 503) {
    return '生成服务未就绪：确认已安装 llama.cpp 运行时与所选生成模型（models verify 通过）后重试；本机同时只运行一个生成模型，切换时会自动关闭上一个。';
  }
  if (feature === 'llm' && status === 504) {
    return '生成超时：模型首次载入可能较慢，请稍后对同一模型重试；问题过长时请缩短后重试。';
  }
  if (feature === 'demoModels' && status === 503) {
    return '模型列表不可用：服务目录不可用时请检查启动日志；下拉只列已安装模型，刷新不会下载任何模型。';
  }
  if (code === 'MODEL_NOT_FOUND') {
    return '模型不存在或未安装：先用 models list 查看 catalog 中的 id，用 models pull <id> 下载，再用 models verify 校验。mock 快速验证时 ASR 模型名是 mock-asr，不是识别结果。';
  }
  if (code === 'MODEL_NOT_READY') {
    return '模型尚未就绪：等待模型载入后重试，或检查服务日志里的模型错误码。';
  }
  if (status === 400 || code === 'INVALID_ARGUMENT') {
    return '请求参数不合法：检查模型名等字段；WAV 上传的表单字段必须全部排在 file 之前，file 必须是最后一个部分。';
  }
  if (status === 413) {
    return '音频或请求体超过服务器上限（server.max_upload_bytes / max_audio_duration）：请缩短音频后重试。';
  }
  if (status === 415 || code === 'UNSUPPORTED') {
    return '请求类型不受支持：确认 Content-Type 与接口要求一致（JSON 接口用 application/json，WAV 转写用 multipart/form-data）。';
  }
  if (status === 429) {
    return '服务器忙或资源耗尽：稍后重试。';
  }
  if (status === 503) {
    return '服务未就绪：检查 /readyz 与服务日志，确认模型已安装（models verify）且 runtime 已启动。';
  }
  if (status >= 500) {
    return '服务器内部错误：查看服务日志确认原因后重试，不要把页面错误码当作识别结果。';
  }
  return '请对照服务日志与用户手册的排障一节确认配置。';
}

function originOf(origin) {
  if (typeof origin === 'string' && origin !== '') return origin.replace(/\/$/, '');
  if (typeof location !== 'undefined' && location.origin) return location.origin;
  return '';
}

async function errorFromResponse(response, feature) {
  let code = '', message = '请求失败';
  try {
    const body = await response.json();
    const err = body?.error ?? body;
    if (typeof err?.code === 'string') code = err.code;
    if (typeof err?.message === 'string' && err.message !== '') message = err.message;
  } catch { /* Keep the fixed fallback message. */ }
  return new ApiError(response.status, code, message, describeApiError(response.status, code, feature));
}

async function requestJSON({ token, path, body, feature, fetchImpl, origin }) {
  let response;
  try {
    response = await (fetchImpl ?? fetch)(`${originOf(origin)}${path}`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
      redirect: 'error',
    });
  } catch {
    throw new ApiError(0, '', '无法连接到同源服务', '无法连接到同源服务：确认服务已启动且页面与 API 同源（不要用 file:// 或其它端口打开此页面）。');
  }
  if (!response.ok) throw await errorFromResponse(response, feature);
  try {
    return await response.json();
  } catch {
    throw new ApiError(response.status, 'BAD_RESPONSE', '响应不是 JSON', '服务器响应无法解析：请查看服务日志后重试。');
  }
}

function requireToken(token) {
  if (typeof token !== 'string' || token.trim() === '') {
    throw new Error('请先填写 inference 令牌（凭据文件里 inference 的值，只留在页面内存中）。');
  }
  return token.trim();
}

// transcribeWav uploads one WAV file. Form fields must precede the file
// part: the handler needs the model before audio starts streaming, and a
// field after the file is rejected.
export async function transcribeWav({
  token, model, language = 'auto', mode = 'raw', purpose = 'general',
  responseFormat = 'voxkite_verbose', file, fetchImpl, origin,
}) {
  const bearer = requireToken(token);
  if (typeof model !== 'string' || model.trim() === '') throw new Error('请选择 ASR 模型（点“刷新模型列表”加载已安装模型）。');
  if (!file) throw new Error('请选择一个 WAV 文件（RIFF、PCM16）。');
  const form = new FormData();
  form.append('model', model.trim());
  form.append('language', language || 'auto');
  form.append('response_format', responseFormat || 'voxkite_verbose');
  form.append('mode', mode || 'raw');
  form.append('purpose', purpose || 'general');
  // A File keeps its name; a bare Blob gets a neutral message.
  if (typeof File !== 'undefined' && file instanceof File) form.append('file', file);
  else form.append('file', file, 'audio.wav');

  let response;
  try {
    response = await (fetchImpl ?? fetch)(`${originOf(origin)}/v1/audio/transcriptions`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${bearer}` },
      body: form,
      redirect: 'error',
    });
  } catch {
    throw new ApiError(0, '', '无法连接到同源服务', '无法连接到同源服务：确认服务已启动且页面与 API 同源（不要用 file:// 或其它端口打开此页面）。');
  }
  if (!response.ok) throw await errorFromResponse(response, 'transcribe');
  try {
    return await response.json();
  } catch {
    throw new ApiError(response.status, 'BAD_RESPONSE', '响应不是 JSON', '服务器响应无法解析：请查看服务日志后重试。');
  }
}

// synthesizeSpeech returns a WAV blob plus an owned object URL. The
// caller must call release() (idempotent) when the audio is replaced or
// the page is left; the URL is never persisted anywhere.
export async function synthesizeSpeech({ token, input, model, voice, speed, fetchImpl, origin, urlApi }) {
  const bearer = requireToken(token);
  if (typeof input !== 'string' || input.trim() === '') throw new Error('请填写要合成的文本。');
  if (typeof voice !== 'string' || voice.trim() === '') throw new Error('请选择声线 voice（Kokoro 默认可用 af_maple）。');
  const body = { input, voice: voice.trim(), response_format: 'wav' };
  if (typeof model === 'string' && model.trim() !== '') body.model = model.trim();
  if (speed !== undefined && speed !== null && speed !== '') {
    const value = Number(speed);
    if (!Number.isFinite(value) || value < 0) throw new Error('speed 必须是非负数字（建议 0.5–2）。');
    body.speed = value;
  }

  let response;
  try {
    response = await (fetchImpl ?? fetch)(`${originOf(origin)}/v1/audio/speech`, {
      method: 'POST',
      headers: { Authorization: `Bearer ${bearer}`, 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
      redirect: 'error',
    });
  } catch {
    throw new ApiError(0, '', '无法连接到同源服务', '无法连接到同源服务：确认服务已启动且页面与 API 同源（不要用 file:// 或其它端口打开此页面）。');
  }
  if (!response.ok) throw await errorFromResponse(response, 'speech');
  const blob = await response.blob();
  const api = urlApi ?? URL;
  let released = false;
  const url = api.createObjectURL(blob);
  return {
    blob,
    url,
    get released() { return released; },
    release() {
      if (released) return;
      released = true;
      try { api.revokeObjectURL(url); } catch { /* Already released. */ }
    },
  };
}

export async function rewriteText({ token, text, mode = 'smart', style = '', purpose = 'general', fetchImpl, origin }) {
  const bearer = requireToken(token);
  if (typeof text !== 'string' || text.trim() === '') throw new Error('请填写要改写的原文。');
  if (mode !== 'smart' && mode !== 'rewrite') throw new Error('独立 Rewrite 接口只接受 mode=smart 或 mode=rewrite。');
  return requestJSON({
    token: bearer,
    path: '/v1/text/rewrite',
    body: { text, mode, style: style || '', purpose: purpose || 'general' },
    feature: 'rewrite',
    fetchImpl,
    origin,
  });
}

export function splitEmbeddingInput(text) {
  if (typeof text !== 'string') return [];
  return text.split(/\r?\n/).map(line => line.trim()).filter(line => line !== '');
}

export async function encodeEmbedding({ token, model, input, profile = 'raw-v1', dimensions, fetchImpl, origin }) {
  const bearer = requireToken(token);
  if (typeof model !== 'string' || model.trim() === '') throw new Error('请选择 embedding 模型（点“刷新模型列表”加载已安装模型）。');
  const inputs = Array.isArray(input) ? input.filter(s => typeof s === 'string' && s.trim() !== '') : splitEmbeddingInput(input);
  if (inputs.length === 0) throw new Error('请至少填写一行要编码的文本。');
  const body = { model: model.trim(), input: inputs, profile: profile || 'raw-v1' };
  if (dimensions !== undefined && dimensions !== null && dimensions !== '') {
    const value = Number(dimensions);
    if (!Number.isInteger(value) || value < 0) throw new Error('dimensions 必须是非负整数（留空表示模型原生维度）。');
    body.dimensions = value;
  }
  return requestJSON({ token: bearer, path: '/v1/embedding/encode', body, feature: 'embedding', fetchImpl, origin });
}

// formatEmbeddingSummary renders dimensions, vector-space id and a
// four-value sample of the first vector. The full response stays
// available separately in the page, but is never persisted.
export function formatEmbeddingSummary(result) {
  const lines = [];
  const model = typeof result?.model === 'string' ? result.model : '未知模型';
  const version = typeof result?.version === 'string' ? result.version : '';
  lines.push(`模型：${model}${version ? `（版本 ${version}）` : ''}`);
  if (typeof result?.vector_space_id === 'string') lines.push(`向量空间 ID：${result.vector_space_id}`);
  const count = Array.isArray(result?.embeddings) ? result.embeddings.length : 0;
  const dims = Number.isInteger(result?.dimensions) ? result.dimensions : (count > 0 && Array.isArray(result.embeddings[0]) ? result.embeddings[0].length : 0);
  lines.push(`维度：${dims}（共 ${count} 条向量）`);
  if (typeof result?.profile === 'string') lines.push(`配置（profile）：${result.profile}`);
  const first = count > 0 && Array.isArray(result.embeddings[0]) ? result.embeddings[0] : [];
  if (first.length > 0) {
    const sample = first.slice(0, 4).map(v => (typeof v === 'number' ? v.toFixed(6) : String(v))).join(', ');
    lines.push(`小样（第一条向量前 ${Math.min(4, first.length)} 个值）：${sample}`);
  }
  if (result?.usage && Number.isInteger(result.usage.prompt_tokens)) {
    lines.push(`token 用量：prompt_tokens=${result.usage.prompt_tokens}，total_tokens=${result.usage.total_tokens}`);
  }
  return lines.join('\n');
}

// fetchDemoModels loads the demo-only installed-model listing. It is a
// read-only same-origin GET with the inference token; nothing is downloaded.
export async function fetchDemoModels({ token, fetchImpl, origin } = {}) {
  const bearer = requireToken(token);
  let response;
  try {
    response = await (fetchImpl ?? fetch)(`${originOf(origin)}/v1/demo/models`, {
      method: 'GET',
      headers: { Authorization: `Bearer ${bearer}` },
      redirect: 'error',
    });
  } catch {
    throw new ApiError(0, '', '无法连接到同源服务', '无法连接到同源服务：确认服务已启动且页面与 API 同源（不要用 file:// 或其它端口打开此页面）。');
  }
  if (!response.ok) throw await errorFromResponse(response, 'demoModels');
  try {
    return await response.json();
  } catch {
    throw new ApiError(response.status, 'BAD_RESPONSE', '响应不是 JSON', '服务器响应无法解析：请查看服务日志后重试。');
  }
}

// generateLLM asks the selected installed generation model one prompt. It
// uses only the demo route; the answer is the model's native text.
export async function generateLLM({ token, model, prompt, fetchImpl, origin }) {
  const bearer = requireToken(token);
  if (typeof model !== 'string' || model.trim() === '') throw new Error('请选择一个生成 LLM 模型（点“刷新模型列表”加载已安装模型）。');
  if (typeof prompt !== 'string' || prompt.trim() === '') throw new Error('请填写问题（prompt）。');
  return requestJSON({
    token: bearer,
    path: '/v1/demo/llm/generate',
    body: { model: model.trim(), prompt },
    feature: 'llm',
    fetchImpl,
    origin,
  });
}

// fetchHealth probes /healthz and /readyz on the same origin without
// credentials. It never throws: unreachable endpoints report false.
export async function fetchHealth({ fetchImpl, origin } = {}) {
  const base = originOf(origin);
  const doFetch = fetchImpl ?? fetch;
  const probe = async path => {
    try {
      const response = await doFetch(`${base}${path}`, { method: 'GET', redirect: 'error' });
      return Boolean(response?.ok);
    } catch {
      return false;
    }
  };
  const healthz = await probe('/healthz');
  const readyz = await probe('/readyz');
  return { healthz, readyz };
}
