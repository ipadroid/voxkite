<script setup lang="ts">
import { computed, inject, onMounted, ref, watch } from 'vue'
import { routeLocationKey } from 'vue-router'
import { useI18n } from 'vue-i18n'
import {
  AlertTriangle,
  Check,
  Copy,
  Download,
  FileText,
  KeyRound,
  Lock,
  Network,
  RefreshCw,
  RotateCcw,
  Server,
  ShieldCheck,
  XCircle
} from 'lucide-vue-next'
import DeveloperTabs, { type DeveloperTabItem } from '@/components/DeveloperTabs.vue'
import { useDialogFocus } from '@/composables/useDialogFocus'
import PageHeader from '@/components/PageHeader.vue'
import StatusIndicator from '@/components/StatusIndicator.vue'
import { useDeveloperStore } from '@/stores/developer'
import { useRuntimeStore } from '@/stores/runtime'
import type { APIEndpointKey, APISnippetLanguage, EmbeddingProfile } from '@/types/developer'

// 本地扩充端点联合类型，包含新增的通用 OpenAI 兼容 LLM 端点
type EndpointKey = APIEndpointKey | 'chat_completions' | 'responses'

const { locale } = useI18n()
const isEn = computed(() => locale.value.startsWith('en'))

const runtimeStore = useRuntimeStore()
const devStore = useDeveloperStore()
const currentRoute = inject(routeLocationKey, null)

const copiedKey = ref('')
const copyError = ref('')
const rotateDialogRef = ref<HTMLElement | null>(null)
const selectedEndpoint = ref<EndpointKey>('embedding')
const selectedLang = ref<APISnippetLanguage>('curl')
const rotateConfirmOpen = ref(false)
const customPortInput = ref<string>('9981')
const portValidationError = ref('')

const tabs = computed<DeveloperTabItem[]>(() => [
  { id: 'service', label: isEn.value ? 'Local Service' : '本地服务' },
  { id: 'api', label: isEn.value ? 'API Snippets' : 'API 示例' },
  { id: 'embedding', label: isEn.value ? 'Embeddings' : '语义向量' },
  { id: 'runtime', label: isEn.value ? 'Runtime Status' : '运行状态' },
  { id: 'diagnostics', label: isEn.value ? 'Diagnostics' : '诊断' }
])

const profileOptions = computed<{ value: EmbeddingProfile; label: string }[]>(() => [
  { value: 'retrieval-query-v1', label: 'retrieval-query-v1' },
  { value: 'retrieval-document-v1', label: 'retrieval-document-v1' },
  { value: 'raw-v1', label: 'raw-v1' }
])

const apiEndpoints = computed<{ key: EndpointKey; method: string; path: string; title: string }[]>(
  () => [
    {
      key: 'transcriptions',
      method: 'POST',
      path: '/v1/audio/transcriptions',
      title: isEn.value ? 'Transcription' : '语音转写'
    },
    {
      key: 'alignments',
      method: 'POST',
      path: '/v1/audio/alignments',
      title: isEn.value ? 'Article alignment' : '英文文章对齐'
    },
    {
      key: 'speech',
      method: 'POST',
      path: '/v1/audio/speech',
      title: isEn.value ? 'Read Aloud' : '语音朗读'
    },
    {
      key: 'normalize',
      method: 'POST',
      path: '/v1/text/normalize',
      title: isEn.value ? 'Normalize text' : '文本规范化'
    },
    {
      key: 'rewrite',
      method: 'POST',
      path: '/v1/text/rewrite',
      title: isEn.value ? 'Rewrite text' : '文本改写'
    },
    {
      key: 'chat_completions',
      method: 'POST',
      path: '/v1/chat/completions',
      title: isEn.value ? 'Chat Completions' : '对话补全'
    },
    {
      key: 'responses',
      method: 'POST',
      path: '/v1/responses',
      title: isEn.value ? 'Responses' : 'Responses'
    },
    {
      key: 'realtime',
      method: 'WS',
      path: '/v1/realtime',
      title: isEn.value ? 'Live transcription' : '实时转写'
    },
    {
      key: 'embedding',
      method: 'POST',
      path: '/v1/embedding/encode',
      title: isEn.value ? 'Embeddings' : '向量编码'
    }
  ]
)

const displayEndpoint = computed(() => {
  return devStore.endpointInfo.endpoint || 'http://127.0.0.1:<port>'
})

const connectionStatusText = computed(() => {
  switch (devStore.endpointInfo.connState) {
    case 'connected':
      return isEn.value ? 'Connected' : '已连接'
    case 'connecting':
      return isEn.value ? 'Connecting' : '连接中'
    case 'reconnecting':
      return isEn.value ? 'Reconnecting' : '重连中'
    case 'error':
      return isEn.value ? 'Error' : '异常'
    default:
      return isEn.value ? 'Disconnected' : '未连接'
  }
})

// 连接面板的可运行示例：始终跟随当前真实地址；凭据只用环境变量名，绝不嵌入真实 Token。
const connectExample = computed(
  () =>
    `curl -sS -X POST "${displayEndpoint.value}/v1/text/normalize" \\\n  -H "Authorization: Bearer $VOXKITE_INFERENCE_TOKEN" \\\n  -H "Content-Type: application/json" \\\n  -d '{"text":"嗯 我们今天先把 redis 连接池修一下"}'`
)

// 英文文章对齐响应示例在中英文契约中共用，避免两处副本漂移。
const alignmentResponseExample = `{
  "text": "The sun was rising over the lake.",
  "raw_text": "The sun was rising the lake.",
  "words": [
    { "start_char": 0, "end_char": 3, "start": 0.12, "end": 0.24, "word": "The" },
    { "start_char": 4, "end_char": 7, "start": 0.32, "end": 0.68, "word": "sun" },
    { "start_char": 8, "end_char": 11, "start": 0.8, "end": 1.04, "word": "was" },
    { "start_char": 12, "end_char": 18, "start": 1.16, "end": 1.64, "word": "rising" },
    { "start_char": 19, "end_char": 23, "start": null, "end": null, "word": "over" },
    { "start_char": 24, "end_char": 27, "start": 1.76, "end": 1.88, "word": "the" },
    { "start_char": 28, "end_char": 32, "start": 2.0, "end": 2.52, "word": "lake" }
  ],
  "sentences": [
    {
      "start_char": 0,
      "end_char": 33,
      "start": 0.12,
      "end": 2.52,
      "text": "The sun was rising over the lake.",
      "matched_words": 6,
      "word_count": 7
    }
  ],
  "matched_words": 6,
  "coverage": 0.8571428571428571
}`

interface EndpointParamDoc {
  name: string
  type: string
  required: boolean
  desc: string
}

interface EndpointDoc {
  method: 'POST' | 'WS'
  path: string
  authScope: string
  requiredModel: string
  summary: string
  useCases: string[]
  howToUse: string[]
  params: EndpointParamDoc[]
  responseDesc: string
  responseExample: string
}

// 全部 9 个本地 API 端点的结构化双语契约文档，严格对齐后端真实实现
const endpointDocs = computed<Record<EndpointKey, EndpointDoc>>(() => {
  const embeddingModel = devStore.resolvedEmbeddingModel || 'qwen3-embedding-0.6b-q8_0'

  if (isEn.value) {
    return {
      transcriptions: {
        method: 'POST',
        path: '/v1/audio/transcriptions',
        authScope: 'inference',
        requiredModel: 'sensevoice-int8',
        summary:
          'Transcribes an uploaded WAV audio file into text with optional deterministic normalization or local LLM cleanup.',
        useCases: ['Voice note transcription', 'Meeting & recording batch ASR', 'App audio-to-text pipeline'],
        howToUse: [
          'Send a multipart/form-data request; place control fields (model, response_format, mode) before the file part so streaming parsing can read options first.',
          'Defaults to mode="fast" (no LLM invoked). Only mode="smart" or "rewrite" triggers local LLM cleanup; purpose="assessment" enforces raw mode.'
        ],
        params: [
          { name: 'file', type: 'file (WAV)', required: true, desc: 'Audio stream in WAV format (max request body 32 MiB).' },
          { name: 'model', type: 'string', required: false, desc: 'ASR model ID (e.g. sensevoice-int8). Optional when only one ASR model is loaded.' },
          { name: 'language', type: 'string', required: false, desc: 'Language hint, defaults to "auto".' },
          { name: 'response_format', type: 'string', required: false, desc: 'Output format: "json" (default), "text", or "voxkite_verbose".' },
          { name: 'mode', type: 'string', required: false, desc: 'Post-processing mode: "fast" (default), "raw", "smart", or "rewrite".' },
          { name: 'purpose', type: 'string', required: false, desc: '"general" (default) or "assessment" (forces raw transcript).' }
        ],
        responseDesc:
          'Returns {"text": "..."} in json mode, plain UTF-8 text in text mode, or full segments & intermediate texts in voxkite_verbose mode.',
        responseExample: `{
  "text": "Let's fix the Redis connection pool today."
}`
      },
      alignments: {
        method: 'POST',
        path: '/v1/audio/alignments',
        authScope: 'inference',
        requiredModel: 'parakeet-tdt-0.6b-v3-int8',
        summary:
          'Aligns a fixed English article to the word timeline of one raw transcription in order (sequence matching, not phoneme-level forced alignment), entirely locally.',
        useCases: [
          'English article read-along highlighting',
          'Article & recording timeline sync',
          'Word/sentence reference span lookup'
        ],
        howToUse: [
          'Send multipart/form-data with model, text (the English article), optional language ("en" or "auto", default "auto") and a PCM16 WAV file (16 kHz mono recommended); file must be the last part and model must come before file. Unknown or duplicate fields, or fields after file, return 400 INVALID_ARGUMENT.',
          'text must contain Latin letters, is validated before decoding, and is never sent to the model or logs. Request body and audio duration limits follow configurable native transcription defaults. Word timestamps require parakeet-tdt-0.6b-v3-int8 and non-streaming recognition (422 UNSUPPORTED otherwise). Other errors: 400 invalid request, 415 UNSUPPORTED media type, 401/403 auth, 503 UNAVAILABLE runtime. Native endpoint, not under /openai/v1/.',
          'Times are seconds in half-open [start, end); start_char/end_char are Unicode code point ranges [start_char,end_char). During playback skip null start/end items, select a word or sentence when start <= currentTime < end, and highlight [start_char,end_char) code points with Array.from(text).slice(start_char, end_char).join(""). coverage is matched_words / total words; low coverage keeps nulls without extrapolating.'
        ],
        params: [
          { name: 'model', type: 'string', required: true, desc: 'ASR model ID; must come before file. Word timestamps require parakeet-tdt-0.6b-v3-int8.' },
          { name: 'text', type: 'string', required: true, desc: 'Fixed English article (field name text) containing Latin letters; fixed hard caps: 65536 UTF-8 bytes and 4096 words, independent of request body size; never sent to the model or logs.' },
          { name: 'language', type: 'string', required: false, desc: '"en" or "auto" (default "auto").' },
          { name: 'file', type: 'file (PCM16 WAV)', required: true, desc: 'PCM16 WAV audio (16 kHz mono recommended); must be the last form part; body limit is configurable.' }
        ],
        responseDesc:
          'Returns text, raw_text, words, sentences, matched_words and coverage (matched_words / total words). Times are seconds in [start, end); start_char/end_char are Unicode code point ranges; unmatched items keep the text with null start/end; low coverage keeps nulls.',
        responseExample: alignmentResponseExample
      },
      realtime: {
        method: 'WS',
        path: '/v1/realtime',
        authScope: 'inference',
        requiredModel: 'zipformer-streaming-zh-en',
        summary:
          'Streams 16kHz mono PCM16 audio frames over WebSocket and receives incremental partial and final transcription events.',
        useCases: ['Live microphone dictation', 'Real-time captions', 'Interactive voice input'],
        howToUse: [
          'First call POST /v1/realtime/tickets with your inference Bearer token to obtain a one-time ticket, then connect via Sec-WebSocket-Protocol: voxkite.realtime.v1, voxkite.ticket.<TICKET>.',
          'Send a JSON session.create control frame first, stream binary PCM16 frames (<= 3200 bytes/frame), and finish with session.finish.',
          'Note: true_streaming with zipformer-streaming-zh-en requires the embedded runtime; default worker mode returns a streaming-mode limitation notice.'
        ],
        params: [
          { name: 'type', type: 'string', required: true, desc: 'Control command: "session.create", "session.finish", or "session.cancel".' },
          { name: 'request_id', type: 'string', required: true, desc: 'Unique request tracking ID (1–128 chars).' },
          { name: 'payload.model', type: 'string', required: true, desc: 'ASR model ID (e.g. zipformer-streaming-zh-en or sensevoice-int8).' },
          { name: 'payload.streaming', type: 'string', required: false, desc: '"offline" (default), "simulated_streaming", or "true_streaming".' },
          { name: 'payload.mode', type: 'string', required: false, desc: 'Text mode: "raw", "fast", "smart", or "rewrite".' },
          { name: 'Binary Frame', type: 'PCM16 bytes', required: true, desc: '16kHz mono PCM16 audio chunks (even byte length, <= 3200 bytes).' }
        ],
        responseDesc:
          'Server pushes JSON event frames continuously, including incremental transcript.partial and finalized transcript.final messages.',
        responseExample: `{"type":"transcript.partial","session_id":"sess_01","text":"Let's fix"}
{"type":"transcript.final","session_id":"sess_01","text":"Let's fix the Redis pool."}`
      },
      speech: {
        method: 'POST',
        path: '/v1/audio/speech',
        authScope: 'inference',
        requiredModel: 'kokoro-int8-multi-lang-v1_1',
        summary: 'Synthesizes input text into a complete local WAV audio stream.',
        useCases: ['Voice feedback & alerts', 'Offline TTS playback', 'Accessibility read-aloud'],
        howToUse: [
          'Send a JSON body with input text; specify model when multiple TTS models are loaded in the runtime.',
          'Only "wav" response_format is supported on /v1/audio/speech; save the binary response body directly as a .wav file.'
        ],
        params: [
          { name: 'input', type: 'string', required: true, desc: 'Text content to synthesize.' },
          { name: 'model', type: 'string', required: false, desc: 'TTS model ID (e.g. kokoro-int8-multi-lang-v1_1).' },
          { name: 'voice', type: 'string', required: false, desc: 'Target voice identifier.' },
          { name: 'speed', type: 'number', required: false, desc: 'Playback speed multiplier (defaults to 1.0).' },
          { name: 'response_format', type: 'string', required: false, desc: 'Output audio format, currently only "wav" (default).' }
        ],
        responseDesc: 'Returns HTTP 200 with Content-Type: audio/wav containing the complete RIFF/WAVE binary audio.',
        responseExample: `HTTP/1.1 200 OK
Content-Type: audio/wav
<binary RIFF/WAVE PCM audio bytes>`
      },
      normalize: {
        method: 'POST',
        path: '/v1/text/normalize',
        authScope: 'inference',
        requiredModel: 'No model required (Rule engine)',
        summary:
          'Runs deterministic, zero-LLM rule normalization (filler removal, casing, punctuation, vocabulary rules) in milliseconds.',
        useCases: ['Fast ASR post-processing', 'Technical term casing cleanup', 'Rule-only text hygiene'],
        howToUse: [
          'No LLM or inference model needs to be loaded; runs purely on the local deterministic normalizer.',
          'Requests with purpose="assessment" are rejected with HTTP 422 ASSESSMENT_POLICY.'
        ],
        params: [
          { name: 'text', type: 'string', required: true, desc: 'Raw UTF-8 text to normalize (body max 64 KiB).' },
          { name: 'vocabulary_id', type: 'string', required: false, desc: 'Optional custom vocabulary/normalizer ID.' },
          { name: 'purpose', type: 'string', required: false, desc: '"general" (default); "assessment" is rejected with 422.' }
        ],
        responseDesc: 'Returns raw_text, normalized_text, and an optional changes array detailing applied rules and byte spans.',
        responseExample: `{
  "raw_text": "um let's fix the redis pool",
  "normalized_text": "let's fix the Redis pool",
  "changes": [
    { "rule_id": "filler_en", "start_byte": 0, "end_byte": 3, "before": "um ", "after": "" }
  ]
}`
      },
      rewrite: {
        method: 'POST',
        path: '/v1/text/rewrite',
        authScope: 'inference',
        requiredModel: 'qwen3-0.6b-q4-k-m',
        summary:
          'Exposes Voxkite Core local LLM capability specifically for transcript correction (smart) and style polishing (rewrite).',
        useCases: ['Transcript typo & punctuation polish', 'Tone/style rewriting (concise/formal/casual)', 'Post-ASR smart cleanup'],
        howToUse: [
          'Scope: This endpoint focuses on spoken transcript correction and protected terms; for general chat or OpenAI SDK integration, use /v1/chat/completions or /v1/responses.',
          'mode only accepts "smart" or "rewrite" (fast/raw belong to /v1/text/normalize). Unknown style values or purpose="assessment" are rejected before invoking the model.'
        ],
        params: [
          { name: 'text', type: 'string', required: true, desc: 'Source text to clean up or rewrite (UTF-8 JSON, max 64 KiB).' },
          { name: 'mode', type: 'string', required: true, desc: 'Processing mode: "smart" (correction) or "rewrite" (style polish).' },
          { name: 'style', type: 'string', required: false, desc: 'Closed set: "", "concise", "formal", or "casual" (applied in rewrite mode).' },
          { name: 'purpose', type: 'string', required: false, desc: '"general" (default) or "assessment" (rejected with 422).' }
        ],
        responseDesc: 'Returns raw_text, normalized_text, rewritten_text, selected_text, and warnings.',
        responseExample: `{
  "raw_text": "um let's fix the Voxkite redis pool",
  "normalized_text": "let's fix the Voxkite Redis pool",
  "rewritten_text": "Let's fix the Voxkite Redis pool.",
  "selected_text": "Let's fix the Voxkite Redis pool.",
  "warnings": []
}`
      },
      chat_completions: {
        method: 'POST',
        path: '/v1/chat/completions',
        authScope: 'inference',
        requiredModel: 'qwen3-0.6b-q4-k-m',
        summary:
          'Local general-purpose LLM chat completions endpoint, fully compatible with the OpenAI Chat Completions protocol (also supports /openai/v1/chat/completions prefix) for direct integration with OpenAI SDK, Cursor, Cherry Studio, LangChain, and similar clients.',
        useCases: [
          'Local Q&A assistant',
          'Text summarization and translation',
          'Code explanation',
          'Offline app integration via OpenAI SDK'
        ],
        howToUse: [
          '1) Ensure a local LLM (e.g. qwen3-0.6b-q4-k-m) is downloaded and external dev port is enabled;',
          '2) Pass an inference-scoped token via Authorization: Bearer <YOUR_INFERENCE_TOKEN>;',
          '3) Set "stream": true for SSE streaming (chat.completion.chunk + [DONE]); when using the OpenAI SDK, set base_url to http://127.0.0.1:<port>/v1.'
        ],
        params: [
          { name: 'model', type: 'string', required: true, desc: 'Local LLM model ID (e.g. qwen3-0.6b-q4-k-m).' },
          { name: 'messages', type: 'array', required: true, desc: 'Conversation messages: [{role, content}] (system / user / assistant).' },
          { name: 'temperature', type: 'number', required: false, desc: 'Sampling temperature controlling output randomness (optional).' },
          { name: 'max_tokens', type: 'integer', required: false, desc: 'Maximum number of tokens to generate (optional).' },
          { name: 'stream', type: 'boolean', required: false, desc: 'Enable SSE streaming output; defaults to false.' }
        ],
        responseDesc: 'Returns standard chat.completion JSON (including id, object, model, choices[0].message.content, and usage).',
        responseExample: `{
  "id": "chatcmpl-voxkite-001",
  "object": "chat.completion",
  "model": "qwen3-0.6b-q4-k-m",
  "choices": [
    {
      "index": 0,
      "message": { "role": "assistant", "content": "Hello! I am the local Voxkite LLM." },
      "finish_reason": "stop"
    }
  ],
  "usage": { "prompt_tokens": 18, "completion_tokens": 12, "total_tokens": 30 }
}`
      },
      responses: {
        method: 'POST',
        path: '/v1/responses',
        authScope: 'inference',
        requiredModel: 'qwen3-0.6b-q4-k-m',
        summary:
          'Compatible with OpenAI Responses API (also supports /openai/v1/responses prefix), providing a streamlined instructions + input interface for single/multi-turn generation and streaming.',
        useCases: [
          'New OpenAI SDK (client.responses.create) migration',
          'Structured instruction tasks',
          'Low-latency streaming text generation'
        ],
        howToUse: [
          '1) Ensure a local LLM (e.g. qwen3-0.6b-q4-k-m) is downloaded;',
          '2) Pass a string or message array in input, and use instructions as the system prompt;',
          '3) Set "stream": true to receive SSE events in order: response.created -> response.output_text.delta -> response.output_text.done -> response.completed.'
        ],
        params: [
          { name: 'model', type: 'string', required: true, desc: 'Local LLM model ID (e.g. qwen3-0.6b-q4-k-m).' },
          { name: 'input', type: 'string | array', required: true, desc: 'Input text string or array of input items.' },
          { name: 'instructions', type: 'string', required: false, desc: 'Optional system instructions.' },
          { name: 'temperature', type: 'number', required: false, desc: 'Sampling temperature (optional).' },
          { name: 'max_output_tokens', type: 'integer', required: false, desc: 'Maximum output tokens (optional).' },
          { name: 'stream', type: 'boolean', required: false, desc: 'Enable SSE streaming output; defaults to false.' }
        ],
        responseDesc: 'Returns standard response JSON (including id, object: "response", status: "completed", output, output_text, and usage).',
        responseExample: `{
  "id": "resp-voxkite-001",
  "object": "response",
  "status": "completed",
  "model": "qwen3-0.6b-q4-k-m",
  "output": [
    {
      "type": "message",
      "role": "assistant",
      "content": [{ "type": "output_text", "text": "Summary complete." }]
    }
  ],
  "output_text": "Summary complete.",
  "usage": { "input_tokens": 16, "output_tokens": 6, "total_tokens": 22 }
}`
      },
      embedding: {
        method: 'POST',
        path: '/v1/embedding/encode',
        authScope: 'inference',
        requiredModel: embeddingModel,
        summary:
          'Encodes 1–8 text strings into dense semantic vectors with explicit vector_space_id isolation.',
        useCases: ['Local RAG query/document indexing', 'Semantic similarity matching', 'Vector search'],
        howToUse: [
          'Always specify profile ("raw-v1", "retrieval-query-v1", or "retrieval-document-v1") and a loaded embedding model.',
          'Never compare cosine similarity across different vector_space_id values; batch size is 1–8 strings.'
        ],
        params: [
          { name: 'model', type: 'string', required: true, desc: 'Embedding model ID (e.g. qwen3-embedding-0.6b-q8_0).' },
          { name: 'profile', type: 'string', required: true, desc: '"raw-v1", "retrieval-query-v1", or "retrieval-document-v1".' },
          { name: 'input', type: 'string | string[]', required: true, desc: 'Single string or array of 1–8 strings (<= 16 KiB each, 64 KiB total).' },
          { name: 'dimensions', type: 'number', required: false, desc: 'Optional reduced dimension; 0 or omitted uses native dimension.' }
        ],
        responseDesc: 'Returns model, version, vector_space_id, profile, dimensions, and embeddings in input order.',
        responseExample: `{
  "model": "${embeddingModel}",
  "version": "1.0.0",
  "vector_space_id": "vxs1:retrieval-query-v1",
  "profile": "retrieval-query-v1",
  "dimensions": 1024,
  "embeddings": [[0.0124, -0.0318, "..."]]
}`
      }
    }
  }

  return {
    transcriptions: {
      method: 'POST',
      path: '/v1/audio/transcriptions',
      authScope: 'inference',
      requiredModel: 'sensevoice-int8',
      summary: '上传本地 WAV 音频文件并转写为文本，支持按需开启确定性规范化或本地 LLM 纠错润色。',
      useCases: ['录音文件离线转写', '会议/语音备忘录批量识别', '应用内音频转文字'],
      howToUse: [
        '使用 multipart/form-data 上传，请将 model、response_format、mode 等控制字段放在 file 字段之前，便于服务端流式解析。',
        '默认 mode="fast" 不调用 LLM；仅当显式传入 mode="smart" 或 "rewrite" 时才触发本地 LLM 润色；purpose="assessment" 会强制返回原始转写。'
      ],
      params: [
        { name: 'file', type: 'file (WAV)', required: true, desc: '待识别的 WAV 音频文件（整包请求上限 32 MiB）。' },
        { name: 'model', type: 'string', required: false, desc: 'ASR 模型 ID（如 sensevoice-int8）；仅加载单一 ASR 模型时可省略。' },
        { name: 'language', type: 'string', required: false, desc: '语言提示，默认 "auto"。' },
        { name: 'response_format', type: 'string', required: false, desc: '返回格式："json"（默认）、"text" 或 "voxkite_verbose"。' },
        { name: 'mode', type: 'string', required: false, desc: '文本后处理模式："fast"（默认）、"raw"、"smart" 或 "rewrite"。' },
        { name: 'purpose', type: 'string', required: false, desc: '场景用途："general"（默认）或 "assessment"（评估模式强制 raw）。' }
      ],
      responseDesc: 'json 模式返回 {"text": "..."}，text 模式返回纯文本，voxkite_verbose 模式返回完整分段与各阶段文本。',
      responseExample: `{
  "text": "今天先把 Redis 连接池修一下。"
}`
    },
    alignments: {
      method: 'POST',
      path: '/v1/audio/alignments',
      authScope: 'inference',
      requiredModel: 'parakeet-tdt-0.6b-v3-int8',
      summary: '将固定英文原文按顺序对齐到一次原始转写的词级时间轴（顺序匹配，不是音素级强制对齐），全程本地完成。',
      useCases: ['英文文章跟读高亮', '文章与录音时间轴同步', '按词/句定位原文片段'],
      howToUse: [
        '使用 multipart/form-data 提交：model、text（英语原文）、可选 language（仅 "en" 或 "auto"，默认 "auto"）以及 PCM16 WAV 音频（推荐 16 kHz 单声道）；file 必须是最后一个部分且 model 在 file 之前，未知或重复字段、file 之后的字段返回 400 INVALID_ARGUMENT。',
        'text 需含拉丁字母，在音频解码前校验，不传给模型也不写入日志；请求体与音频时长限制沿用原生转写可配置默认值。词级时间仅 parakeet-tdt-0.6b-v3-int8 且非流式识别提供，否则返回 422 UNSUPPORTED；其他错误：400 参数无效、415 UNSUPPORTED 媒体类型不支持、401/403 鉴权失败、503 UNAVAILABLE 运行时不可用。本接口为原生端点，不在 /openai/v1/ 下。',
        '时间为秒、右开区间 [start, end)，start_char/end_char 是原文 Unicode 码点范围 [start_char,end_char)。播放时跳过 null（start/end 为 null 的词或句），按 start <= currentTime < end 选中 words 或 sentences，并用 Array.from(text).slice(start_char, end_char).join("") 高亮 [start_char,end_char) 码点范围。coverage 为 matched_words / 总词数；coverage 低时保留 null 时间，不编造或均摊。'
      ],
      params: [
        { name: 'model', type: 'string', required: true, desc: 'ASR 模型 ID，须在 file 之前；词级时间依赖 parakeet-tdt-0.6b-v3-int8。' },
        { name: 'text', type: 'string', required: true, desc: '固定英语原文（字段名为 text），须含拉丁字母；固定硬上限 65536 UTF-8 字节、4096 词，与请求体大小配置无关；不传给模型也不写入日志。' },
        { name: 'language', type: 'string', required: false, desc: '仅 "en" 或 "auto"（默认 "auto"）。' },
        { name: 'file', type: 'file (PCM16 WAV)', required: true, desc: 'PCM16 WAV 音频（推荐 16 kHz 单声道），必须是表单最后一个部分；请求体限制可配置。' }
      ],
      responseDesc: '返回 text、raw_text、words、sentences、matched_words 与 coverage（matched_words / 总词数）。时间为秒、右开区间 [start, end)；start_char/end_char 为原文 Unicode 码点范围；未匹配项保留原文且 start/end 为 null；coverage 低时保留 null 时间。',
      responseExample: alignmentResponseExample
    },
    realtime: {
      method: 'WS',
      path: '/v1/realtime',
      authScope: 'inference',
      requiredModel: 'zipformer-streaming-zh-en',
      summary: '通过 WebSocket 持续发送 16kHz 单声道 PCM16 音频帧，实时接收增量识别与最终识别事件。',
      useCases: ['麦克风实时听写', '实时字幕流', '交互式语音输入'],
      howToUse: [
        '先调用 POST /v1/realtime/tickets（携带 Inference Token）申请一次性 ticket，再通过 Sec-WebSocket-Protocol: voxkite.realtime.v1, voxkite.ticket.<TICKET> 建立连接。',
        '先发送 session.create 控制帧，随后持续发送二进制 PCM16 帧（单帧 <= 3200 字节），结束时发送 session.finish。',
        '注意：zipformer-streaming-zh-en 的 true_streaming 真流式需在 embedded 运行时使用；默认 worker 模式将返回流式模式限制提示。'
      ],
      params: [
        { name: 'type', type: 'string', required: true, desc: '控制帧类型："session.create"、"session.finish" 或 "session.cancel"。' },
        { name: 'request_id', type: 'string', required: true, desc: '请求追踪 ID（1–128 字符）。' },
        { name: 'payload.model', type: 'string', required: true, desc: '识别模型 ID（如 zipformer-streaming-zh-en 或 sensevoice-int8）。' },
        { name: 'payload.streaming', type: 'string', required: false, desc: '流式模式："offline"（默认）、"simulated_streaming" 或 "true_streaming"。' },
        { name: 'payload.mode', type: 'string', required: false, desc: '文本后处理模式："raw"、"fast"、"smart" 或 "rewrite"。' },
        { name: 'Binary Frame', type: 'PCM16 bytes', required: true, desc: '16kHz 单声道 PCM16 二进制音频帧（偶数字节长度，<= 3200 字节）。' }
      ],
      responseDesc: '服务端持续推送 JSON 事件帧，包含增量部分结果 transcript.partial 与最终确认结果 transcript.final。',
      responseExample: `{"type":"transcript.partial","session_id":"sess_01","text":"今天先把"}
{"type":"transcript.final","session_id":"sess_01","text":"今天先把 Redis 连接池修一下。"}`
    },
    speech: {
      method: 'POST',
      path: '/v1/audio/speech',
      authScope: 'inference',
      requiredModel: 'kokoro-int8-multi-lang-v1_1',
      summary: '将输入文本合成为完整的本地 WAV 语音音频流。',
      useCases: ['离线语音播报', '应用语音提示', '无障碍文本朗读'],
      howToUse: [
        '发送 JSON 请求体，当运行时加载了多个 TTS 模型时需显式指定 model。',
        '/v1/audio/speech 当前仅支持输出 "wav" 格式，可直接将响应二进制流保存为 .wav 文件播放。'
      ],
      params: [
        { name: 'input', type: 'string', required: true, desc: '待合成为语音的文本内容。' },
        { name: 'model', type: 'string', required: false, desc: 'TTS 模型 ID（如 kokoro-int8-multi-lang-v1_1）。' },
        { name: 'voice', type: 'string', required: false, desc: '目标音色标识。' },
        { name: 'speed', type: 'number', required: false, desc: '语速倍率（默认 1.0）。' },
        { name: 'response_format', type: 'string', required: false, desc: '音频输出格式，当前仅支持 "wav"（默认）。' }
      ],
      responseDesc: '成功返回 HTTP 200 与 Content-Type: audio/wav 的完整 RIFF/WAVE 二进制音频流。',
      responseExample: `HTTP/1.1 200 OK
Content-Type: audio/wav
<binary RIFF/WAVE PCM audio bytes>`
    },
    normalize: {
      method: 'POST',
      path: '/v1/text/normalize',
      authScope: 'inference',
      requiredModel: '无需推理模型（本地规则引擎）',
      summary: '毫秒级执行本地确定性规则清洗（去除语气词、术语大小写规范、标点整理），不调用 LLM。',
      useCases: ['Fast 模式低延迟清洗', '专有词表大小写校正', '零推理开销文本规整'],
      howToUse: [
        '纯本地确定性规则引擎，无需下载或加载推理模型即可直接调用。',
        '若传入 purpose="assessment"，服务端将返回 422 ASSESSMENT_POLICY 拒绝修改。'
      ],
      params: [
        { name: 'text', type: 'string', required: true, desc: '待规范化的 UTF-8 原始文本（请求体上限 64 KiB）。' },
        { name: 'vocabulary_id', type: 'string', required: false, desc: '可选自定义词表/规范化器 ID。' },
        { name: 'purpose', type: 'string', required: false, desc: '场景用途："general"（默认）；"assessment" 会被 422 拒绝。' }
      ],
      responseDesc: '返回 raw_text、normalized_text 以及命中规则的 changes 变更列表。',
      responseExample: `{
  "raw_text": "嗯 我们今天先把 redis 连接池修一下",
  "normalized_text": "我们今天先把 Redis 连接池修一下",
  "changes": [
    { "rule_id": "filler_zh", "start_byte": 0, "end_byte": 4, "before": "嗯 ", "after": "" }
  ]
}`
    },
    rewrite: {
      method: 'POST',
      path: '/v1/text/rewrite',
      authScope: 'inference',
      requiredModel: 'qwen3-0.6b-q4-k-m',
      summary: '暴露 Voxkite Core 的本地 LLM 能力，专门用于语音转写后的纠错（smart）与风格润色改写（rewrite）。',
      useCases: ['转写文本智能纠错', '口语转书面/精简润色', '按风格输出改写文本'],
      howToUse: [
        '定位说明：本接口专注口语纠错与术语保护；如需通用自由对话或 OpenAI SDK 接入，请选用 /v1/chat/completions 或 /v1/responses。',
        'mode 仅接受 "smart" 或 "rewrite"（fast/raw 请使用 /v1/text/normalize）；style 为封闭枚举，purpose="assessment" 将返回 422 拒绝调用模型。'
      ],
      params: [
        { name: 'text', type: 'string', required: true, desc: '待纠错或润色的原始文本（UTF-8 JSON，上限 64 KiB）。' },
        { name: 'mode', type: 'string', required: true, desc: '处理模式：仅支持 "smart"（智能纠错）或 "rewrite"（风格改写）。' },
        { name: 'style', type: 'string', required: false, desc: '改写风格封闭枚举：""、"concise"、"formal" 或 "casual"（rewrite 模式生效）。' },
        { name: 'purpose', type: 'string', required: false, desc: '场景用途："general"（默认）或 "assessment"（评估模式返回 422）。' }
      ],
      responseDesc: '返回原始文本、规范化文本、LLM 改写文本、最终选中文本及警告列表。',
      responseExample: `{
  "raw_text": "嗯 我们今天先把 Voxkite 的 redis 连接池修一下",
  "normalized_text": "我们今天先把 Voxkite 的 Redis 连接池修一下",
  "rewritten_text": "我们今天先把 Voxkite 的 Redis 连接池修一下。",
  "selected_text": "我们今天先把 Voxkite 的 Redis 连接池修一下。",
  "warnings": []
}`
    },
    chat_completions: {
      method: 'POST',
      path: '/v1/chat/completions',
      authScope: 'inference',
      requiredModel: 'qwen3-0.6b-q4-k-m',
      summary:
        '本地通用大语言模型对话补全接口，完全兼容 OpenAI Chat Completions 协议（亦支持 /openai/v1/chat/completions 前缀），可直接接入 OpenAI 官方 SDK、Cursor、Cherry Studio、LangChain 等客户端。',
      useCases: ['本地问答助手', '文本总结与翻译', '代码解释', '兼容 OpenAI SDK 的离线应用集成'],
      howToUse: [
        '1) 确保已下载本地 LLM（如 qwen3-0.6b-q4-k-m）并开启外部开发端口；',
        '2) 使用 inference 权限 Token 填入 Authorization: Bearer <YOUR_INFERENCE_TOKEN>；',
        '3) 设置 "stream": true 可开启 SSE 流式输出（chat.completion.chunk + [DONE]）；使用 OpenAI SDK 时将 base_url 设为 http://127.0.0.1:<端口>/v1 即可。'
      ],
      params: [
        { name: 'model', type: 'string', required: true, desc: '本地 LLM 模型 ID（如 qwen3-0.6b-q4-k-m）。' },
        { name: 'messages', type: 'array', required: true, desc: '对话消息列表：[{role, content}]（role 支持 system / user / assistant）。' },
        { name: 'temperature', type: 'number', required: false, desc: '采样温度，控制输出随机性（可选）。' },
        { name: 'max_tokens', type: 'integer', required: false, desc: '单次生成最大 token 数（可选）。' },
        { name: 'stream', type: 'boolean', required: false, desc: '是否开启 SSE 流式输出，默认 false。' }
      ],
      responseDesc: '返回标准 chat.completion JSON（含 id、object、model、choices[0].message.content、usage）。',
      responseExample: `{
  "id": "chatcmpl-voxkite-001",
  "object": "chat.completion",
  "model": "qwen3-0.6b-q4-k-m",
  "choices": [
    {
      "index": 0,
      "message": { "role": "assistant", "content": "你好！我是运行在本地的 Voxkite LLM。" },
      "finish_reason": "stop"
    }
  ],
  "usage": { "prompt_tokens": 18, "completion_tokens": 14, "total_tokens": 32 }
}`
    },
    responses: {
      method: 'POST',
      path: '/v1/responses',
      authScope: 'inference',
      requiredModel: 'qwen3-0.6b-q4-k-m',
      summary:
        '兼容 OpenAI 新版 Responses API（亦支持 /openai/v1/responses 前缀），通过 instructions + input 更简洁地完成单轮/多轮文本生成与流式输出。',
      useCases: ['新版 OpenAI SDK (client.responses.create) 迁移', '结构化指令任务', '低延迟流式文本生成'],
      howToUse: [
        '1) 确保已下载本地 LLM（如 qwen3-0.6b-q4-k-m）；',
        '2) input 可直接传字符串或消息数组，instructions 作为系统提示词；',
        '3) 设置 "stream": true 将按 response.created → response.output_text.delta → response.output_text.done → response.completed 推送 SSE 事件。'
      ],
      params: [
        { name: 'model', type: 'string', required: true, desc: '本地 LLM 模型 ID（如 qwen3-0.6b-q4-k-m）。' },
        { name: 'input', type: 'string | array', required: true, desc: '输入文本字符串或结构化消息数组。' },
        { name: 'instructions', type: 'string', required: false, desc: '系统指令（System Prompt），可选。' },
        { name: 'temperature', type: 'number', required: false, desc: '采样温度，控制输出随机性（可选）。' },
        { name: 'max_output_tokens', type: 'integer', required: false, desc: '最大输出 token 数（可选）。' },
        { name: 'stream', type: 'boolean', required: false, desc: '是否开启 SSE 流式输出，默认 false。' }
      ],
      responseDesc: '返回标准 response JSON（含 id、object: "response"、status: "completed"、output、output_text、usage）。',
      responseExample: `{
  "id": "resp-voxkite-001",
  "object": "response",
  "status": "completed",
  "model": "qwen3-0.6b-q4-k-m",
  "output": [
    {
      "type": "message",
      "role": "assistant",
      "content": [{ "type": "output_text", "text": "已完成文本总结。" }]
    }
  ],
  "output_text": "已完成文本总结。",
  "usage": { "input_tokens": 16, "output_tokens": 8, "total_tokens": 24 }
}`
    },
    embedding: {
      method: 'POST',
      path: '/v1/embedding/encode',
      authScope: 'inference',
      requiredModel: embeddingModel,
      summary: '将 1–8 条文本编码为稠密语义向量，并附带严格隔离的 vector_space_id 标识。',
      useCases: ['本地 RAG 检索与建库', '文本语义相似度匹配', '知识库向量索引'],
      howToUse: [
        '必须显式传入 profile（raw-v1 / retrieval-query-v1 / retrieval-document-v1）与已加载的 Embedding 模型 ID。',
        '不同 vector_space_id 的向量严禁直接计算相似度；单批支持 1–8 条文本。'
      ],
      params: [
        { name: 'model', type: 'string', required: true, desc: 'Embedding 模型 ID（如 qwen3-embedding-0.6b-q8_0）。' },
        { name: 'profile', type: 'string', required: true, desc: '向量空间配置："raw-v1"、"retrieval-query-v1" 或 "retrieval-document-v1"。' },
        { name: 'input', type: 'string | string[]', required: true, desc: '单条文本或 1–8 条文本数组（单条 <= 16 KiB，总计 <= 64 KiB）。' },
        { name: 'dimensions', type: 'number', required: false, desc: '可选降维维度；0 或省略表示使用模型原生维度。' }
      ],
      responseDesc: '返回 model、version、vector_space_id、profile、dimensions 与按输入顺序排列的 embeddings 向量数组。',
      responseExample: `{
  "model": "${embeddingModel}",
  "version": "1.0.0",
  "vector_space_id": "vxs1:retrieval-query-v1",
  "profile": "retrieval-query-v1",
  "dimensions": 1024,
  "embeddings": [[0.0124, -0.0318, "..."]]
}`
    }
  }
})

const activeDoc = computed(() => endpointDocs.value[selectedEndpoint.value])

const activeDocFullUrl = computed(() => {
  const base = displayEndpoint.value
  const doc = activeDoc.value
  if (doc.method === 'WS') {
    return `${base.replace(/^http/, 'ws')}${doc.path}`
  }
  return `${base}${doc.path}`
})

const activeSnippet = computed(() => {
  const base = displayEndpoint.value
  const wsBase = base.replace(/^http/, 'ws')
  const model = devStore.resolvedEmbeddingModel || 'qwen3-embedding-0.6b-q8_0'
  const tokenPlaceholder = '<YOUR_INFERENCE_TOKEN>'

  if (selectedLang.value === 'curl') {
    switch (selectedEndpoint.value) {
      case 'alignments':
        return `curl -sS -X POST "${base}/v1/audio/alignments" \\
  -H "Authorization: Bearer ${tokenPlaceholder}" \\
  -F "model=parakeet-tdt-0.6b-v3-int8" \\
  -F "language=en" \\
  -F "text=The sun was rising over the lake." \\
  -F "file=@sample.wav"`
      case 'transcriptions':
        return `curl -X POST "${base}/v1/audio/transcriptions" \\\n  -H "Authorization: Bearer ${tokenPlaceholder}" \\\n  -F "model=sensevoice-int8" \\\n  -F "response_format=json" \\\n  -F "file=@sample.wav"`
      case 'speech':
        return `curl -X POST "${base}/v1/audio/speech" \\\n  -H "Authorization: Bearer ${tokenPlaceholder}" \\\n  -H "Content-Type: application/json" \\\n  -d '{"model":"kokoro-int8-multi-lang-v1_1","input":"你好，Voxkite。","response_format":"wav"}' \\\n  --output speech.wav`
      case 'normalize':
        return `curl -X POST "${base}/v1/text/normalize" \\\n  -H "Authorization: Bearer ${tokenPlaceholder}" \\\n  -H "Content-Type: application/json" \\\n  -d '{"text":"嗯 我们今天先把 redis 连接池修一下"}'`
      case 'rewrite':
        return `curl -X POST "${base}/v1/text/rewrite" \\\n  -H "Authorization: Bearer ${tokenPlaceholder}" \\\n  -H "Content-Type: application/json" \\\n  -d '{"text":"嗯 我们今天先把 Voxkite 的 redis 连接池修一下","mode":"smart","style":"concise","protected_terms":["Voxkite"],"purpose":"general"}'`
      case 'chat_completions':
        return `curl -X POST "${base}/v1/chat/completions" \\\n  -H "Authorization: Bearer ${tokenPlaceholder}" \\\n  -H "Content-Type: application/json" \\\n  -d '{"model":"qwen3-0.6b-q4-k-m","messages":[{"role":"system","content":"You are a concise assistant."},{"role":"user","content":"用一句话介绍本地推理的优势。"}],"temperature":0.7,"stream":false}'`
      case 'responses':
        return `curl -X POST "${base}/v1/responses" \\\n  -H "Authorization: Bearer ${tokenPlaceholder}" \\\n  -H "Content-Type: application/json" \\\n  -d '{"model":"qwen3-0.6b-q4-k-m","instructions":"请用简洁中文回答。","input":"总结本地语音转写与文本润色的工作流程。","max_output_tokens":256,"stream":false}'`
      case 'realtime':
        return `# 1. 先申请一次性 WebSocket 票据\nTICKET=$(curl -sS -X POST "${base}/v1/realtime/tickets" \\\n  -H "Authorization: Bearer ${tokenPlaceholder}" | jq -r '.ticket')\n\n# 2. 使用票据握手连接 ${wsBase}/v1/realtime\n# 注意：zipformer-streaming-zh-en 真流式需在 embedded 运行时使用；默认 worker 模式将返回流式模式限制提示。\nwscat -c "${wsBase}/v1/realtime" \\\n  -H "Sec-WebSocket-Protocol: voxkite.realtime.v1, voxkite.ticket.\${TICKET}"\n# 发送 JSON 控制帧: {"type":"session.start","model":"zipformer-streaming-zh-en","sample_rate":16000}\n# 发送二进制 PCM16 (16kHz/mono) 帧并接收 transcript.partial / transcript.final`
      case 'embedding':
        return `curl -X POST "${base}/v1/embedding/encode" \\\n  -H "Authorization: Bearer ${tokenPlaceholder}" \\\n  -H "Content-Type: application/json" \\\n  -d '{"model":"${model}","profile":"retrieval-query-v1","input":["检查服务器磁盘空间"]}'`
    }
  }

  if (selectedLang.value === 'python') {
    switch (selectedEndpoint.value) {
      case 'alignments':
        return `import requests

token = '<YOUR_INFERENCE_TOKEN>'
with open('sample.wav', 'rb') as f:
    resp = requests.post(
        '${base}/v1/audio/alignments',
        headers={'Authorization': 'Bearer ' + token},
        data={
            'model': 'parakeet-tdt-0.6b-v3-int8',
            'language': 'en',
            'text': 'The sun was rising over the lake.',
        },
        # file must be last
        files={'file': ('sample.wav', f, 'audio/wav')},
        timeout=60,
    )
resp.raise_for_status()
print(resp.json())`
      case 'transcriptions':
        return `import requests\n\nwith open("sample.wav", "rb") as f:\n    resp = requests.post(\n        "${base}/v1/audio/transcriptions",\n        headers={"Authorization": "Bearer ${tokenPlaceholder}"},\n        data={"model": "sensevoice-int8", "response_format": "json"},\n        files={"file": ("sample.wav", f, "audio/wav")},\n        timeout=30,\n    )\nprint(resp.json())`
      case 'speech':
        return `import requests\n\nresp = requests.post(\n    "${base}/v1/audio/speech",\n    headers={"Authorization": "Bearer ${tokenPlaceholder}"},\n    json={"model": "kokoro-int8-multi-lang-v1_1", "input": "你好，Voxkite。", "response_format": "wav"},\n    timeout=30,\n)\nopen("speech.wav", "wb").write(resp.content)`
      case 'normalize':
        return `import requests\n\nresp = requests.post(\n    "${base}/v1/text/normalize",\n    headers={"Authorization": "Bearer ${tokenPlaceholder}"},\n    json={"text": "嗯 我们今天先把 redis 连接池修一下"},\n    timeout=10,\n)\nprint(resp.json())`
      case 'rewrite':
        return `import requests\n\n# 调用本地 LLM（如 qwen3-0.6b）进行 Smart / Rewrite 润色与术语保护\nresp = requests.post(\n    "${base}/v1/text/rewrite",\n    headers={"Authorization": "Bearer ${tokenPlaceholder}"},\n    json={\n        "text": "嗯 我们今天先把 Voxkite 的 redis 连接池修一下",\n        "mode": "smart",\n        "style": "concise",\n        "protected_terms": ["Voxkite"],\n        "purpose": "general",\n    },\n    timeout=30,\n)\nprint(resp.json())`
      case 'chat_completions':
        return `import requests\n\n# 亦可直接使用 OpenAI 官方 SDK：OpenAI(base_url="${base}/v1", api_key="${tokenPlaceholder}")\nresp = requests.post(\n    "${base}/v1/chat/completions",\n    headers={"Authorization": "Bearer ${tokenPlaceholder}"},\n    json={\n        "model": "qwen3-0.6b-q4-k-m",\n        "messages": [\n            {"role": "system", "content": "You are a concise assistant."},\n            {"role": "user", "content": "用一句话介绍本地推理的优势。"},\n        ],\n        "temperature": 0.7,\n        "stream": False,\n    },\n    timeout=30,\n)\nprint(resp.json())`
      case 'responses':
        return `import requests\n\n# 亦可直接使用 OpenAI 官方 SDK：OpenAI(base_url="${base}/v1", api_key="${tokenPlaceholder}").responses.create(...)\nresp = requests.post(\n    "${base}/v1/responses",\n    headers={"Authorization": "Bearer ${tokenPlaceholder}"},\n    json={\n        "model": "qwen3-0.6b-q4-k-m",\n        "instructions": "请用简洁中文回答。",\n        "input": "总结本地语音转写与文本润色的工作流程。",\n        "max_output_tokens": 256,\n        "stream": False,\n    },\n    timeout=30,\n)\nprint(resp.json())`
      case 'realtime':
        return `import asyncio, json, requests, websockets\n\n# 1. 获取一次性实时识别票据\nticket = requests.post(\n    "${base}/v1/realtime/tickets",\n    headers={"Authorization": "Bearer ${tokenPlaceholder}"},\n    timeout=10,\n).json()["ticket"]\n\n# 2. 连接 WS /v1/realtime（zipformer-streaming-zh-en 真流式需在 embedded 运行时使用，worker 模式会返回流式模式限制提示）\nasync def stream_audio(pcm16_chunks):\n    async with websockets.connect(\n        "${wsBase}/v1/realtime",\n        subprotocols=["voxkite.realtime.v1", f"voxkite.ticket.{ticket}"],\n    ) as ws:\n        await ws.send(json.dumps({"type": "session.start", "model": "zipformer-streaming-zh-en", "sample_rate": 16000}))\n        for chunk in pcm16_chunks:\n            await ws.send(chunk)  # 二进制 PCM16 帧\n        await ws.send(json.dumps({"type": "session.end"}))\n        async for msg in ws:\n            print(json.loads(msg))  # transcript.partial / transcript.final`
      case 'embedding':
        return `import requests\n\nresp = requests.post(\n    "${base}/v1/embedding/encode",\n    headers={"Authorization": "Bearer ${tokenPlaceholder}"},\n    json={"model": "${model}", "profile": "retrieval-query-v1", "input": ["检查服务器磁盘空间"]},\n    timeout=30,\n)\nprint(resp.json())`
    }
  }

  if (selectedLang.value === 'javascript') {
    switch (selectedEndpoint.value) {
      case 'alignments':
        return `// Node.js 18+ (run as an ES module); uses only built-in fs, FormData, Blob and fetch.
import { readFile } from 'node:fs/promises'

const token = '<YOUR_INFERENCE_TOKEN>'
const form = new FormData()
form.append('model', 'parakeet-tdt-0.6b-v3-int8')
form.append('language', 'en')
form.append('text', 'The sun was rising over the lake.')
// file must be last
form.append('file', new Blob([await readFile('sample.wav')], { type: 'audio/wav' }), 'sample.wav')

const res = await fetch('${base}/v1/audio/alignments', {
  method: 'POST',
  headers: { Authorization: 'Bearer ' + token },
  body: form
})
if (!res.ok) {
  throw new Error(res.status + ' ' + (await res.text()))
}
const data = await res.json()
console.log(JSON.stringify(data, null, 2))

// During playback skip null start/end items; select from the passed items with start <= currentTime < end.
const chars = Array.from(data.text)
function highlightAt(items, currentTime) {
  const item = items.find(
    (x) => x.start !== null && x.end !== null && x.start <= currentTime && currentTime < x.end
  )
  if (!item) return null
  return chars.slice(item.start_char, item.end_char).join('')
}
console.log(highlightAt(data.words, 1.2))   // word-level highlight
console.log(highlightAt(data.sentences, 1.2)) // sentence-level highlight`
      case 'transcriptions':
        return `const form = new FormData()\nform.append('model', 'sensevoice-int8')\nform.append('response_format', 'json')\nform.append('file', wavBlob, 'sample.wav')\n\nconst res = await fetch('${base}/v1/audio/transcriptions', {\n  method: 'POST',\n  headers: { Authorization: 'Bearer ${tokenPlaceholder}' },\n  body: form\n})\nconsole.log(await res.json())`
      case 'speech':
        return `const res = await fetch('${base}/v1/audio/speech', {\n  method: 'POST',\n  headers: {\n    Authorization: 'Bearer ${tokenPlaceholder}',\n    'Content-Type': 'application/json'\n  },\n  body: JSON.stringify({ model: 'kokoro-int8-multi-lang-v1_1', input: '你好，Voxkite。', response_format: 'wav' })\n})\nconst wavBuffer = await res.arrayBuffer()`
      case 'normalize':
        return `const res = await fetch('${base}/v1/text/normalize', {\n  method: 'POST',\n  headers: {\n    Authorization: 'Bearer ${tokenPlaceholder}',\n    'Content-Type': 'application/json'\n  },\n  body: JSON.stringify({ text: '嗯 我们今天先把 redis 连接池修一下' })\n})\nconsole.log(await res.json())`
      case 'rewrite':
        return `// 调用本地 LLM（如 qwen3-0.6b）进行文本润色与术语保护\nconst res = await fetch('${base}/v1/text/rewrite', {\n  method: 'POST',\n  headers: {\n    Authorization: 'Bearer ${tokenPlaceholder}',\n    'Content-Type': 'application/json'\n  },\n  body: JSON.stringify({\n    text: '嗯 我们今天先把 Voxkite 的 redis 连接池修一下',\n    mode: 'smart',\n    style: 'concise',\n    protected_terms: ['Voxkite'],\n    purpose: 'general'\n  })\n})\nconsole.log(await res.json())`
      case 'chat_completions':
        return `// 亦可直接使用 OpenAI SDK：new OpenAI({ baseURL: '${base}/v1', apiKey: '${tokenPlaceholder}' })\nconst res = await fetch('${base}/v1/chat/completions', {\n  method: 'POST',\n  headers: {\n    Authorization: 'Bearer ${tokenPlaceholder}',\n    'Content-Type': 'application/json'\n  },\n  body: JSON.stringify({\n    model: 'qwen3-0.6b-q4-k-m',\n    messages: [\n      { role: 'system', content: 'You are a concise assistant.' },\n      { role: 'user', content: '用一句话介绍本地推理的优势。' }\n    ],\n    temperature: 0.7,\n    stream: false\n  })\n})\nconsole.log(await res.json())`
      case 'responses':
        return `// 亦可直接使用 OpenAI SDK：new OpenAI({ baseURL: '${base}/v1', apiKey: '${tokenPlaceholder}' }).responses.create(...)\nconst res = await fetch('${base}/v1/responses', {\n  method: 'POST',\n  headers: {\n    Authorization: 'Bearer ${tokenPlaceholder}',\n    'Content-Type': 'application/json'\n  },\n  body: JSON.stringify({\n    model: 'qwen3-0.6b-q4-k-m',\n    instructions: '请用简洁中文回答。',\n    input: '总结本地语音转写与文本润色的工作流程。',\n    max_output_tokens: 256,\n    stream: false\n  })\n})\nconsole.log(await res.json())`
      case 'realtime':
        return `// 1. 申请一次性票据\nconst ticketRes = await fetch('${base}/v1/realtime/tickets', {\n  method: 'POST',\n  headers: { Authorization: 'Bearer ${tokenPlaceholder}' }\n})\nconst { ticket } = await ticketRes.json()\n\n// 2. 建立 WebSocket 流式会话（zipformer-streaming-zh-en 真流式需 embedded 运行时，worker 模式将返回限制提示）\nconst ws = new WebSocket('${wsBase}/v1/realtime', ['voxkite.realtime.v1', \`voxkite.ticket.\${ticket}\`])\nws.onopen = () => {\n  ws.send(JSON.stringify({ type: 'session.start', model: 'zipformer-streaming-zh-en', sample_rate: 16000 }))\n  // ws.send(pcm16ArrayBuffer) // 发送二进制 PCM16 帧\n}\nws.onmessage = (ev) => console.log(JSON.parse(ev.data)) // transcript.partial / transcript.final`
      case 'embedding':
        return `const res = await fetch('${base}/v1/embedding/encode', {\n  method: 'POST',\n  headers: {\n    Authorization: 'Bearer ${tokenPlaceholder}',\n    'Content-Type': 'application/json'\n  },\n  body: JSON.stringify({ model: '${model}', profile: 'retrieval-query-v1', input: ['检查服务器磁盘空间'] })\n})\nconsole.log(await res.json())`
    }
  }

  // Go
  switch (selectedEndpoint.value) {
    case 'alignments':
      return `// Standard library only.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
)

func main() {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("model", "parakeet-tdt-0.6b-v3-int8"); err != nil {
		log.Fatal(err)
	}
	if err := form.WriteField("language", "en"); err != nil {
		log.Fatal(err)
	}
	if err := form.WriteField("text", "The sun was rising over the lake."); err != nil {
		log.Fatal(err)
	}
	wav, err := os.Open("sample.wav")
	if err != nil {
		log.Fatal(err)
	}
	defer wav.Close()
	part, err := form.CreateFormFile("file", "sample.wav")
	if err != nil {
		log.Fatal(err)
	}
	if _, err := io.Copy(part, wav); err != nil {
		log.Fatal(err)
	}
	if err := form.Close(); err != nil {
		log.Fatal(err)
	}

	req, err := http.NewRequest(http.MethodPost, "${base}/v1/audio/alignments", &body)
	if err != nil {
		log.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer ${tokenPlaceholder}")
	req.Header.Set("Content-Type", form.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		log.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		log.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		log.Fatalf("%d %s", resp.StatusCode, raw)
	}
	var data map[string]any
	if err := json.Unmarshal(raw, &data); err != nil {
		log.Fatal(err)
	}
	pretty, err := json.MarshalIndent(data, "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(pretty))
}
`
    case 'transcriptions':
      return `// 使用 multipart/form-data 向 ${base}/v1/audio/transcriptions 发送请求\n// 注意控制字段 (model, response_format) 必须位于 file 字段之前\n// Header: Authorization: Bearer ${tokenPlaceholder}`
    case 'speech':
      return `payload := strings.NewReader(\`{"model":"kokoro-int8-multi-lang-v1_1","input":"你好，Voxkite。","response_format":"wav"}\`)\nreq, _ := http.NewRequest(http.MethodPost, "${base}/v1/audio/speech", payload)\nreq.Header.Set("Authorization", "Bearer ${tokenPlaceholder}")\nreq.Header.Set("Content-Type", "application/json")\nresp, err := http.DefaultClient.Do(req)`
    case 'normalize':
      return `payload := strings.NewReader(\`{"text":"嗯 我们今天先把 redis 连接池修一下"}\`)\nreq, _ := http.NewRequest(http.MethodPost, "${base}/v1/text/normalize", payload)\nreq.Header.Set("Authorization", "Bearer ${tokenPlaceholder}")\nreq.Header.Set("Content-Type", "application/json")\nresp, err := http.DefaultClient.Do(req)`
    case 'rewrite':
      return `// 调用本地 LLM（如 qwen3-0.6b）进行 Smart / Rewrite 润色与术语保护\npayload := strings.NewReader(\`{"text":"嗯 我们今天先把 Voxkite 的 redis 连接池修一下","mode":"smart","style":"concise","protected_terms":["Voxkite"],"purpose":"general"}\`)\nreq, _ := http.NewRequest(http.MethodPost, "${base}/v1/text/rewrite", payload)\nreq.Header.Set("Authorization", "Bearer ${tokenPlaceholder}")\nreq.Header.Set("Content-Type", "application/json")\nresp, err := http.DefaultClient.Do(req)`
    case 'chat_completions':
      return `// 通用 OpenAI Chat Completions 兼容接口（亦支持 ${base}/openai/v1/chat/completions）\npayload := strings.NewReader(\`{"model":"qwen3-0.6b-q4-k-m","messages":[{"role":"system","content":"You are a concise assistant."},{"role":"user","content":"用一句话介绍本地推理的优势。"}],"temperature":0.7,"stream":false}\`)\nreq, _ := http.NewRequest(http.MethodPost, "${base}/v1/chat/completions", payload)\nreq.Header.Set("Authorization", "Bearer ${tokenPlaceholder}")\nreq.Header.Set("Content-Type", "application/json")\nresp, err := http.DefaultClient.Do(req)`
    case 'responses':
      return `// 兼容 OpenAI 新版 Responses API（亦支持 ${base}/openai/v1/responses）\npayload := strings.NewReader(\`{"model":"qwen3-0.6b-q4-k-m","instructions":"请用简洁中文回答。","input":"总结本地语音转写与文本润色的工作流程。","max_output_tokens":256,"stream":false}\`)\nreq, _ := http.NewRequest(http.MethodPost, "${base}/v1/responses", payload)\nreq.Header.Set("Authorization", "Bearer ${tokenPlaceholder}")\nreq.Header.Set("Content-Type", "application/json")\nresp, err := http.DefaultClient.Do(req)`
    case 'realtime':
      return `// 1. POST ${base}/v1/realtime/tickets（Header: Authorization: Bearer ${tokenPlaceholder}）获取一次性 ticket\n// 2. 使用 WebSocket 连接 ${wsBase}/v1/realtime，设置子协议：\n//    Sec-WebSocket-Protocol: voxkite.realtime.v1, voxkite.ticket.<TICKET>\n// 3. 发送 {"type":"session.start","model":"zipformer-streaming-zh-en","sample_rate":16000}（或 "sensevoice-int8"）\n//    并持续发送二进制 PCM16 帧，接收 transcript.partial / transcript.final\n// 注：zipformer-streaming-zh-en 真流式需在 embedded 运行时使用；默认 worker 模式会明确返回流式模式限制提示。`
    case 'embedding':
      return `payload := strings.NewReader(\`{"model":"${model}","profile":"retrieval-query-v1","input":["检查服务器磁盘空间"]}\`)\nreq, _ := http.NewRequest(http.MethodPost, "${base}/v1/embedding/encode", payload)\nreq.Header.Set("Authorization", "Bearer ${tokenPlaceholder}")\nreq.Header.Set("Content-Type", "application/json")\nresp, err := http.DefaultClient.Do(req)`
  }
})

const ownershipLabel = computed(() => {
  switch (devStore.endpointInfo.ownership) {
    case 'managed':
      return isEn.value ? 'Managed by Desktop' : '由 VoxKite 管理'
    case 'external':
      return isEn.value ? 'External Standalone Daemon' : '外部服务 · 只读'
    default:
      return isEn.value ? 'Disconnected' : '未连接'
  }
})

const portFallbackNotice = computed(
  () => devStore.endpointInfo.portFallbackNotice || runtimeStore.snapshot.portFallbackNotice || ''
)

const actualPortDisplay = computed(() => {
  if (devStore.endpointInfo.actualPort) return devStore.endpointInfo.actualPort
  if (runtimeStore.snapshot.actualPort) return runtimeStore.snapshot.actualPort
  const match = devStore.endpointInfo.endpoint.match(/:(\d+)$/)
  return match ? Number(match[1]) : 9981
})

watch(
  () => devStore.endpointInfo.preferredPort,
  (port) => {
    if (port && port > 0) {
      customPortInput.value = String(port)
    }
  },
  { immediate: true }
)

onMounted(() => {
  if (currentRoute?.query.tab === 'embedding') devStore.activeTab = 'embedding'
  void devStore.refreshServiceInfo()
})

watch(
  () => devStore.activeTab,
  (tab) => {
    if (tab === 'diagnostics' && !devStore.diagnosticsPreview) {
      void devStore.refreshDiagnosticsPreview()
    }
    if (tab === 'service') {
      void devStore.refreshServiceInfo()
    }
  }
)

async function copyText(key: string, text: string) {
  if (!text) return
  copyError.value = ''
  copiedKey.value = ''
  try {
    if (typeof navigator === 'undefined' || !navigator.clipboard?.writeText) {
      throw new Error('clipboard unavailable')
    }
    await navigator.clipboard.writeText(text)
  } catch {
    copyError.value = isEn.value
      ? 'Copy failed. Select the address or example above and copy it manually, then try again.'
      : '复制失败，请手动选中上方地址或示例复制后重试。'
    return
  }
  copiedKey.value = key
  window.setTimeout(() => {
    if (copiedKey.value === key) copiedKey.value = ''
  }, 1800)
}

async function handleCopyToken(scope: 'inference' | 'admin') {
  copyError.value = ''
  // 剪贴板不可用时不向后端拉取明文 Token，直接给出可恢复反馈（Token 仅显式点击复制时获取）。
  if (typeof navigator === 'undefined' || !navigator.clipboard?.writeText) {
    copyError.value = isEn.value
      ? 'Copy failed. The clipboard is unavailable; try again later.'
      : '复制失败，剪贴板不可用，请稍后重试。'
    return
  }
  const ok = await devStore.copyTokenToClipboard(scope)
  if (!ok) {
    if (!devStore.actionError) {
      copyError.value = isEn.value
        ? 'Copy failed. The token could not be copied; try again later.'
        : '复制失败，无法复制 Token，请稍后重试。'
    }
    return
  }
  const key = `token-${scope}`
  copiedKey.value = key
  window.setTimeout(() => {
    if (copiedKey.value === key) copiedKey.value = ''
  }, 1800)
}

async function handleToggleExternal() {
  if (devStore.actionBusy || devStore.endpointInfo.ownership === 'external') return
  const next = !devStore.endpointInfo.externalAccess
  await devStore.toggleExternalAccess(next)
}

async function handleSaveServicePort() {
  if (devStore.actionBusy || devStore.endpointInfo.ownership === 'external') return
  portValidationError.value = ''
  const raw = String(customPortInput.value ?? '').trim()
  const parsed = Number(raw)
  if (!raw || !Number.isInteger(parsed) || parsed < 1024 || parsed > 65535) {
    portValidationError.value = isEn.value
      ? 'Port must be an integer between 1024 and 65535'
      : '端口号须为 1024–65535 之间的整数'
    return
  }
  await devStore.setServicePort(parsed)
}

async function handleResetServicePort() {
  if (devStore.actionBusy || devStore.endpointInfo.ownership === 'external') return
  portValidationError.value = ''
  customPortInput.value = '9981'
  await devStore.setServicePort(0)
}

function cancelRotateTokens() {
  rotateConfirmOpen.value = false
}

async function confirmRotateTokens() {
  if (devStore.actionBusy) return
  rotateConfirmOpen.value = false
  await devStore.rotateTokens()
}

// 危险确认复用共享焦点工具：打开聚焦“取消”、Tab 循环、Esc 取消不调用、关闭返回触发点。
useDialogFocus(rotateDialogRef, computed(() => rotateConfirmOpen.value), {
  onEscape: cancelRotateTokens,
  initialFocusSelector: '[data-testid="cancel-rotate-btn"]'
})

function formatBytes(bytes: number | null | undefined): string {
  if (bytes === null || bytes === undefined || bytes < 0) return isEn.value ? 'Unknown' : '未知'
  if (bytes < 1024) return `${bytes} B`
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`
}
</script>

<template>
  <div class="space-y-4">
    <PageHeader
      :title="isEn ? 'Developer' : '开发者中心'"
      :subtitle="
        isEn
          ? 'Connect to the local AI service, inspect contracts, and test embeddings.'
          : '连接本地服务、查看 API 示例和排查问题。'
      "
    >
      <template #actions>
        <StatusIndicator v-if="!runtimeStore.isConnected" :status="runtimeStore.isConnected ? 'available' : 'unknown'" />
      </template>
    </PageHeader>

    <DeveloperTabs v-model="devStore.activeTab" :tabs="tabs" />

    <!-- 全局操作错误或提示 -->
    <div
      v-if="devStore.actionError"
      data-testid="dev-action-error"
      class="flex items-start gap-2.5 rounded-[var(--radius-card)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-4 py-3 text-sm text-[var(--danger)]"
    >
      <XCircle class="mt-0.5 h-4 w-4 shrink-0" />
      <div>
        <span class="font-semibold">{{ devStore.actionError.code }}：</span>
        <span>{{ devStore.actionError.message }}</span>
      </div>
    </div>

    <div
      v-if="devStore.actionNotice"
      class="flex items-start gap-2.5 rounded-[var(--radius-card)] border border-[var(--green-line)] bg-[var(--green-light)] px-4 py-3 text-sm text-[var(--green)]"
    >
      <ShieldCheck class="mt-0.5 h-4 w-4 shrink-0" />
      <span>{{ devStore.actionNotice }}</span>
    </div>

    <div
      v-if="copyError"
      data-testid="copy-error"
      role="alert"
      class="flex items-start gap-2.5 rounded-[var(--radius-card)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-4 py-3 text-sm text-[var(--danger)]"
    >
      <XCircle class="mt-0.5 h-4 w-4 shrink-0" />
      <span>{{ copyError }}</span>
    </div>

    <!-- Tab 1: 本地服务 & Token (UI08b) -->
    <div v-if="devStore.activeTab === 'service'" class="space-y-4">
      <section data-testid="developer-connect-panel" class="v-card p-5 space-y-4">
        <div>
          <h2 class="text-base font-semibold text-[var(--ink)]">
            {{ isEn ? 'Local service address' : '本地服务地址' }}
          </h2>
          <p class="mt-1 v-text-aux text-[var(--muted)]" data-testid="endpoint-access-summary">
            {{ devStore.endpointInfo.accessSummary }}
          </p>
          <p class="mt-1 flex flex-wrap items-center gap-1.5 v-text-aux text-[var(--muted)]">
            <span>{{ isEn ? 'Connection status:' : '连接状态：' }}</span>
            <span data-testid="connection-status-display" class="font-semibold text-[var(--ink)]">{{
              connectionStatusText
            }}</span>
          </p>
        </div>

        <div
          class="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] px-3.5 py-2.5"
        >
          <div class="flex items-center gap-2 min-w-0">
            <Network class="h-4 w-4 shrink-0 text-[var(--accent)]" />
            <code
              data-testid="endpoint-display"
              class="truncate font-mono text-sm text-[var(--ink)]"
            >
              {{ devStore.endpointInfo.endpoint || (isEn ? 'Not connected' : '尚未连接服务') }}
            </code>
          </div>
          <button
            type="button"
            data-testid="copy-endpoint-btn"
            class="v-btn v-btn-secondary py-1 px-2.5 v-text-aux"
            :disabled="!devStore.endpointInfo.endpoint"
            @click="copyText('endpoint', devStore.endpointInfo.endpoint)"
          >
            <Check v-if="copiedKey === 'endpoint'" class="h-3.5 w-3.5 text-[var(--green)]" />
            <Copy v-else class="h-3.5 w-3.5" />
            <span>{{
              copiedKey === 'endpoint' ? (isEn ? 'Copied' : '已复制') : isEn ? 'Copy address' : '复制地址'
            }}</span>
          </button>
        </div>

        <div
          v-if="portFallbackNotice"
          data-testid="port-fallback-notice"
          class="flex items-start gap-2 rounded-[var(--radius-control)] border border-[var(--warn-line)] bg-[var(--warn-light)] px-3 py-2 v-text-aux text-[var(--warn)]"
        >
          <AlertTriangle class="mt-0.5 h-4 w-4 shrink-0" />
          <span>{{ portFallbackNotice }}</span>
        </div>

        <div class="space-y-2 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3.5 py-3">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <div>
              <div class="text-sm font-medium text-[var(--ink)]">
                {{ isEn ? 'Runnable example' : '接入示例' }}
              </div>
              <div class="v-text-aux text-[var(--muted)]">
                {{
                  isEn
                    ? 'Uses the current address above. Keep your token in the VOXKITE_INFERENCE_TOKEN environment variable on this machine — never paste a real token here.'
                    : '先在本机设置环境变量 VOXKITE_INFERENCE_TOKEN。示例中不含真实令牌。'
                }}
              </div>
              <div v-if="!devStore.endpointInfo.endpoint" data-testid="connect-example-placeholder-note" class="mt-1 v-text-aux text-[var(--warn)]">
                {{
                  isEn
                    ? 'Not connected yet — the example uses a placeholder address and updates once the service connects.'
                    : '示例暂用占位地址。连接后将显示实际地址。'
                }}
              </div>
            </div>
            <button
              type="button"
              data-testid="copy-connect-example-btn"
              class="v-btn v-btn-secondary py-1 px-2.5 v-text-aux"
              @click="copyText('connect-example', connectExample)"
            >
              <Check v-if="copiedKey === 'connect-example'" class="h-3.5 w-3.5 text-[var(--green)]" />
              <Copy v-else class="h-3.5 w-3.5" />
              <span>{{
                copiedKey === 'connect-example'
                  ? isEn
                    ? 'Copied'
                    : '已复制'
                  : isEn
                    ? 'Copy example'
                    : '复制代码'
              }}</span>
            </button>
          </div>
          <pre
            data-testid="connect-example-code"
            class="overflow-x-auto rounded-[var(--radius-control)] bg-[var(--bg)] p-3 font-mono v-text-aux leading-relaxed text-[var(--ink)]"
            >{{ connectExample }}</pre
          >
        </div>

      </section>

      <section class="v-card p-5 space-y-4">
        <div>
          <h2 class="text-base font-semibold text-[var(--ink)]">
            {{ isEn ? 'Client Credentials & Token Security' : '访问令牌' }}
          </h2>
          <p class="mt-0.5 v-text-aux text-[var(--muted)]">
            {{ devStore.tokenSummary.tokenFileLabel || (isEn ? 'Private credentials file' : '本机凭据文件') }} ·
            {{ devStore.tokenSummary.notice || (isEn ? 'Masked' : '已隐藏') }}
          </p>
          <p class="mt-1 v-text-aux text-[var(--muted)]">
            {{
              isEn
                ? 'Tokens stay masked by default. A plain token is fetched only when you explicitly click Copy, and it is never logged or stored in this app.'
                : '令牌默认隐藏。点击复制时才读取明文，不写入日志或诊断包。'
            }}
          </p>
        </div>

        <div class="grid gap-3 md:grid-cols-2">
          <!-- Inference Token -->
          <div class="rounded-[var(--radius-control)] border border-[var(--line)] p-3.5 space-y-2">
            <div class="flex items-center justify-between">
              <span class="v-text-aux font-semibold text-[var(--ink)]">{{ isEn ? 'Inference token' : '推理令牌' }}</span>
              <span class="v-text-aux text-[var(--muted)]">/v1/audio/*, /v1/text/*, /v1/embedding/*</span>
            </div>
            <div class="flex items-center justify-between gap-2">
              <code data-testid="inference-token-masked" class="font-mono text-sm text-[var(--ink)]">
                {{ devStore.tokenSummary.available ? devStore.tokenSummary.inferenceMasked : '••••••••••••' }}
              </code>
              <button
                type="button"
                data-testid="copy-inference-token-btn"
                class="v-btn v-btn-secondary py-1 px-2.5 v-text-aux"
                :disabled="!devStore.tokenSummary.available"
                @click="handleCopyToken('inference')"
              >
                <Check v-if="copiedKey === 'token-inference'" class="h-3.5 w-3.5 text-[var(--green)]" />
                <Copy v-else class="h-3.5 w-3.5" />
                <span>{{
                  copiedKey === 'token-inference' ? (isEn ? 'Copied' : '已复制') : isEn ? 'Copy token' : '复制令牌'
                }}</span>
              </button>
            </div>
          </div>

          <!-- Admin Token -->
          <div class="rounded-[var(--radius-control)] border border-[var(--line)] p-3.5 space-y-2">
            <div class="flex items-center justify-between">
              <span class="v-text-aux font-semibold text-[var(--ink)]">{{ isEn ? 'Admin token' : '管理令牌' }}</span>
              <span class="v-text-aux text-[var(--muted)]">/v1/models/*/status, /v1/system/resources</span>
            </div>
            <div class="flex items-center justify-between gap-2">
              <code data-testid="admin-token-masked" class="font-mono text-sm text-[var(--ink)]">
                {{ devStore.tokenSummary.available ? devStore.tokenSummary.adminMasked : '••••••••••••' }}
              </code>
              <button
                type="button"
                data-testid="copy-admin-token-btn"
                class="v-btn v-btn-secondary py-1 px-2.5 v-text-aux"
                :disabled="!devStore.tokenSummary.available"
                @click="handleCopyToken('admin')"
              >
                <Check v-if="copiedKey === 'token-admin'" class="h-3.5 w-3.5 text-[var(--green)]" />
                <Copy v-else class="h-3.5 w-3.5" />
                <span>{{
                  copiedKey === 'token-admin' ? (isEn ? 'Copied' : '已复制') : isEn ? 'Copy token' : '复制令牌'
                }}</span>
              </button>
            </div>
          </div>
        </div>

      </section>

      <section
        data-testid="developer-management-panel"
        class="v-card space-y-4 border-[var(--danger-line)] p-5"
        aria-labelledby="developer-management-title"
      >
        <div>
          <h2 id="developer-management-title" class="flex items-center gap-2 text-base font-semibold text-[var(--ink)]">
            <AlertTriangle class="h-4 w-4 text-[var(--danger)]" aria-hidden="true" />
            {{ isEn ? 'Management (danger zone)' : '访问设置' }}
          </h2>
          <p class="mt-1 v-text-aux text-[var(--muted)]" data-testid="management-zone-desc">
            {{
              isEn
                ? 'Changing access, port or credentials affects external clients and may restart the managed service. External standalone services stay read-only here.'
                : '更改端口或令牌可能中断已连接的应用。只能修改由 VoxKite 管理的服务。'
            }}
          </p>
          <p class="mt-1 flex flex-wrap items-center gap-1.5 v-text-aux text-[var(--muted)]">
            <Lock class="h-3.5 w-3.5 shrink-0" aria-hidden="true" />
            <span>
              {{ isEn ? 'Service ownership:' : '服务来源：' }}
              <strong class="text-[var(--ink)]">{{ ownershipLabel }}</strong>
            </span>
          </p>
        </div>

        <div
          v-if="devStore.endpointInfo.readOnlyReason"
          data-testid="management-readonly-reason"
          class="flex items-start gap-2 rounded-[var(--radius-control)] border border-[var(--warn-line)] bg-[var(--warn-light)] px-3 py-2 v-text-aux text-[var(--warn)]"
        >
          <AlertTriangle class="mt-0.5 h-4 w-4 shrink-0" />
          <span>{{ devStore.endpointInfo.readOnlyReason }}</span>
        </div>

        <div class="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3.5 py-2.5">
          <div class="min-w-0">
            <div class="text-sm font-medium text-[var(--ink)]">
              {{ isEn ? 'External loopback access' : '允许本机其他应用访问' }}
            </div>
            <div class="v-text-aux text-[var(--muted)]">
              {{
                isEn
                  ? 'When enabled, local external clients can connect via the loopback port; closing it returns to desktop-internal credentials.'
                  : '只绑定 127.0.0.1，不提供局域网或公网访问。'
              }}
            </div>
          </div>
          <button
            type="button"
            role="switch"
            data-testid="external-access-toggle"
            :aria-checked="devStore.endpointInfo.externalAccess"
            :disabled="devStore.actionBusy || devStore.endpointInfo.ownership === 'external'"
            class="v-btn"
            :class="devStore.endpointInfo.externalAccess ? 'v-btn-primary' : 'v-btn-secondary'"
            @click="handleToggleExternal"
          >
            {{
              devStore.endpointInfo.externalAccess
                ? isEn
                  ? 'External Loopback Enabled'
                  : '已允许本机应用访问'
                : isEn
                  ? 'Enable External Access'
                  : '允许本机应用访问'
            }}
          </button>
        </div>

        <div class="flex flex-wrap items-center justify-between gap-3 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3.5 py-2.5">
          <div class="min-w-0">
            <div class="text-sm font-medium text-[var(--ink)]">
              {{ isEn ? 'Custom Service Port' : '自定义服务端口' }}
              <span class="ml-1.5 font-mono v-text-aux text-[var(--muted)]" data-testid="actual-port-display">
                ({{ isEn ? 'Current' : '当前端口' }}: {{ actualPortDisplay }})
              </span>
            </div>
            <div class="v-text-aux text-[var(--muted)]">
              {{
                isEn
                  ? 'Default 9981 (loopback only). Auto-increments up to +10 if occupied. After saving, external clients must use the new address.'
                  : '默认 9981（仅绑定 127.0.0.1 回环地址）；若被占用自动顺延最多 10 个端口。保存后外部客户端需改用新地址。'
              }}
            </div>
            <div v-if="portValidationError" class="mt-1 v-text-aux text-[var(--danger)]" data-testid="port-validation-error">
              {{ portValidationError }}
            </div>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <input
              v-model="customPortInput"
              type="number"
              min="1024"
              max="65535"
              data-testid="service-port-input"
              :aria-label="isEn ? 'Service port' : '服务端口'"
              :disabled="devStore.actionBusy || devStore.endpointInfo.ownership === 'external'"
              class="w-24 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] px-2.5 py-1.5 font-mono v-text-aux text-[var(--ink)]"
            />
            <button
              type="button"
              data-testid="save-service-port-btn"
              class="v-btn v-btn-primary py-1.5 px-3 v-text-aux"
              :disabled="devStore.actionBusy || devStore.endpointInfo.ownership === 'external'"
              @click="handleSaveServicePort"
            >
              {{ isEn ? 'Save Port' : '保存端口' }}
            </button>
            <button
              type="button"
              data-testid="reset-service-port-btn"
              class="v-btn v-btn-secondary py-1.5 px-3 v-text-aux"
              :disabled="devStore.actionBusy || devStore.endpointInfo.ownership === 'external'"
              @click="handleResetServicePort"
            >
              {{ isEn ? 'Reset 9981' : '恢复默认 9981' }}
            </button>
          </div>
        </div>

        <div class="flex flex-wrap items-center gap-2 border-t border-[var(--line)] pt-3">
          <button
            type="button"
            data-testid="rotate-tokens-btn"
            class="v-btn v-btn-secondary"
            :disabled="devStore.actionBusy || !devStore.tokenSummary.canRotate || devStore.endpointInfo.ownership === 'external'"
            @click="rotateConfirmOpen = true"
          >
            <RotateCcw class="h-3.5 w-3.5" />
            <span>{{ isEn ? 'Rotate Tokens' : '更换令牌' }}</span>
          </button>
          <button
            type="button"
            data-testid="open-service-management-btn"
            class="v-btn v-btn-secondary"
            @click="runtimeStore.openServiceDialog()"
          >
            <Server class="h-3.5 w-3.5" />
            <span>{{ isEn ? 'Manage service (stop / restart)' : '管理服务（停止 / 重启）' }}</span>
          </button>
          <span class="v-text-aux text-[var(--muted)]">
            {{
              isEn
                ? 'Stopping is handled in the service dialog above, with confirmation when tasks are active.'
                : '停止操作在服务对话框中进行；有活动任务时会要求额外确认。'
            }}
          </span>
        </div>

        <div
          v-if="rotateConfirmOpen"
          ref="rotateDialogRef"
          data-testid="rotate-confirm-dialog"
          role="dialog"
          aria-modal="true"
          aria-labelledby="rotate-confirm-title"
          class="fixed inset-0 z-50 flex items-center justify-center bg-[#17252E]/35 p-4"
        >
          <div class="v-card w-full max-w-[480px] p-5 shadow-xl">
            <h3 id="rotate-confirm-title" class="text-base font-semibold text-[var(--ink)]">
              {{ isEn ? 'Rotate credentials?' : '更换访问令牌？' }}
            </h3>
            <p class="mt-2 text-sm leading-relaxed text-[var(--muted)]">
              {{
                isEn
                  ? 'New credentials will be generated and the managed service restarted. The old token stops working immediately, so external clients must copy the new token afterwards. Cancelling changes nothing.'
                  : '旧令牌会失效，使用它的本机应用需换用新令牌。此操作会重启由 VoxKite 管理的服务。'
              }}
            </p>
            <div class="mt-4 flex flex-wrap items-center justify-end gap-2">
              <button
                type="button"
                data-testid="cancel-rotate-btn"
                class="v-btn v-btn-secondary"
                @click="cancelRotateTokens"
              >
                {{ isEn ? 'Cancel' : '取消' }}
              </button>
              <button
                type="button"
                data-testid="confirm-rotate-btn"
                class="v-btn v-btn-primary"
                :disabled="devStore.actionBusy"
                @click="confirmRotateTokens"
              >
                {{ isEn ? 'Confirm rotation' : '更换令牌' }}
              </button>
            </div>
          </div>
        </div>
      </section>
    </div>

    <!-- Endpoint selector, runnable example, then payload and response reference. -->
    <div v-if="devStore.activeTab === 'api'" class="api-workspace">
      <nav :aria-label="isEn ? 'Endpoints' : '接口列表'">
        <button
          v-for="ep in apiEndpoints"
          :key="ep.key"
          type="button"
          :data-testid="`api-endpoint-${ep.key}`"
          :aria-pressed="selectedEndpoint === ep.key"
          :title="ep.path"
          @click="selectedEndpoint = ep.key">
          <span class="method">{{ ep.method }}</span>
          <span>{{ ep.title }}</span>
        </button>
      </nav>
      <section data-testid="api-doc-panel" class="doc-panel">
        <div class="doc-top">
          <h2>{{ apiEndpoints.find(ep => ep.key === selectedEndpoint)?.title }}</h2>
          <div class="flex flex-wrap items-center gap-1.5">
            <span
              data-testid="api-doc-scope"
              class="inline-flex items-center gap-1 rounded-full bg-[var(--green-light)] px-2.5 py-0.5 v-text-aux font-medium text-[var(--green)]"
            >
              <KeyRound class="h-3 w-3" />
              Scope: {{ activeDoc.authScope }}
            </span>
            <span
              data-testid="api-doc-model"
              class="inline-flex items-center rounded-full border border-[var(--line)] bg-[var(--bg)] px-2.5 py-0.5 font-mono v-text-aux text-[var(--muted)]"
            >
              {{ isEn ? 'Model' : '模型' }}: {{ activeDoc.requiredModel }}
            </span>
          </div>
        </div>
        <div class="doc-address">
            <span
              data-testid="api-doc-method"
              class="method">
              {{ activeDoc.method }}
            </span>
            <code
              data-testid="api-doc-url"
              class="min-w-0 break-all font-mono v-text-aux font-medium text-[var(--ink)]"
            >
              {{ activeDocFullUrl }}
            </code>
            <button
              type="button"
              data-testid="copy-doc-url-btn"
              class="v-btn v-btn-secondary shrink-0 whitespace-nowrap py-0.5 px-2 v-text-aux"
              @click="copyText('doc-url', activeDocFullUrl)"
            >
              <Check v-if="copiedKey === 'doc-url'" class="h-3 w-3 text-[var(--green)]" />
              <Copy v-else class="h-3 w-3" />
              <span>{{ copiedKey === 'doc-url' ? (isEn ? 'Copied' : '已复制') : (isEn ? 'Copy URL' : '复制地址') }}</span>
            </button>
        </div>
        <div class="example-toolbar">
          <div class="segmented">
          <button
            v-for="lang in (['curl', 'go', 'python', 'javascript'] as APISnippetLanguage[])"
            :key="lang"
            type="button"
            :data-testid="`snippet-lang-${lang}`"
              :aria-pressed="selectedLang === lang" @click="selectedLang = lang">
              {{ { curl: 'cURL', go: 'Go', python: 'Python', javascript: 'JavaScript' }[lang] }}
            </button>
          </div>
          <button
            type="button"
            data-testid="copy-snippet-btn"
            class="inline-flex items-center gap-1 text-xs text-[var(--muted)]"
            @click="copyText('snippet', activeSnippet)"
          >
            <Check v-if="copiedKey === 'snippet'" class="h-3 w-3 text-[#4ADE80]" />
            <Copy v-else class="h-3 w-3" />
            <span>{{
              copiedKey === 'snippet' ? (isEn ? 'Copied' : '已复制') : isEn ? 'Copy code' : '复制代码'
            }}</span>
          </button>
        </div>
        <pre data-testid="api-snippet-code" class="example">{{ activeSnippet }}</pre>
        <p class="text-xs text-[var(--muted)]">
          {{ isEn ? 'Examples only. No requests are sent. Substitute your inference token locally.'
            : '这里只展示示例，不会发送请求。请在本机替换推理令牌。' }}
          <span v-if="!devStore.endpointInfo.endpoint">{{ isEn ? 'Connect to replace the example address.'
            : '示例暂用占位地址。连接后将显示实际地址。' }}</span>
        </p>
          <div class="min-w-0 space-y-2">
            <div class="v-text-aux font-semibold text-[var(--ink)]">
              {{ isEn ? 'Request Parameters' : '请求参数' }}
            </div>
            <div class="overflow-hidden rounded-[var(--radius-control)] border border-[var(--line)]">
              <table data-testid="api-doc-params" class="w-full table-fixed text-left v-text-aux">
                <thead class="bg-[var(--bg)] v-text-aux text-[var(--muted)]">
                  <tr class="border-b border-[var(--line)]">
                    <th class="w-[28%] px-2.5 py-1.5 font-medium">{{ isEn ? 'Field' : '字段' }}</th>
                    <th class="w-[20%] px-2 py-1.5 font-medium">{{ isEn ? 'Type' : '类型' }}</th>
                    <th class="w-[14%] px-2 py-1.5 font-medium">{{ isEn ? 'Req' : '必填' }}</th>
                    <th class="w-[38%] px-2.5 py-1.5 font-medium">{{ isEn ? 'Description' : '说明' }}</th>
                  </tr>
                </thead>
                <tbody class="divide-y divide-[var(--line)]">
                  <tr v-for="param in activeDoc.params" :key="param.name" class="align-top">
                    <td class="break-words px-2.5 py-1.5 font-mono v-text-aux text-[var(--ink)]">
                      {{ param.name }}
                    </td>
                    <td class="break-words px-2 py-1.5 font-mono v-text-aux text-[var(--muted)]">
                      {{ param.type }}
                    </td>
                    <td class="px-2 py-1.5 v-text-aux">
                      <span
                        class="whitespace-nowrap rounded px-1.5 py-0.5 v-text-aux font-medium"
                        :class="
                          param.required
                            ? 'bg-[var(--accent-light)] text-[var(--accent)]'
                            : 'bg-[var(--bg)] text-[var(--muted)]'
                        "
                      >
                        {{ param.required ? (isEn ? 'Yes' : '必填') : (isEn ? 'Opt' : '可选') }}
                      </span>
                    </td>
                    <td class="break-words px-2.5 py-1.5 v-text-aux leading-snug text-[var(--muted)]">
                      {{ param.desc }}
                    </td>
                  </tr>
                </tbody>
              </table>
            </div>
          </div>
        <details class="reference">
          <summary>{{ isEn ? 'Example response' : '返回示例' }}</summary>
            <p class="v-text-aux leading-relaxed text-[var(--muted)]">
              {{ activeDoc.responseDesc }}
            </p>
            <pre
              data-testid="api-doc-response"
              class="overflow-x-auto rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] p-3 font-mono v-text-aux leading-relaxed text-[var(--ink)]"
            >{{ activeDoc.responseExample }}</pre>
        </details>
        <details class="reference">
          <summary>{{ isEn ? 'Usage notes' : '使用说明' }}</summary>
        <div class="space-y-2.5">
          <div>
            <div class="v-text-aux font-semibold text-[var(--ink)]">
              {{ isEn ? 'Overview & Use Cases' : '功能作用与使用场景' }}
            </div>
            <p data-testid="api-doc-summary" class="mt-1 text-sm leading-relaxed text-[var(--ink)]">
              {{ activeDoc.summary }}
            </p>
            <div class="mt-2 flex flex-wrap gap-1.5">
              <span
                v-for="tag in activeDoc.useCases"
                :key="tag"
                class="rounded bg-[var(--bg)] px-2 py-0.5 v-text-aux text-[var(--muted)] border border-[var(--line)]"
              >
                {{ tag }}
              </span>
            </div>
          </div>

          <div class="rounded-[var(--radius-control)] bg-[var(--bg)] p-3 border border-[var(--line)]">
            <div class="v-text-aux font-semibold text-[var(--ink)]">
              {{ isEn ? 'How to Use & Notes' : '使用指引与注意事项' }}
            </div>
            <ol class="mt-1.5 list-decimal space-y-1 pl-4 v-text-aux leading-relaxed text-[var(--muted)]">
              <li v-for="(step, idx) in activeDoc.howToUse" :key="idx" class="break-words">
                {{ step }}
              </li>
            </ol>
          </div>
        </div>
        </details>
      </section>
    </div>

    <!-- Tab 3: Embedding Playground (T17) -->
    <div v-if="devStore.activeTab === 'embedding'" class="grid gap-4 lg:grid-cols-2">
      <section class="v-card p-5 space-y-3.5">
        <h2 class="text-base font-semibold text-[var(--ink)]">
          {{ isEn ? 'Embedding Playground' : '计算相似度' }}
        </h2>

        <div class="space-y-1">
          <label for="emb-model" class="block v-text-aux font-medium text-[var(--muted)]">
            {{ isEn ? 'Embedding model' : '向量模型' }}
          </label>
          <select
            id="emb-model"
            v-model="devStore.embeddingModelId"
            data-testid="embedding-model-select"
            class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-sm text-[var(--ink)]"
          >
            <option v-if="devStore.availableEmbeddingModels.length === 0" value="">
              {{ isEn ? 'No embedding model available' : '未找到可用的向量模型' }}
            </option>
            <option v-for="m in devStore.availableEmbeddingModels" :key="m.id" :value="m.id">
              {{ m.id }} ({{ m.state }})
            </option>
          </select>
        </div>

        <div class="grid gap-3 sm:grid-cols-3">
          <div class="space-y-1">
            <label for="emb-query-profile" class="block v-text-aux font-medium text-[var(--muted)]">
              {{ isEn ? 'Query profile' : '查询编码方式' }}
            </label>
            <select
              id="emb-query-profile"
              v-model="devStore.embeddingProfile"
              data-testid="embedding-query-profile"
              class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-2.5 py-2 v-text-aux"
            >
              <option v-for="p in profileOptions" :key="p.value" :value="p.value">
                {{ p.label }}
              </option>
            </select>
          </div>
          <div class="space-y-1">
            <label for="emb-cand-profile" class="block v-text-aux font-medium text-[var(--muted)]">
              {{ isEn ? 'Candidate profile' : '候选编码方式' }}
            </label>
            <select
              id="emb-cand-profile"
              v-model="devStore.candidateProfile"
              data-testid="embedding-candidate-profile"
              class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-2.5 py-2 v-text-aux"
            >
              <option v-for="p in profileOptions" :key="p.value" :value="p.value">
                {{ p.label }}
              </option>
            </select>
          </div>
          <div class="space-y-1">
            <label for="emb-dims" class="block v-text-aux font-medium text-[var(--muted)]">
              {{ isEn ? 'Dimensions' : '向量维度' }}
            </label>
            <select
              id="emb-dims"
              v-model.number="devStore.embeddingDimensions"
              data-testid="embedding-dimensions-select"
              class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-2.5 py-2 v-text-aux"
            >
              <option :value="0">{{ isEn ? 'Native dimensions' : '模型原生维度' }}</option>
              <option :value="1024">1024</option>
              <option :value="512">512</option>
              <option :value="256">256</option>
            </select>
          </div>
        </div>

        <div class="space-y-1">
          <label for="emb-query-text" class="block v-text-aux font-medium text-[var(--muted)]">
            {{ isEn ? 'Query' : '查询文本' }}
          </label>
          <input
            id="emb-query-text"
            v-model="devStore.queryText"
            data-testid="embedding-query-input"
            type="text"
            class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-sm"
          />
        </div>

        <div class="space-y-1">
          <label for="emb-cand-text" class="block v-text-aux font-medium text-[var(--muted)]">
            {{ isEn ? 'Candidates (one per line)' : '候选文本（每行一条）' }}
          </label>
          <textarea
            id="emb-cand-text"
            v-model="devStore.candidateTextInput"
            data-testid="embedding-candidates-input"
            rows="4"
            class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-sm"
          />
        </div>

        <div class="flex flex-wrap items-center justify-end gap-2 pt-1">
          <button
            v-if="devStore.queryResult && devStore.candidateResult"
            type="button"
            data-testid="recheck-space-btn"
            class="v-btn v-btn-secondary"
            @click="devStore.compareExistingSpaces()"
          >
            {{ isEn ? 'Recheck vector space' : '重新核对向量空间' }}
          </button>
          <button
            type="button"
            data-testid="run-embedding-btn"
            class="v-btn v-btn-primary"
            :disabled="devStore.embeddingBusy"
            @click="devStore.runEmbeddingPlayground()"
          >
            <RefreshCw v-if="devStore.embeddingBusy" class="h-3.5 w-3.5 animate-spin" />
            <span>{{ devStore.embeddingBusy ? (isEn ? 'Calculating…' : '正在计算…') : (isEn ? 'Calculate similarity' : '计算相似度') }}</span>
          </button>
        </div>
      </section>

      <section class="v-card p-5 space-y-3.5">
        <div class="flex items-center justify-between">
          <h2 class="text-base font-semibold text-[var(--ink)]">{{ isEn ? 'Results' : '相似度结果' }}</h2>
          <span
            v-if="devStore.queryResult"
            class="rounded-full bg-[var(--green-light)] px-2.5 py-0.5 v-text-aux font-medium text-[var(--green)]"
          >
            {{ devStore.queryResult.resolvedModel }} · {{ devStore.queryResult.dimensions }}D
          </span>
        </div>

        <div
          v-if="devStore.embeddingError"
          data-testid="embedding-error"
          class="flex items-start gap-2 rounded-[var(--radius-control)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2.5 v-text-aux text-[var(--danger)]"
        >
          <XCircle class="mt-0.5 h-4 w-4 shrink-0" />
          <div>
            <strong>{{ devStore.embeddingError.code }}：</strong>{{ devStore.embeddingError.message }}
          </div>
        </div>

        <div
          v-if="devStore.similarityError"
          data-testid="similarity-error"
          class="flex items-start gap-2 rounded-[var(--radius-control)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2.5 v-text-aux text-[var(--danger)]"
        >
          <AlertTriangle class="mt-0.5 h-4 w-4 shrink-0" />
          <div>
            <strong>{{ devStore.similarityError.code }}：</strong>{{ devStore.similarityError.message }}
          </div>
        </div>

        <div v-if="devStore.queryResult" class="space-y-2 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] p-3 v-text-aux">
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-[var(--muted)]">{{ isEn ? 'Query vector space ID:' : '向量空间 ID：' }}</span>
            <code data-testid="query-space-id" class="font-mono v-text-aux text-[var(--ink)]">
              {{ devStore.queryResult.vectorSpaceId }}
            </code>
          </div>
          <div class="flex flex-wrap items-center justify-between gap-2">
            <span class="text-[var(--muted)]">{{ isEn ? 'Model / profile:' : '模型版本和编码方式：' }}</span>
            <span class="font-mono v-text-aux text-[var(--ink)]">
              {{ devStore.queryResult.version || 'N/A' }} · {{ devStore.queryResult.profile }}
            </span>
          </div>
          <div>
            <span class="text-[var(--muted)]">{{ isEn ? 'Vector preview:' : '向量预览：' }}</span>
            <code class="mt-1 block truncate font-mono v-text-aux text-[var(--ink)]">
              [{{ devStore.queryResult.vectors[0]?.vectorPreview.map((v) => v.toFixed(4)).join(', ') }}]
            </code>
          </div>
        </div>

        <div v-if="devStore.similarityRows.length > 0" class="space-y-2.5">
          <div
            v-for="(row, idx) in devStore.similarityRows"
            :key="idx"
            data-testid="similarity-row"
            class="rounded-[var(--radius-control)] border border-[var(--line)] p-3 space-y-1.5"
          >
            <div class="flex items-center justify-between gap-3 text-sm">
              <span class="font-medium text-[var(--ink)] truncate">{{ row.text }}</span>
              <span v-if="row.similarity !== null" class="font-mono font-semibold text-[var(--accent)] tabular-nums">
                {{ row.similarity.toFixed(4) }}
              </span>
              <span v-else class="v-text-aux font-medium text-[var(--danger)]">{{ isEn ? 'Rejected' : '无法比较' }}</span>
            </div>
            <div v-if="row.similarity !== null" class="h-1.5 w-full overflow-hidden rounded-full bg-[var(--side)]">
              <div
                class="h-full rounded-full bg-[var(--accent)]"
                :style="{ width: `${Math.max(0, Math.min(100, row.similarity * 100))}%` }"
              />
            </div>
            <p v-if="row.error" class="v-text-aux text-[var(--danger)]">{{ row.error }}</p>
          </div>
        </div>

        <div
          v-else-if="!devStore.embeddingError"
          class="rounded-[var(--radius-control)] border border-dashed border-[var(--line)] p-6 text-center v-text-aux text-[var(--muted)]"
        >
          {{ isEn ? 'Select a model and enter text to compare vectors from the same space.' : '选好模型，输入查询文本和候选文本。只有同一向量空间的结果才能比较。' }}
        </div>
      </section>
    </div>

    <!-- Tab 4: 运行状态 -->
    <div v-if="devStore.activeTab === 'runtime'" class="v-card p-5 space-y-4">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 class="text-base font-semibold text-[var(--ink)]">{{ isEn ? 'Local service' : '本地服务运行状态' }}</h2>
          <p class="mt-0.5 v-text-aux text-[var(--muted)]">
            {{ isEn ? 'Includes the local service and its workers only.' : '仅统计本地服务及其工作进程。' }}
          </p>
        </div>
        <div class="flex items-center gap-2">
          <button type="button" class="v-btn v-btn-secondary" @click="runtimeStore.refreshSnapshot()">
            <RefreshCw class="h-3.5 w-3.5" />
            <span>{{ isEn ? 'Refresh status' : '刷新状态' }}</span>
          </button>
          <button
            type="button"
            class="v-btn v-btn-secondary"
            :disabled="runtimeStore.busy || !runtimeStore.isConnected"
            @click="runtimeStore.releaseIdleModels()"
          >
            {{ isEn ? 'Free idle memory' : '释放空闲内存' }}
          </button>
        </div>
      </div>

      <div class="grid gap-3 sm:grid-cols-4">
        <div class="rounded-[var(--radius-control)] border border-[var(--line)] p-3">
          <div class="v-text-aux text-[var(--muted)]">{{ isEn ? 'Connection' : '连接状态' }}</div>
          <div class="mt-1 text-base font-semibold text-[var(--ink)]">{{ runtimeStore.snapshot.connState }}</div>
        </div>
        <div class="rounded-[var(--radius-control)] border border-[var(--line)] p-3">
          <div class="v-text-aux text-[var(--muted)]">{{ isEn ? 'Memory' : '内存占用' }}</div>
          <div class="mt-1 text-base font-semibold text-[var(--ink)] tabular-nums">
            {{ formatBytes(runtimeStore.snapshot.resources.memoryBytes) }}
          </div>
        </div>
        <div class="rounded-[var(--radius-control)] border border-[var(--line)] p-3">
          <div class="v-text-aux text-[var(--muted)]">{{ isEn ? 'Active tasks' : '正在处理的任务' }}</div>
          <div class="mt-1 text-base font-semibold text-[var(--ink)] tabular-nums">
            {{ runtimeStore.snapshot.resources.activeTasks ?? '—' }}
          </div>
        </div>
        <div class="rounded-[var(--radius-control)] border border-[var(--line)] p-3">
          <div class="v-text-aux text-[var(--muted)]">{{ isEn ? 'Audio memory' : '音频内存' }}</div>
          <div class="mt-1 text-base font-semibold text-[var(--ink)] tabular-nums">
            {{ formatBytes(runtimeStore.snapshot.resources.audioBudget.usedBytes) }} /
            {{ formatBytes(runtimeStore.snapshot.resources.audioBudget.totalBytes) }}
          </div>
        </div>
      </div>

      <div class="space-y-2">
        <div class="v-text-aux font-semibold text-[var(--muted)]">{{ isEn ? 'Model status' : '模型状态' }}</div>
        <div
          v-if="!runtimeStore.snapshot.models?.length"
          class="rounded-[var(--radius-control)] border border-dashed border-[var(--line)] p-4 text-center v-text-aux text-[var(--muted)]"
        >
          {{ isEn ? 'No models found.' : '没有可显示的模型。' }}
        </div>
        <div
          v-for="m in runtimeStore.snapshot.models"
          :key="m.id"
          class="flex flex-wrap items-center justify-between gap-2 rounded-[var(--radius-control)] border border-[var(--line)] px-3.5 py-2.5 v-text-aux"
        >
          <div>
            <span class="font-mono font-semibold text-[var(--ink)]">{{ m.id }}</span>
            <span class="ml-2 text-[var(--muted)]">{{ m.task }} · {{ m.provider }}</span>
          </div>
          <div class="flex items-center gap-3">
            <span class="text-[var(--muted)]">refCount={{ m.refCount }}</span>
            <span
              class="rounded-full px-2 py-0.5 v-text-aux font-medium"
              :class="
                m.state === 'loaded'
                  ? 'bg-[var(--green-light)] text-[var(--green)]'
                  : 'bg-[var(--side)] text-[var(--muted)]'
              "
            >
              {{ m.state }}
            </span>
          </div>
        </div>
      </div>
    </div>

    <!-- Tab 5: 脱敏诊断导出 (§8.3) -->
    <div v-if="devStore.activeTab === 'diagnostics'" class="v-card p-5 space-y-4">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 class="text-base font-semibold text-[var(--ink)]">{{ isEn ? 'Preview diagnostics' : '预览诊断信息' }}</h2>
          <p class="mt-0.5 v-text-aux text-[var(--muted)]">
            {{ isEn ? 'Includes version, status and error codes. No tokens, text, audio, clipboard or full paths. Nothing is uploaded.' : '只包含版本、状态和错误码等诊断信息，不含访问令牌、原文、音频、剪贴板或用户完整路径。不自动上传。' }}
          </p>
        </div>
        <button
          type="button"
          data-testid="refresh-diagnostics-btn"
          class="v-btn v-btn-secondary"
          :disabled="devStore.diagnosticsBusy"
          @click="devStore.refreshDiagnosticsPreview()"
        >
          <RefreshCw class="h-3.5 w-3.5" />
          <span>{{ isEn ? 'Refresh preview' : '刷新预览' }}</span>
        </button>
      </div>

      <div
        v-if="devStore.diagnosticsError"
        class="flex items-start gap-2 rounded-[var(--radius-control)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2 v-text-aux text-[var(--danger)]"
      >
        <XCircle class="mt-0.5 h-4 w-4 shrink-0" />
        <span>{{ devStore.diagnosticsError.code }}: {{ devStore.diagnosticsError.message }}</span>
      </div>

      <pre
        data-testid="diagnostics-preview"
        class="max-h-72 overflow-auto rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--bg)] p-3.5 font-mono v-text-aux text-[var(--ink)]"
      >{{
        devStore.diagnosticsPreview
          ? JSON.stringify(devStore.diagnosticsPreview, null, 2)
          : (isEn ? 'Preview to check what will be included.' : '点击「刷新预览」查看将要导出的内容。')
      }}</pre>

      <div class="flex flex-wrap items-center gap-2.5 border-t border-[var(--line)] pt-3">
        <FileText class="h-4 w-4 shrink-0 text-[var(--muted)]" />
        <input
          v-model="devStore.exportPath"
          data-testid="diagnostics-export-path"
          type="text"
          class="min-w-[240px] flex-1 rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-1.5 font-mono v-text-aux"
          :placeholder="isEn ? 'Export JSON to…' : '导出 JSON 文件路径'"
        />
        <button
          type="button"
          data-testid="export-diagnostics-btn"
          class="v-btn v-btn-primary"
          :disabled="devStore.diagnosticsBusy"
          @click="devStore.exportDiagnostics()"
        >
          <Download class="h-3.5 w-3.5" />
          <span>{{ isEn ? 'Export diagnostics' : '导出诊断文件' }}</span>
        </button>
      </div>

      <div
        v-if="devStore.lastExportedPath"
        data-testid="diagnostics-exported-notice"
        class="flex items-center gap-2 v-text-aux text-[var(--green)]"
      >
        <KeyRound class="h-3.5 w-3.5" />
        <span>{{ isEn ? 'Exported to:' : '已导出至：' }}<code>{{ devStore.lastExportedPath }}</code></span>
      </div>
    </div>
  </div>
</template>

<style scoped>
.api-workspace { display:grid; grid-template-columns:minmax(10rem,25%) minmax(0,1fr); gap:26px; }
.api-workspace nav { border-right:1px solid var(--line); padding-right:24px; }
.api-workspace nav button { width:100%; text-align:left; display:flex; align-items:center; gap:11px; padding:12px;
  border-radius:10px; margin-bottom:4px; font-size:.81rem; }
.api-workspace nav button:hover { background:var(--surface); }
.api-workspace nav button[aria-pressed=true] { color:var(--accent); background:var(--accent-light); font-weight:500; }
.method { min-width:2rem; font:600 .68rem ui-monospace,monospace; color:var(--muted); }
[aria-pressed=true] .method,.doc-address .method { color:var(--accent); }
.doc-panel > * + * { margin-top:18px; }
.doc-top,.example-toolbar,.doc-address { display:flex; align-items:center; justify-content:space-between; flex-wrap:wrap; gap:8px; }
.doc-top h2 { font-size:1.1rem; font-weight:600; }
.doc-top span { background:transparent; padding:0; color:var(--muted); overflow-wrap:anywhere; }
.doc-address { background:var(--surface); padding:7px 14px; border-radius:10px; justify-content:flex-start; }
.doc-address button { margin-left:auto; background:none; border:none; color:var(--muted); box-shadow:none; }
.doc-address code { overflow-wrap:anywhere; }
.example, [data-testid=connect-example-code],[data-testid=diagnostics-preview],[data-testid=api-doc-response] {
  background:#121825; color:#d9e5f7; border:1px solid #303947; border-radius:14px; overflow:auto;
  padding:17px 21px; line-height:1.85; font-size:.765rem; max-height:21rem; white-space:pre-wrap; overflow-wrap:anywhere;
}
.reference { border-top:1px solid var(--line); padding-top:14px; font-size:var(--text-aux); }
.reference summary { font-weight:550; }
.reference[open] summary { margin-bottom:11px; }
.example-toolbar .segmented > button { font-size:.765rem; padding:5px 13px; }
[data-testid=api-doc-params] :is(td,th) { overflow-wrap:anywhere; white-space:normal; }
[data-testid=developer-connect-panel], [data-testid=developer-connect-panel] ~ section { border:0; padding:0 0 18px; }
[data-testid=developer-connect-panel] ~ section:not([role=dialog]) { border-top:1px solid var(--line); padding-top:18px; }
@container(max-width:42rem) {
 .api-workspace { grid-template-columns:minmax(0,1fr); gap:14px; }
 .api-workspace nav { display:grid; grid-template-columns:repeat(auto-fit,minmax(8rem,1fr)); gap:3px; padding:0; border:0; }
 .api-workspace nav button { padding:7px; gap:5px; margin:0; }
}
</style>
