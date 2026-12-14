import { startRecording as defaultStartRecording } from './recording.mjs';
import {
  encodeEmbedding as defaultEncodeEmbedding,
  fetchDemoModels as defaultFetchDemoModels,
  fetchHealth as defaultFetchHealth,
  formatEmbeddingSummary,
  generateLLM as defaultGenerateLLM,
  rewriteText as defaultRewriteText,
  synthesizeSpeech as defaultSynthesizeSpeech,
  transcribeWav as defaultTranscribeWav,
} from './panels.mjs';

const readyText = '就绪。填写模型与 inference 令牌后点“开始”。';

function showError(statusEl, err) {
  if (!statusEl) return;
  if (err && typeof err === 'object' && 'hint' in err) {
    const head = err.status ? `失败（HTTP ${err.status}${err.code ? ` ${err.code}` : ''}）：${err.message}` : `失败：${err.message}`;
    statusEl.textContent = err.hint ? `${head}。${err.hint}` : head;
  } else if (err instanceof Error) {
    statusEl.textContent = `失败：${err.message}`;
  } else {
    statusEl.textContent = '失败：请求未完成。请查看服务日志后重试。';
  }
}

export function createDemo({
  elements: e,
  window,
  startRecording = defaultStartRecording,
  transcribeWav = defaultTranscribeWav,
  synthesizeSpeech = defaultSynthesizeSpeech,
  rewriteText = defaultRewriteText,
  encodeEmbedding = defaultEncodeEmbedding,
  fetchHealth = defaultFetchHealth,
  fetchDemoModels = defaultFetchDemoModels,
  generateLLM = defaultGenerateLLM,
  urlApi,
}) {
  // The token lives only in this closure. It is copied out of the
  // password field into memory and the field is cleared; it is never
  // written to web storage, cookies, URLs, or any log.
  let memoryToken = '';
  let currentTts = null;

  const takeToken = () => {
    const value = typeof e.token?.value === 'string' ? e.token.value.trim() : '';
    if (value) {
      memoryToken = value;
      e.token.value = '';
    }
    return memoryToken;
  };
  const clearToken = () => {
    memoryToken = '';
    if (e.token) e.token.value = '';
  };
  const on = (el, type, fn) => { if (el && typeof el.addEventListener === 'function') el.addEventListener(type, fn); };
  const valueOf = el => (el && typeof el.value === 'string' ? el.value.trim() : '');
  const elapsedText = startedAt => `${Math.max(0, (Date.now() - startedAt) / 1000).toFixed(2)} 秒`;
  // TTS voices of the last loaded listing, keyed by model id.
  let ttsVoicesByModel = {};

  const makeOption = (value, label) => {
    if (typeof document !== 'undefined' && typeof document.createElement === 'function') {
      const option = document.createElement('option');
      option.value = value;
      option.textContent = label;
      return option;
    }
    return { value, textContent: label };
  };

  // fillSelect replaces a model <select> with the installed models. The
  // previous selection wins when still available, then the server-marked
  // default, then the first model. Labels are set with textContent only.
  const fillSelect = (el, models, emptyText) => {
    if (!el) return '';
    const list = Array.isArray(models) ? models.filter(m => m && typeof m.id === 'string' && m.id !== '') : [];
    const previous = valueOf(el);
    const options = list.length > 0
      ? list.map(m => makeOption(m.id, m.version ? `${m.id}（${m.version}）` : m.id))
      : [makeOption('', emptyText || '没有已安装的可用模型')];
    if (typeof el.replaceChildren === 'function') {
      el.replaceChildren(...options);
    } else if (typeof el.appendChild === 'function') {
      try { el.textContent = ''; } catch { /* Fake elements in tests. */ }
      if (Array.isArray(el.options)) el.options.length = 0;
      for (const option of options) el.appendChild(option);
      if (Array.isArray(el.options)) {
        for (const option of options) {
          if (!el.options.includes(option)) el.options.push(option);
        }
      }
    }
    el.disabled = list.length === 0;
    const chosen = list.find(m => m.id === previous) ?? list.find(m => m.default) ?? list[0];
    const value = chosen ? chosen.id : '';
    try { el.value = value; } catch { /* Select without a value setter. */ }
    return value;
  };

  const fillVoices = () => {
    const model = valueOf(e.ttsModel);
    const voices = ttsVoicesByModel[model];
    if (!e.ttsVoice) return;
    if (!Array.isArray(voices) || voices.length === 0) {
      fillSelect(e.ttsVoice, [], '选择 TTS 模型后加载');
      return;
    }
    fillSelect(
      e.ttsVoice,
      voices.map(id => ({ id, default: id === 'af_maple' })),
      '没有可用声线',
    );
  };

  let current = null;
  let onlineModels = new Set();
  function render(state, message) {
    e.start.disabled = state !== 'idle';
    e.finish.disabled = state !== 'recording';
    e.cancel.disabled = state === 'idle';
    e.status.textContent = message;
  }
  function cancel() {
    const session = current;
    if (!session) return;
    current = null;
    session.controller.abort();
    if (session.recording) session.recording.cancel();
    render('idle', '已取消。');
  }
  on(e.form, 'submit', event => event.preventDefault());
  on(e.start, 'click', () => {
    if (current) return;
    const token = takeToken();
    const model = valueOf(e.model);
    if (!token || !model) {
      render('idle', '请填写模型和 inference 令牌。');
      return;
    }
    const session = { controller: new AbortController(), recording: null, model, startedAt: Date.now() };
    current = session;
    e.output.textContent = '';
    const streaming = onlineModels.has(model);
    if (e.liveTranscript) {
      e.liveTranscript.hidden = !streaming;
      e.liveTranscript.textContent = '';
    }
    render('connecting', '正在连接…');
    let pending;
    try {
      pending = startRecording({
        token, model, signal: session.controller.signal,
        ...(streaming ? {
          streaming: 'true_streaming',
          onTranscript(type, text) {
            if (current !== session || !e.liveTranscript) return;
            e.liveTranscript.textContent = type === 'transcript.final' ? `已确认片段：${text}` : `识别中：${text}`;
          },
        } : {}),
      });
    } catch {
      current = null;
      render('idle', '录音失败。');
      return;
    }
    Promise.resolve(pending).then(recording => {
      if (current !== session) {
        recording.result.catch(() => {});
        recording.cancel();
        return;
      }
      session.recording = recording;
      render('recording', '正在录音。');
      recording.result.then(result => {
        if (current !== session) return;
        current = null;
        if (result?.type === 'session.completed' && typeof result.payload?.raw_text === 'string') {
          e.output.textContent = result.payload.raw_text;
          render('idle', `完成（模型 ${session.model}，耗时 ${elapsedText(session.startedAt)}）。`);
        } else if (result?.type === 'session.canceled') {
          render('idle', '已取消。');
        } else {
          render('idle', '录音失败。');
        }
      }, () => {
        if (current !== session) return;
        current = null;
        render('idle', '录音失败。');
      });
    }, () => {
      if (current !== session) return;
      current = null;
      render('idle', '录音失败。');
    });
  });
  on(e.finish, 'click', () => {
    if (!current?.recording || e.finish.disabled) return;
    render('finishing', '正在结束…');
    current.recording.finish();
  });
  on(e.cancel, 'click', cancel);

  const releaseTts = () => {
    if (!currentTts) return;
    const owned = currentTts;
    currentTts = null;
    owned.release();
    if (e.ttsAudio) e.ttsAudio.removeAttribute?.('src');
  };

  on(e.clearToken, 'click', () => {
    clearToken();
    if (e.tokenStatus) e.tokenStatus.textContent = '令牌已从页面内存清除；再次操作前请重新填写。';
  });

  const refreshModels = async () => {
    const token = takeToken();
    if (!token) {
      if (e.modelsStatus) e.modelsStatus.textContent = '请先填写 inference 令牌，再点“刷新模型列表”。下拉只列已安装模型，不会下载。';
      return;
    }
    if (e.modelsStatus) e.modelsStatus.textContent = '正在加载已安装模型…';
    try {
      const data = await fetchDemoModels({ token });
      const asr = Array.isArray(data?.asr) ? data.asr : [];
      const tts = Array.isArray(data?.tts) ? data.tts : [];
      const embedding = Array.isArray(data?.embedding) ? data.embedding : [];
      const llm = Array.isArray(data?.llm) ? data.llm : [];
      ttsVoicesByModel = {};
      for (const model of tts) {
        if (model && typeof model.id === 'string') {
          ttsVoicesByModel[model.id] = Array.isArray(model.voices) ? model.voices.filter(v => typeof v === 'string') : [];
        }
      }
      fillSelect(e.model, asr, '没有已安装的 ASR 模型');
      onlineModels = new Set(asr.filter(m => m?.streaming === 'true_streaming').map(m => m.id));
      fillSelect(e.wavModel, asr.filter(m => !onlineModels.has(m?.id)), '没有已安装的 ASR 模型');
      fillSelect(e.ttsModel, tts, '没有已安装的 TTS 模型');
      fillSelect(e.embeddingModel, embedding, '没有已安装的 Embedding 模型');
      fillSelect(e.llmModel, llm, '没有已安装的生成 LLM 模型');
      fillVoices();
      const reason = typeof data?.llm_unavailable_reason === 'string' ? data.llm_unavailable_reason : '';
      if (e.modelsStatus) {
        e.modelsStatus.textContent = `已加载已安装模型：ASR ${asr.length}、TTS ${tts.length}、Embedding ${embedding.length}、LLM ${llm.length}。切换下拉即在下一次请求生效，不会下载或回退默认。${reason}`;
      }
      if (e.llmStatus && reason) e.llmStatus.textContent = reason;
    } catch (err) {
      showError(e.modelsStatus, err);
    }
  };
  on(e.refreshModels, 'click', () => { void refreshModels(); });
  on(e.token, 'change', () => { void refreshModels(); });
  on(e.ttsModel, 'change', fillVoices);

  const runHealthCheck = async () => {
    if (e.connectionStatus) e.connectionStatus.textContent = '正在检查同源服务…';
    let health;
    try {
      health = await fetchHealth();
    } catch {
      health = { healthz: false, readyz: false };
    }
    if (!e.connectionStatus) return;
    if (health?.healthz && health?.readyz) {
      e.connectionStatus.textContent = '连接正常：/healthz 与 /readyz 均可用。';
    } else if (health?.healthz) {
      e.connectionStatus.textContent = '服务存活但未就绪：/readyz 不可用。模型可能缺失或 runtime 未启动，请对照用户手册排障。';
    } else {
      e.connectionStatus.textContent = '无法连接同源服务：确认服务已启动、端口正确，且页面是从同一 origin 打开的 /demo/。';
    }
  };
  on(e.checkConnection, 'click', runHealthCheck);

  on(e.wavTranscribe, 'click', async () => {
    const file = e.wavFile?.files?.[0] ?? null;
    const token = takeToken();
    const model = valueOf(e.wavModel) || valueOf(e.model);
    const startedAt = Date.now();
    try {
      const result = await transcribeWav({
        token,
        model,
        language: valueOf(e.wavLanguage) || 'auto',
        mode: valueOf(e.wavMode) || 'raw',
        purpose: valueOf(e.wavPurpose) || 'general',
        responseFormat: 'voxkite_verbose',
        file,
      });
      if (e.wavRaw) e.wavRaw.textContent = typeof result.raw_text === 'string' ? result.raw_text : '';
      if (e.wavSelected) e.wavSelected.textContent = typeof result.selected_text === 'string' ? result.selected_text : '';
      if (e.wavWarnings) e.wavWarnings.textContent = Array.isArray(result.warnings) && result.warnings.length > 0 ? result.warnings.join('\n') : '无';
      if (e.wavStatus) e.wavStatus.textContent = `完成（模型 ${typeof result.model === 'string' && result.model ? result.model : model}，耗时 ${elapsedText(startedAt)}）。`;
    } catch (err) {
      showError(e.wavStatus, err);
    }
  });
  on(e.wavFile, 'change', () => {
    if (!e.wavFileName) return;
    const file = e.wavFile.files?.[0];
    e.wavFileName.textContent = file ? `已选择：${file.name}（${file.size} 字节）` : '尚未选择文件。';
  });

  on(e.ttsSubmit, 'click', async () => {
    const token = takeToken();
    const startedAt = Date.now();
    const ttsModel = valueOf(e.ttsModel);
    if (e.ttsStatus) e.ttsStatus.textContent = '正在合成…';
    try {
      const audio = await synthesizeSpeech({
        token,
        input: typeof e.ttsText?.value === 'string' ? e.ttsText.value : '',
        model: valueOf(e.ttsModel),
        voice: valueOf(e.ttsVoice),
        speed: valueOf(e.ttsSpeed),
        urlApi,
      });
      const previous = currentTts;
      currentTts = audio;
      if (e.ttsAudio) {
        e.ttsAudio.src = audio.url;
        e.ttsAudio.hidden = false;
      }
      previous?.release();
      if (e.ttsStatus) e.ttsStatus.textContent = `合成完成（模型 ${ttsModel || '默认'}，耗时 ${elapsedText(startedAt)}，${audio.blob?.size ?? '?'} 字节），可点下方播放。再次合成或离开页面会自动释放此音频地址。`;
    } catch (err) {
      showError(e.ttsStatus, err);
    }
  });

  on(e.rewriteSubmit, 'click', async () => {
    const token = takeToken();
    if (e.rewriteStatus) e.rewriteStatus.textContent = '正在改写…';
    try {
      const result = await rewriteText({
        token,
        text: typeof e.rewriteTextInput?.value === 'string' ? e.rewriteTextInput.value : '',
        mode: valueOf(e.rewriteMode) || 'smart',
        style: valueOf(e.rewriteStyle),
        purpose: 'general',
      });
      const warnings = Array.isArray(result.warnings) ? result.warnings : [];
      if (e.rewriteRaw) e.rewriteRaw.textContent = typeof result.raw_text === 'string' ? result.raw_text : '';
      if (e.rewriteNormalized) e.rewriteNormalized.textContent = typeof result.normalized_text === 'string' ? result.normalized_text : '';
      if (e.rewriteSelected) e.rewriteSelected.textContent = typeof result.selected_text === 'string' ? result.selected_text : (typeof result.rewritten_text === 'string' ? result.rewritten_text : '');
      if (e.rewriteWarnings) e.rewriteWarnings.textContent = warnings.length > 0 ? warnings.join('\n') : '无';
      if (e.rewriteStatus) {
        e.rewriteStatus.textContent = warnings.length > 0
          ? '完成（有 warnings：后端可能已回退到原文，详见下方 warnings）。'
          : '完成。';
      }
    } catch (err) {
      showError(e.rewriteStatus, err);
    }
  });

  on(e.embeddingSubmit, 'click', async () => {
    const token = takeToken();
    const startedAt = Date.now();
    if (e.embeddingStatus) e.embeddingStatus.textContent = '正在编码…';
    try {
      const result = await encodeEmbedding({
        token,
        model: valueOf(e.embeddingModel),
        input: typeof e.embeddingInput?.value === 'string' ? e.embeddingInput.value : '',
        profile: valueOf(e.embeddingProfile) || 'raw-v1',
        dimensions: valueOf(e.embeddingDimensions),
      });
      if (e.embeddingSummary) e.embeddingSummary.textContent = formatEmbeddingSummary(result);
      if (e.embeddingFull) e.embeddingFull.textContent = JSON.stringify(result, null, 2);
      if (e.embeddingStatus) e.embeddingStatus.textContent = `完成（模型 ${typeof result.model === 'string' && result.model ? result.model : valueOf(e.embeddingModel)}，耗时 ${elapsedText(startedAt)}）。完整响应可在下方展开查看；向量不会被保存。`;
    } catch (err) {
      showError(e.embeddingStatus, err);
    }
  });

  on(e.llmSubmit, 'click', async () => {
    const token = takeToken();
    const model = valueOf(e.llmModel);
    const startedAt = Date.now();
    if (e.llmStatus) e.llmStatus.textContent = '正在生成…（首次载入所选模型可能较慢）';
    try {
      const result = await generateLLM({
        token,
        model,
        prompt: typeof e.llmPrompt?.value === 'string' ? e.llmPrompt.value : '',
      });
      const actual = typeof result?.model === 'string' && result.model ? result.model : model;
      if (e.llmOutput) e.llmOutput.textContent = typeof result?.text === 'string' ? result.text : '';
      if (e.llmStatus) e.llmStatus.textContent = `完成（模型 ${actual}，耗时 ${elapsedText(startedAt)}）。切换模型后用同一问题再生成即可对比。`;
    } catch (err) {
      showError(e.llmStatus, err);
    }
  });

  window.addEventListener('pagehide', () => {
    cancel();
    clearToken();
    releaseTts();
  });
  render('idle', readyText);

  // Optional panels only: probe once so the connection line is useful
  // before any token is typed. Failures are reported in the status line.
  if (e.connectionStatus && e.checkConnection) {
    void runHealthCheck();
  }
}

if (typeof document !== 'undefined') {
  const ids = [
    'form', 'token', 'model', 'start', 'finish', 'cancel', 'status', 'output',
    'clearToken', 'tokenStatus', 'checkConnection', 'connectionStatus',
    'wavFile', 'wavFileName', 'wavModel', 'wavLanguage', 'wavMode', 'wavPurpose',
    'wavTranscribe', 'wavStatus', 'wavRaw', 'wavSelected', 'wavWarnings',
    'ttsText', 'ttsModel', 'ttsVoice', 'ttsSpeed', 'ttsSubmit', 'ttsStatus', 'ttsAudio',
    'rewriteTextInput', 'rewriteMode', 'rewriteStyle', 'rewriteSubmit', 'rewriteStatus',
    'rewriteRaw', 'rewriteNormalized', 'rewriteSelected', 'rewriteWarnings',
    'embeddingModel', 'embeddingProfile', 'embeddingDimensions', 'embeddingInput',
    'embeddingSubmit', 'embeddingStatus', 'embeddingSummary', 'embeddingFull',
    'refreshModels', 'modelsStatus',
    'liveTranscript', 'llmModel', 'llmPrompt', 'llmSubmit', 'llmStatus', 'llmOutput',
  ];
  const elements = Object.fromEntries(ids.map(id => [id, document.getElementById(id)]));
  createDemo({ elements, window });
}
