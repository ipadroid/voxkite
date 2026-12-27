import { computed, ref } from 'vue'
import { defineStore } from 'pinia'
import { getDictationBridge } from '@/services/dictation'
import { getSpeechBridge } from '@/services/speech'
import { normalizeTextProcessingMode, usePreferenceStore } from '@/stores/preferences'
import { useRuntimeStore } from '@/stores/runtime'
import type { ASRTextEvent, SpeechMode } from '@/types/speech'
import type {
  DictationConfigView,
  DictationSessionSnapshot,
  DictationState,
  HotkeyConfig,
  HotkeyConflict,
  HotkeyUpdateRequest,
  VoiceCommands,
  VoicePhraseConfig,
  VoicePhrases,
  WakeStatus
} from '@/types/dictation'
import type { PermissionSummary, VoiceCommandLanguage } from '@/types/preferences'

function defaultSnapshot(): DictationSessionSnapshot {
  return {
    sessionId: '',
    generation: 0,
    state: 'idle',
    textMode: 'fast',
    target: {
      pid: 0,
      bundleId: '',
      appName: '',
      isEditable: false,
      isSecureField: false,
      verified: false
    },
    deliveryResult: {
      status: '',
      clipboardRestored: false,
      retainedForCopy: false
    },
    level: 0,
    durationMs: 0,
    updatedAt: new Date().toISOString()
  }
}

export type HotkeyParseReason =
  | 'empty'
  | 'single_key'
  | 'unknown_modifier'
  | 'invalid_key'
  | 'generic_modifier_only'

export interface ParsedHotkey {
  valid: boolean
  canonical: string
  modifierOnly?: string
  modifiers: string[]
  key?: string
  reason?: HotkeyParseReason
}

const MODIFIER_ONLY_ALIASES: Record<string, string> = {
  rightoption: 'RightOption',
  rightalt: 'RightOption',
  roption: 'RightOption',
  ralt: 'RightOption',
  leftoption: 'LeftOption',
  leftalt: 'LeftOption',
  loption: 'LeftOption',
  lalt: 'LeftOption',
  rightcommand: 'RightCommand',
  rightcmd: 'RightCommand',
  rcommand: 'RightCommand',
  rcmd: 'RightCommand',
  leftcommand: 'LeftCommand',
  leftcmd: 'LeftCommand',
  lcommand: 'LeftCommand',
  lcmd: 'LeftCommand',
  rightcontrol: 'RightControl',
  rightctrl: 'RightControl',
  rcontrol: 'RightControl',
  rctrl: 'RightControl',
  leftcontrol: 'LeftControl',
  leftctrl: 'LeftControl',
  lcontrol: 'LeftControl',
  lctrl: 'LeftControl',
  fn: 'Fn',
  globe: 'Fn'
}

function normalizeModifierToken(raw: string): string {
  switch (raw.trim().toLowerCase()) {
    case 'option':
    case 'alt':
      return 'Option'
    case 'cmd':
    case 'command':
    case 'meta':
    case 'super':
      return 'Cmd'
    case 'ctrl':
    case 'control':
      return 'Ctrl'
    case 'shift':
      return 'Shift'
    default:
      return ''
  }
}

function normalizePrimaryKey(raw: string): string {
  const s = raw.trim().toLowerCase()
  switch (s) {
    case 'space':
    case 'spacebar':
      return 'Space'
    case 'enter':
    case 'return':
      return 'Return'
    case 'tab':
      return 'Tab'
    case 'esc':
    case 'escape':
      return 'Esc'
    case 'backspace':
    case 'delete':
      return 'Backspace'
    default:
      if (/^f[1-9]$|^f1[0-2]$/.test(s)) return s.toUpperCase()
      if (/^[a-z0-9]$/.test(s)) return s.toUpperCase()
      return ''
  }
}

/** 与 Go platform.ParseHotkeySpec 镜像的纯函数校验（录入与本地冲突检测共用）。 */
export function parseHotkeySpec(raw: string): ParsedHotkey {
  const trimmed = (raw ?? '').trim()
  if (!trimmed) return { valid: false, canonical: '', modifiers: [], reason: 'empty' }
  const only = MODIFIER_ONLY_ALIASES[trimmed.toLowerCase()]
  if (only) {
    return { valid: true, canonical: only, modifierOnly: only, modifiers: [] }
  }
  const parts = trimmed.split('+')
  if (parts.length < 2) return { valid: false, canonical: '', modifiers: [], reason: 'single_key' }
  const modifiers: string[] = []
  for (const part of parts.slice(0, -1)) {
    const mod = normalizeModifierToken(part)
    if (!mod) return { valid: false, canonical: '', modifiers: [], reason: 'unknown_modifier' }
    if (!modifiers.includes(mod)) modifiers.push(mod)
  }
  const key = normalizePrimaryKey(parts[parts.length - 1] ?? '')
  if (!key) return { valid: false, canonical: '', modifiers, reason: 'invalid_key' }
  return { valid: true, canonical: [...modifiers, key].join('+'), modifiers, key }
}

export function canonicalHotkey(raw: string): string {
  return parseHotkeySpec(raw).canonical
}

const RESERVED_CODES: Record<string, string> = {
  'Cmd+Space': 'spotlight',
  'Cmd+Tab': 'app_switch',
  'Cmd+Q': 'quit',
  'Cmd+W': 'close_window',
  'Cmd+V': 'paste',
  Esc: 'esc'
}

/** 返回系统保留组合的代码（如 spotlight），非保留返回 null。 */
export function systemReservedCode(raw: string): string | null {
  const parsed = parseHotkeySpec(raw)
  if (!parsed.valid) return null
  return RESERVED_CODES[parsed.canonical] ?? null
}

const CAP_LABELS: Record<string, string> = {
  RightOption: '右 Option',
  LeftOption: '左 Option',
  RightCommand: '右 ⌘',
  LeftCommand: '左 ⌘',
  RightControl: '右 ⌃',
  LeftControl: '左 ⌃',
  Fn: 'Fn',
  Option: 'Option',
  Cmd: '⌘',
  Ctrl: '⌃',
  Shift: '⇧',
  Space: '空格',
  Return: '⏎',
  Tab: 'Tab',
  Backspace: '⌫',
  Esc: 'Esc'
}

/** 把 Hotkey 字符串拆成键帽标签（如 RightOption -> [右 Option]，Option+Space -> [Option, 空格]）。 */
export function formatHotkeyCaps(raw: string, locale = 'zh-CN'): string[] {
  const labels = locale === 'en'
    ? { ...CAP_LABELS, RightOption: 'Right Option', LeftOption: 'Left Option', Space: 'Space' }
    : CAP_LABELS
  const parsed = parseHotkeySpec(raw)
  if (parsed.modifierOnly) return [labels[parsed.modifierOnly] ?? parsed.modifierOnly]
  if (!parsed.valid) {
    return (raw ?? '')
      .split('+')
      .map((p) => p.trim())
      .filter(Boolean)
      .map((p) => labels[p] ?? p)
  }
  return [...parsed.modifiers.map((m) => labels[m] ?? m), labels[parsed.key ?? ''] ?? parsed.key ?? '']
}

export function formatHotkeyLabel(raw: string, locale = 'zh-CN'): string {
  return formatHotkeyCaps(raw, locale).join(' + ')
}

/** 录入松开确认时的校验：合法性、系统保留、与另一启用快捷键重复。 */
export function validateRecordedHotkey(
  candidate: string,
  other?: { value: string; enabled: boolean }
): { ok: boolean; code: string } {
  const parsed = parseHotkeySpec(candidate)
  if (!parsed.valid) return { ok: false, code: parsed.reason ?? 'invalid_format' }
  const reserved = systemReservedCode(candidate)
  if (reserved) return { ok: false, code: `reserved_${reserved}` }
  if (other?.enabled && other.value.trim()) {
    const otherParsed = parseHotkeySpec(other.value)
    if (otherParsed.valid && otherParsed.canonical === parsed.canonical) {
      return { ok: false, code: 'duplicate' }
    }
  }
  return { ok: true, code: '' }
}

export function detectLocalHotkeyConflicts(cfg: HotkeyConfig): HotkeyConflict[] {
  const conflicts: HotkeyConflict[] = []
  const check = (field: string, value: string, enabled: boolean, emptyMsg: string) => {
    if (!enabled) return
    const parsed = parseHotkeySpec(value)
    if (!parsed.valid) {
      conflicts.push({
        field,
        code: 'invalid_format',
        message: parsed.reason === 'empty' ? emptyMsg : `快捷键格式无效（${value.trim() || '空'}），请重新录入`,
        severity: 'error'
      })
      return
    }
    if (systemReservedCode(value)) {
      conflicts.push({
        field,
        code: 'system_reserved',
        message: '可能与系统保留快捷键冲突',
        severity: 'warning'
      })
    }
  }
  check('pttHotkey', cfg.pttHotkey, cfg.pttEnabled, '按住说话快捷键不能为空')
  check('toggleHotkey', cfg.toggleHotkey, cfg.toggleEnabled, '切换录音快捷键不能为空')
  const ptt = parseHotkeySpec(cfg.pttHotkey)
  const toggle = parseHotkeySpec(cfg.toggleHotkey)
  if (
    cfg.pttEnabled &&
    cfg.toggleEnabled &&
    ptt.valid &&
    toggle.valid &&
    ptt.canonical === toggle.canonical
  ) {
    conflicts.push({
      field: 'toggleHotkey',
      code: 'duplicate',
      message: '按住说话与切换录音快捷键不能相同',
      severity: 'error'
    })
  }
  return conflicts
}

export type TrialState = 'idle' | 'starting' | 'recording' | 'finalizing' | 'completed' | 'error'
export type TrialErrorCode = 'busy' | 'microphone' | 'model' | 'failed' | null
export type VoiceCommandsErrorCode = 'unsupported' | 'failed' | null
export type WakeErrorCode = 'unsupported' | 'failed' | null
export type VoicePhrasesErrorCode =
  | 'unsupported'
  | 'failed'
  | 'invalid'
  | 'duplicate'
  | 'model'
  | 'pronunciation'
  | 'storage'
  | null

function cloneVoicePhrases(src: VoicePhrases): VoicePhrases {
  return {
    zh: {
      wake: src.zh.wake,
      finish: src.zh.finish,
      cancel: src.zh.cancel
    },
    en: {
      wake: src.en.wake,
      finish: src.en.finish,
      cancel: src.en.cancel
    }
  }
}

function normalizeVoicePhrases(raw: unknown): VoicePhrases | null {
  if (!raw || typeof raw !== 'object') return null
  const obj = raw as Record<string, unknown>
  const zh = obj.zh as Record<string, unknown> | undefined
  const en = obj.en as Record<string, unknown> | undefined
  if (!zh || !en) return null
  if (
    typeof zh.wake !== 'string' ||
    typeof zh.finish !== 'string' ||
    typeof zh.cancel !== 'string' ||
    typeof en.wake !== 'string' ||
    typeof en.finish !== 'string' ||
    typeof en.cancel !== 'string'
  ) {
    return null
  }
  return {
    zh: { wake: zh.wake, finish: zh.finish, cancel: zh.cancel },
    en: { wake: en.wake, finish: en.finish, cancel: en.cancel }
  }
}

const VOICE_PHRASE_ERRORS: ReadonlySet<NonNullable<VoicePhraseConfig['error']>> = new Set([
  'invalid',
  'duplicate',
  'model',
  'pronunciation',
  'storage'
])

function normalizeVoicePhraseConfig(raw: unknown): VoicePhraseConfig | null {
  if (!raw || typeof raw !== 'object') return null
  const obj = raw as Record<string, unknown>
  const current = normalizeVoicePhrases(obj.current)
  const defaults = normalizeVoicePhrases(obj.defaults)
  if (!current || !defaults) return null
  const error =
    typeof obj.error === 'string' &&
    VOICE_PHRASE_ERRORS.has(obj.error as NonNullable<VoicePhraseConfig['error']>)
      ? (obj.error as NonNullable<VoicePhraseConfig['error']>)
      : undefined
  const field = typeof obj.field === 'string' ? obj.field : undefined
  return {
    current,
    defaults,
    ...(field ? { field } : {}),
    ...(error ? { error } : {})
  }
}

const WAKE_PHASES: ReadonlySet<WakeStatus['phase']> = new Set([
  'off',
  'starting',
  'listening',
  'paused',
  'error',
  'installing'
])

const WAKE_REASONS: ReadonlySet<WakeStatus['reason']> = new Set([
  '',
  'model',
  'permission',
  'locked',
  'external',
  'busy',
  'playback',
  'device',
  'detector',
  'download',
  'commands',
  'storage',
  'unsupported'
])

export function normalizeWakeStatus(raw: unknown): WakeStatus | null {
  if (!raw || typeof raw !== 'object') return null
  const obj = raw as Record<string, unknown>
  const phase = typeof obj.phase === 'string' && WAKE_PHASES.has(obj.phase as WakeStatus['phase'])
    ? (obj.phase as WakeStatus['phase'])
    : 'off'
  const reason = typeof obj.reason === 'string' && WAKE_REASONS.has(obj.reason as WakeStatus['reason'])
    ? (obj.reason as WakeStatus['reason'])
    : ''
  return {
    enabled: Boolean(obj.enabled),
    installed: Boolean(obj.installed),
    phase,
    reason,
    zhPhrase: typeof obj.zhPhrase === 'string' ? obj.zhPhrase : '',
    enPhrase: typeof obj.enPhrase === 'string' ? obj.enPhrase : ''
  }
}

export function isVoiceCommandLanguage(value: unknown): value is VoiceCommandLanguage {
  return value === 'zh' || value === 'en' || value === 'zh-en'
}

export function isVoiceCommands(value: unknown): value is VoiceCommands {
  return value === 'off' || isVoiceCommandLanguage(value)
}

/** 缺失或未知值按 off 读取，与后端旧配置兼容。 */
export function normalizeVoiceCommands(value: unknown): VoiceCommands {
  return isVoiceCommands(value) ? value : 'off'
}

/** 缺失或未知值按 zh-en 作为首次开启默认语言。 */
export function normalizeVoiceCommandLanguage(value: unknown): VoiceCommandLanguage {
  return isVoiceCommandLanguage(value) ? value : 'zh-en'
}

export const useDictationStore = defineStore('dictation', () => {
  const hotkey = ref<HotkeyConfig>({
    pttHotkey: 'RightOption',
    toggleHotkey: 'Option+Space',
    pttEnabled: true,
    toggleEnabled: true
  })
  const preferenceStore = usePreferenceStore()
  // 复用 preferenceStore.preferences.textProcessing.defaultMode 作为唯一已保存数据源，避免双副本漂移。
  const textMode = computed<string>({
    get: () => normalizeTextProcessingMode(preferenceStore.preferences.textProcessing?.defaultMode),
    set: (mode: string) => {
      preferenceStore.commitDefaultMode(normalizeTextProcessingMode(mode))
    }
  })
  const modeSaving = computed(() => preferenceStore.prefsSaving)
  let configRequestSeq = 0
  const hudStyle = ref('capsule')
  const styleBusy = ref(false)
  const styleFailed = ref(false)
  const showHud = ref<boolean>(true)
  // 语音控制为独立持久化偏好，不受快捷键草稿/回滚影响；关闭总开关时保留上次选择的语言。
  const voiceCommands = ref<VoiceCommands>('off')
  const voiceCommandLanguage = ref<VoiceCommandLanguage>('zh-en')
  const voiceCommandsEnabled = computed(() => voiceCommands.value !== 'off')
  const voiceCommandsLoading = ref<boolean>(false)
  const voiceCommandsLoadFailed = ref(false)
  const voiceCommandsSaving = ref<boolean>(false)
  const voiceCommandsError = ref<VoiceCommandsErrorCode>(null)
  const voiceCommandsErrorDetail = ref<string>('')
  const lastAttemptedVoiceCommands = ref<VoiceCommands | null>(null)
  let voiceCommandsSeq = 0
  // 唤醒词状态：默认关闭，仅通过独立入口开启；关总开关同步关闭，重开不自动恢复。
  const wakeStatus = ref<WakeStatus | null>(null)
  const wakeLoading = ref<boolean>(false)
  const wakeLoadFailed = ref<boolean>(false)
  const wakeActionBusy = ref<boolean>(false)
  const wakeSupported = ref<boolean>(true)
  const wakeError = ref<WakeErrorCode>(null)
  const wakeErrorDetail = ref<string>('')
  const lastWakeAction = ref<
    { kind: 'toggle'; enabled: boolean } | { kind: 'install' } | { kind: 'cancel' } | null
  >(null)
  const wakeEnabled = computed(() => Boolean(wakeStatus.value?.enabled))
  const wakeInstalled = computed(() => Boolean(wakeStatus.value?.installed))
  const wakePhase = computed<WakeStatus['phase']>(() => wakeStatus.value?.phase ?? 'off')
  const wakeReason = computed<WakeStatus['reason']>(() => wakeStatus.value?.reason ?? '')
  let wakeSeq = 0
  let wakeLoadSeq = 0
  let wakeUnsub: (() => void) | null = null
  // 自定义唤醒/结束/取消口令配置（权威值来自后端 GetVoicePhrases / SetVoicePhrases）
  const voicePhrasesConfig = ref<VoicePhraseConfig | null>(null)
  const voicePhrasesLoading = ref<boolean>(false)
  const voicePhrasesLoadFailed = ref<boolean>(false)
  const voicePhrasesSaving = ref<boolean>(false)
  const voicePhrasesSupported = ref<boolean>(true)
  const voicePhrasesError = ref<VoicePhrasesErrorCode>(null)
  const voicePhrasesErrorField = ref<string>('')
  const voicePhrasesErrorDetail = ref<string>('')
  const lastAttemptedVoicePhrases = ref<VoicePhrases | null>(null)
  let voicePhrasesSeq = 0
  let voicePhrasesLoadSeq = 0
  const conflicts = ref<HotkeyConflict[]>([])
  const permissions = ref<PermissionSummary | null>(null)
  const snapshot = ref<DictationSessionSnapshot>(defaultSnapshot())
  const previewVisible = ref<boolean>(false)
  const saving = ref<boolean>(false)
  const saveSuccess = ref<boolean>(false)
  const saveWarning = ref<string | null>(null)
  const error = ref<string | null>(null)
  const lastSavedHotkey = ref<HotkeyConfig>({ ...hotkey.value })
  const shortcutCaptureActive = ref<boolean>(false)
  const shortcutCaptureError = ref<string | null>(null)
  // 页内试用：独立 Speech/ASR 会话，结果只留本页，永不触碰全局投递/剪贴板/历史。
  const trialState = ref<TrialState>('idle')
  const trialText = ref<string>('')
  const trialPartial = ref<string>('')
  const trialError = ref<string | null>(null)
  const trialErrorCode = ref<TrialErrorCode>(null)
  const trialSessionId = ref<string>('')
  let trialGeneration = 0
  let trialUnsubs: Array<() => void> = []
  let unsub: (() => void) | null = null
  let autoDismissTimer: number | null = null

  function clearAutoDismiss() {
    if (autoDismissTimer !== null) {
      window.clearTimeout(autoDismissTimer)
      autoDismissTimer = null
    }
  }

  const isActive = computed(() => {
    const st = snapshot.value.state
    return st === 'preparing' || st === 'recording' || st === 'finalizing' || st === 'rewriting' || st === 'delivering'
  })

  const trialActive = computed(
    () =>
      trialState.value === 'starting' ||
      trialState.value === 'recording' ||
      trialState.value === 'finalizing'
  )

  const retainedText = computed(() => {
    const snap = snapshot.value
    if (snap.deliveryResult?.retainedForCopy && snap.selectedText) {
      return snap.selectedText
    }
    if ((snap.state === 'failed' || snap.deliveryResult?.status === 'blocked') && snap.selectedText) {
      return snap.selectedText
    }
    return ''
  })

  const hudVisible = computed(() => {
    if (previewVisible.value) return true
    if (!showHud.value) return false
    return snapshot.value.state !== 'idle'
  })

  function subscribeEvents() {
    if (unsub) return
    unsub = getDictationBridge().onDictationState((snap) => {
      applySnapshot(snap)
    })
  }

  function unsubscribeEvents() {
    if (unsub) {
      unsub()
      unsub = null
    }
  }

  function applySnapshot(snap: DictationSessionSnapshot) {
    if (!snap) return
    // 防迟到回调：仅接受同 generation 或更新的 generation（preview / dismiss idle generation=0 例外）
    if (
      snap.generation > 0 &&
      snapshot.value.generation > 0 &&
      snap.generation < snapshot.value.generation
    ) {
      return
    }
    clearAutoDismiss()
    if (snap.sessionId !== 'hud-preview') previewVisible.value = false
    snapshot.value = snap

    // 真实会话成功安全上屏后 3.5 秒自动收起 HUD（预览态、拦截保留态和失败态不自动收起）
    if (
      !previewVisible.value &&
      snap.state === 'completed' &&
      snap.deliveryResult?.status === 'delivered'
    ) {
      autoDismissTimer = window.setTimeout(() => {
        autoDismissTimer = null
        void hideHudPreview()
      }, 3500)
    }
  }

  async function loadConfig() {
    const reqSeq = ++configRequestSeq
    const startModeSeq = preferenceStore.getModeMutationSeq()
    const voiceSeqAtStart = voiceCommandsSeq
    voiceCommandsLoading.value = true
    error.value = null
    try {
      const cfg: DictationConfigView = await getDictationBridge().getConfig()
      if (reqSeq !== configRequestSeq) {
        return
      }
      hotkey.value = { ...cfg.hotkey }
      lastSavedHotkey.value = { ...cfg.hotkey }
      preferenceStore.syncLoadedDefaultMode(cfg.textMode, startModeSeq)
      showHud.value = cfg.showHud
      hudStyle.value = cfg.hudStyle || 'capsule'
      conflicts.value = cfg.conflicts || []
      permissions.value = cfg.permissions
      if (cfg.state) {
        snapshot.value = cfg.state
      }
      // 旧服务缺字段按 off；加载期间若已发生语音控制写入，则丢弃这份迟到的旧值。
      if (voiceSeqAtStart === voiceCommandsSeq && !voiceCommandsSaving.value) {
        voiceCommandsLoadFailed.value = false
        const loadedMode = normalizeVoiceCommands(cfg.voiceCommands)
        voiceCommands.value = loadedMode
        if (isVoiceCommandLanguage(loadedMode)) {
          voiceCommandLanguage.value = loadedMode
        } else {
          voiceCommandLanguage.value = normalizeVoiceCommandLanguage(cfg.voiceCommandLanguage)
        }
        voiceCommandsError.value = null
        voiceCommandsErrorDetail.value = ''
        lastAttemptedVoiceCommands.value = null
      }
    } catch (err) {
      if (reqSeq === configRequestSeq) {
        error.value = err instanceof Error ? err.message : String(err)
        if (voiceSeqAtStart === voiceCommandsSeq && !voiceCommandsSaving.value) {
          voiceCommandsLoadFailed.value = true
        }
      }
    } finally {
      if (reqSeq === configRequestSeq) {
        voiceCommandsLoading.value = false
      }
    }
  }

  function validateConflictsLocally() {
    conflicts.value = detectLocalHotkeyConflicts(hotkey.value)
  }

  async function saveHotkeyConfig() {
    validateConflictsLocally()
    if (conflicts.value.some((c) => c.severity === 'error')) {
      return false
    }
    saving.value = true
    saveSuccess.value = false
    saveWarning.value = null
    error.value = null
    const previous = { ...lastSavedHotkey.value }
    try {
      const req: HotkeyUpdateRequest = {
        pttHotkey: hotkey.value.pttHotkey,
        toggleHotkey: hotkey.value.toggleHotkey,
        pttEnabled: hotkey.value.pttEnabled,
        toggleEnabled: hotkey.value.toggleEnabled,
        showHud: showHud.value,
        textMode: textMode.value
      }
      const res = await getDictationBridge().updateHotkey(req)
      if (!res.saved) {
        // 注册失败（含权限缺失）：后端已恢复旧配置，前端同步恢复旧键，不得假报生效。
        hotkey.value = { ...previous }
        conflicts.value = res.conflicts || []
        saveSuccess.value = false
        saveWarning.value = res.warning || null
        return false
      }
      hotkey.value = { ...res.config }
      lastSavedHotkey.value = { ...res.config }
      conflicts.value = res.conflicts || []
      saveSuccess.value = true
      saveWarning.value = res.warning || null
      return true
    } catch (err) {
      hotkey.value = { ...previous }
      error.value = err instanceof Error ? err.message : String(err)
      return false
    } finally {
      saving.value = false
    }
  }

  /**
   * 独立即时保存语音控制模式：保存期间防重入，失败回滚到原值并保留记忆语言，可重试；
   * 旧服务缺桥接时不假报成功。不重新注册快捷键，也不重启服务。
   */
  async function saveVoiceCommands(next: VoiceCommands): Promise<boolean> {
    if (!isVoiceCommands(next)) return false
    if (voiceCommandsSaving.value) return false
    if (next === voiceCommands.value && voiceCommandsError.value === null) return true
    const bridge = getDictationBridge()
    const previousMode = voiceCommands.value
    const previousLang = voiceCommandLanguage.value
    lastAttemptedVoiceCommands.value = next
    if (typeof bridge.setVoiceCommands !== 'function') {
      voiceCommands.value = previousMode
      voiceCommandLanguage.value = previousLang
      voiceCommandsError.value = 'unsupported'
      voiceCommandsErrorDetail.value = ''
      return false
    }
    const seq = ++voiceCommandsSeq
    voiceCommandsSaving.value = true
    voiceCommands.value = next
    if (isVoiceCommandLanguage(next)) {
      voiceCommandLanguage.value = next
    }
    voiceCommandsError.value = null
    voiceCommandsErrorDetail.value = ''
    try {
      await bridge.setVoiceCommands(next)
      if (seq === voiceCommandsSeq) {
        lastAttemptedVoiceCommands.value = null
        // 关闭总开关会同步关闭唤醒，重新打开时不会自动恢复。
        if (next === 'off' && wakeStatus.value?.enabled) {
          wakeSeq += 1
          wakeStatus.value = {
            ...wakeStatus.value,
            enabled: false,
            phase: wakeStatus.value.phase === 'installing' ? 'installing' : 'off',
            reason: wakeStatus.value.phase === 'installing' ? wakeStatus.value.reason : ''
          }
          if (typeof bridge.getWakeStatus === 'function') {
            void loadWakeStatus()
          }
        }
      }
      return seq === voiceCommandsSeq
    } catch (err) {
      if (seq === voiceCommandsSeq) {
        voiceCommands.value = previousMode
        voiceCommandLanguage.value = previousLang
        voiceCommandsError.value = 'failed'
        voiceCommandsErrorDetail.value = err instanceof Error ? err.message : String(err)
      }
      return false
    } finally {
      // 递增序号使保存期间发起的迟到配置加载不会覆盖本次结果。
      if (seq === voiceCommandsSeq) {
        voiceCommandsSaving.value = false
        voiceCommandsSeq += 1
      }
    }
  }

  async function setVoiceCommandsEnabled(enabled: boolean): Promise<boolean> {
    return saveVoiceCommands(enabled ? voiceCommandLanguage.value : 'off')
  }

  async function retryVoiceCommands(): Promise<boolean> {
    const next = lastAttemptedVoiceCommands.value
    if (!next) return false
    return saveVoiceCommands(next)
  }

  function applyWakeStatus(next: WakeStatus | null) {
    if (!next) return
    wakeStatus.value = next
    wakeLoadFailed.value = false
    wakeSupported.value = true
    if (next.phase === 'error') {
      if (next.reason === 'unsupported') {
        wakeSupported.value = false
        wakeError.value = 'unsupported'
        wakeErrorDetail.value = ''
      }
    } else if (wakeError.value === 'failed' || wakeError.value === 'unsupported') {
      // 状态事件推进到正常阶段后清理陈旧错误
      wakeError.value = null
      wakeErrorDetail.value = ''
    }
  }

  function subscribeWakeEvents() {
    if (wakeUnsub) return
    const bridge = getDictationBridge()
    if (typeof bridge.onWakeStatus !== 'function') {
      return
    }
    const off = bridge.onWakeStatus((raw) => {
      const normalized = normalizeWakeStatus(raw)
      if (!normalized) return
      // 事件推送视为最新权威状态，递增序号丢弃更早发起的未决响应
      wakeSeq += 1
      applyWakeStatus(normalized)
    })
    wakeUnsub = typeof off === 'function' ? off : () => {}
  }

  function unsubscribeWakeEvents() {
    if (wakeUnsub) {
      wakeUnsub()
      wakeUnsub = null
    }
  }

  async function loadWakeStatus(): Promise<boolean> {
    const bridge = getDictationBridge()
    if (typeof bridge.getWakeStatus !== 'function') {
      wakeSupported.value = false
      wakeLoadFailed.value = false
      wakeStatus.value = null
      wakeError.value = 'unsupported'
      wakeErrorDetail.value = ''
      return false
    }
    const seq = ++wakeSeq
    const loadSeq = ++wakeLoadSeq
    wakeLoading.value = true
    try {
      const raw = await bridge.getWakeStatus()
      if (seq !== wakeSeq) return false
      const normalized = normalizeWakeStatus(raw)
      if (!normalized) {
        wakeLoadFailed.value = true
        wakeError.value = 'failed'
        wakeErrorDetail.value = 'Invalid wake status payload'
        return false
      }
      applyWakeStatus(normalized)
      wakeError.value = normalized.reason === 'unsupported' ? 'unsupported' : null
      wakeErrorDetail.value = ''
      return true
    } catch (err) {
      if (seq === wakeSeq) {
        wakeLoadFailed.value = true
        wakeError.value = 'failed'
        wakeErrorDetail.value = err instanceof Error ? err.message : String(err)
      }
      return false
    } finally {
      // 独立追踪 loadSeq，避免主动事件推进 wakeSeq 时遗留 wakeLoading 为 true
      if (loadSeq === wakeLoadSeq) {
        wakeLoading.value = false
      }
    }
  }

  async function setWakeEnabled(enabled: boolean): Promise<boolean> {
    if (wakeActionBusy.value) return false
    const bridge = getDictationBridge()
    if (typeof bridge.setWakeEnabled !== 'function') {
      wakeSupported.value = false
      wakeError.value = 'unsupported'
      wakeErrorDetail.value = ''
      return false
    }
    // 开启前必须满足：总开关已开启，且唤醒模型已安装
    if (enabled && !voiceCommandsEnabled.value) {
      return false
    }
    if (enabled && wakeStatus.value && !wakeStatus.value.installed) {
      return false
    }
    const seq = ++wakeSeq
    wakeActionBusy.value = true
    lastWakeAction.value = { kind: 'toggle', enabled }
    wakeError.value = null
    wakeErrorDetail.value = ''
    try {
      const raw = await bridge.setWakeEnabled(enabled)
      if (seq !== wakeSeq) return false
      const normalized = normalizeWakeStatus(raw)
      if (!normalized) {
        wakeError.value = 'failed'
        wakeErrorDetail.value = 'Invalid wake status payload'
        return false
      }
      applyWakeStatus(normalized)
      lastWakeAction.value = null
      return true
    } catch (err) {
      if (seq === wakeSeq) {
        wakeError.value = 'failed'
        wakeErrorDetail.value = err instanceof Error ? err.message : String(err)
      }
      return false
    } finally {
      wakeActionBusy.value = false
    }
  }

  async function installWakeModel(): Promise<boolean> {
    if (wakeActionBusy.value || wakePhase.value === 'installing') return false
    const bridge = getDictationBridge()
    if (typeof bridge.installWakeModel !== 'function') {
      wakeSupported.value = false
      wakeError.value = 'unsupported'
      wakeErrorDetail.value = ''
      return false
    }
    const seq = ++wakeSeq
    wakeActionBusy.value = true
    lastWakeAction.value = { kind: 'install' }
    wakeError.value = null
    wakeErrorDetail.value = ''
    try {
      const raw = await bridge.installWakeModel()
      if (seq !== wakeSeq) return false
      const normalized = normalizeWakeStatus(raw)
      if (!normalized) {
        wakeError.value = 'failed'
        wakeErrorDetail.value = 'Invalid wake status payload'
        return false
      }
      applyWakeStatus(normalized)
      if (normalized.phase === 'installing') {
        lastWakeAction.value = null
      }
      return true
    } catch (err) {
      if (seq === wakeSeq) {
        wakeError.value = 'failed'
        wakeErrorDetail.value = err instanceof Error ? err.message : String(err)
      }
      return false
    } finally {
      wakeActionBusy.value = false
    }
  }

  async function cancelWakeInstall(): Promise<boolean> {
    const bridge = getDictationBridge()
    if (typeof bridge.cancelWakeInstall !== 'function') {
      wakeSupported.value = false
      wakeError.value = 'unsupported'
      wakeErrorDetail.value = ''
      return false
    }
    const seq = ++wakeSeq
    wakeActionBusy.value = true
    lastWakeAction.value = { kind: 'cancel' }
    wakeError.value = null
    wakeErrorDetail.value = ''
    try {
      const raw = await bridge.cancelWakeInstall()
      if (seq !== wakeSeq) return false
      const normalized = normalizeWakeStatus(raw)
      if (!normalized) {
        wakeError.value = 'failed'
        wakeErrorDetail.value = 'Invalid wake status payload'
        return false
      }
      applyWakeStatus(normalized)
      lastWakeAction.value = null
      return true
    } catch (err) {
      if (seq === wakeSeq) {
        wakeError.value = 'failed'
        wakeErrorDetail.value = err instanceof Error ? err.message : String(err)
      }
      return false
    } finally {
      wakeActionBusy.value = false
    }
  }

  async function retryWakeAction(): Promise<boolean> {
    const action = lastWakeAction.value
    if (!action) {
      if (wakeLoadFailed.value || !wakeStatus.value) {
        return loadWakeStatus()
      }
      if (wakeStatus.value.phase === 'error') {
        if (!wakeStatus.value.installed && wakeStatus.value.reason === 'download') {
          return installWakeModel()
        }
        if (wakeStatus.value.enabled) {
          return setWakeEnabled(true)
        }
        return installWakeModel()
      }
      return loadWakeStatus()
    }
    switch (action.kind) {
      case 'toggle':
        return setWakeEnabled(action.enabled)
      case 'install':
        return installWakeModel()
      case 'cancel':
        return cancelWakeInstall()
    }
  }

  function clearVoicePhrasesError() {
    voicePhrasesError.value = null
    voicePhrasesErrorField.value = ''
    voicePhrasesErrorDetail.value = ''
  }

  async function loadVoicePhrases(): Promise<boolean> {
    const bridge = getDictationBridge()
    if (typeof bridge.getVoicePhrases !== 'function') {
      voicePhrasesSupported.value = false
      voicePhrasesLoadFailed.value = false
      voicePhrasesConfig.value = null
      voicePhrasesError.value = 'unsupported'
      voicePhrasesErrorField.value = ''
      voicePhrasesErrorDetail.value = ''
      return false
    }
    const seq = ++voicePhrasesSeq
    const loadSeq = ++voicePhrasesLoadSeq
    voicePhrasesLoading.value = true
    try {
      const raw = await bridge.getVoicePhrases()
      if (seq !== voicePhrasesSeq) return false
      const normalized = normalizeVoicePhraseConfig(raw)
      if (!normalized) {
        voicePhrasesLoadFailed.value = true
        voicePhrasesError.value = 'failed'
        voicePhrasesErrorDetail.value = 'Invalid voice phrases payload'
        return false
      }
      voicePhrasesSupported.value = true
      voicePhrasesLoadFailed.value = false
      voicePhrasesConfig.value = {
        current: cloneVoicePhrases(normalized.current),
        defaults: cloneVoicePhrases(normalized.defaults)
      }
      if (normalized.error) {
        voicePhrasesError.value = normalized.error
        voicePhrasesErrorField.value = normalized.field ?? ''
      } else {
        clearVoicePhrasesError()
      }
      return true
    } catch (err) {
      if (seq === voicePhrasesSeq) {
        voicePhrasesLoadFailed.value = true
        voicePhrasesError.value = 'failed'
        voicePhrasesErrorDetail.value = err instanceof Error ? err.message : String(err)
      }
      return false
    } finally {
      if (loadSeq === voicePhrasesLoadSeq) {
        voicePhrasesLoading.value = false
      }
    }
  }

  async function saveVoicePhrases(next: VoicePhrases): Promise<boolean> {
    if (voicePhrasesSaving.value) return false
    const bridge = getDictationBridge()
    if (typeof bridge.setVoicePhrases !== 'function') {
      voicePhrasesSupported.value = false
      voicePhrasesError.value = 'unsupported'
      voicePhrasesErrorField.value = ''
      voicePhrasesErrorDetail.value = ''
      return false
    }
    const payload = cloneVoicePhrases(next)
    lastAttemptedVoicePhrases.value = payload
    const seq = ++voicePhrasesSeq
    voicePhrasesSaving.value = true
    clearVoicePhrasesError()
    try {
      const raw = await bridge.setVoicePhrases(payload)
      if (seq !== voicePhrasesSeq) return false
      const normalized = normalizeVoicePhraseConfig(raw)
      if (!normalized) {
        voicePhrasesError.value = 'failed'
        voicePhrasesErrorDetail.value = 'Invalid voice phrases payload'
        return false
      }
      voicePhrasesSupported.value = true
      voicePhrasesConfig.value = {
        current: cloneVoicePhrases(normalized.current),
        defaults: cloneVoicePhrases(normalized.defaults)
      }
      if (normalized.error) {
        voicePhrasesError.value = normalized.error
        voicePhrasesErrorField.value = normalized.field ?? ''
        return false
      }
      // 同步唤醒词显示与后端保存后的当前自定义短语一致
      if (wakeStatus.value) {
        wakeStatus.value = {
          ...wakeStatus.value,
          zhPhrase: normalized.current.zh.wake,
          enPhrase: normalized.current.en.wake
        }
      }
      lastAttemptedVoicePhrases.value = null
      return true
    } catch (err) {
      if (seq === voicePhrasesSeq) {
        voicePhrasesError.value = 'failed'
        voicePhrasesErrorDetail.value = err instanceof Error ? err.message : String(err)
      }
      return false
    } finally {
      voicePhrasesSaving.value = false
    }
  }

  async function resetVoicePhrases(lang?: 'zh' | 'en'): Promise<boolean> {
    const cfg = voicePhrasesConfig.value
    if (!cfg) return false
    const next = cloneVoicePhrases(cfg.current)
    if (!lang || lang === 'zh') {
      next.zh = { ...cfg.defaults.zh }
    }
    if (!lang || lang === 'en') {
      next.en = { ...cfg.defaults.en }
    }
    return saveVoicePhrases(next)
  }

  async function retryVoicePhrases(): Promise<boolean> {
    if (lastAttemptedVoicePhrases.value) {
      return saveVoicePhrases(lastAttemptedVoicePhrases.value)
    }
    return loadVoicePhrases()
  }

  async function updateMode(mode: string): Promise<boolean> {
    const normalized = normalizeTextProcessingMode(mode)
    if (!preferenceStore.beginPrefsWrite()) {
      return false
    }
    error.value = null
    try {
      await getDictationBridge().updateMode(normalized)
      preferenceStore.commitDefaultMode(normalized)
      return true
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
      return false
    } finally {
      preferenceStore.endPrefsWrite()
    }
  }

  async function startManual() {
    error.value = null
    try {
      await getDictationBridge().startManual()
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    }
  }

  async function stopManual() {
    error.value = null
    try {
      const snap = await getDictationBridge().stopManual()
      applySnapshot(snap)
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    }
  }

  async function cancelSession() {
    error.value = null
    previewVisible.value = false
    try {
      await getDictationBridge().cancel()
    } catch (err) {
      error.value = err instanceof Error ? err.message : String(err)
    }
  }

  async function selectHudStyle(style: string) {
    if (styleBusy.value) return
    styleBusy.value = true
    styleFailed.value = false
    try {
      const save = getDictationBridge().setHudStyle
      if (!save) throw new Error('SetHUDStyle unavailable')
      await save(style)
      hudStyle.value = style
    } catch {
      styleFailed.value = true
      return
    } finally {
      styleBusy.value = false
    }
    if ((!isActive.value || previewVisible.value) && !trialActive.value) await previewHudState('recording')
  }

  async function previewHudState(st: DictationState) {
    previewVisible.value = true
    try {
      const snap = await getDictationBridge().previewHud(st)
      snapshot.value = snap
    } catch {
      snapshot.value = {
        ...defaultSnapshot(),
        sessionId: 'hud-preview',
        state: st,
        textMode: textMode.value,
        level: st === 'recording' ? 0.48 : 0,
        durationMs: 2400,
        partialText: 'Voxkite 实时语音输入预览',
        selectedText: st === 'failed' ? '目标应用已切换，请点击复制结果。' : '',
        deliveryResult:
          st === 'failed'
            ? {
                status: 'blocked',
                method: 'none',
                reason: '前台窗口已切换，已拦截自动上屏',
                clipboardRestored: false,
                retainedForCopy: true
              }
            : { status: 'delivered', clipboardRestored: true, retainedForCopy: false },
        error:
          st === 'failed'
            ? { code: 'DELIVERY_BLOCKED', message: '前台窗口已切换，已拦截自动上屏', retryable: false }
            : undefined
      }
    }
  }

  async function hideHudPreview() {
    clearAutoDismiss()
    previewVisible.value = false
    // 无论当前是预览态还是真实 completed/failed/cancelled 终态，关闭时均立即重置为 idle，避免弹窗无法关闭
    snapshot.value = defaultSnapshot()
    try {
      await getDictationBridge().hideHudPreview()
    } catch {
      // 忽略后端隐藏异常，前端已重置为 idle
    }
  }

  /**
   * 打开/关闭快捷键录入隔离（仅内存、不落盘）。
   * 桥接缺失或后端拒绝时明确失败返回 false 并记录 shortcutCaptureError，绝不假成功。
   */
  async function setShortcutCapture(active: boolean): Promise<boolean> {
    if (active && (shortcutCaptureActive.value || trialActive.value)) return false
    shortcutCaptureActive.value = true
    shortcutCaptureError.value = null
    const bridge = getDictationBridge()
    if (typeof bridge.setShortcutCapture !== 'function') {
      shortcutCaptureError.value = 'SHORTCUT_CAPTURE_UNAVAILABLE'
      shortcutCaptureActive.value = false
      return false
    }
    try {
      await bridge.setShortcutCapture(active)
      shortcutCaptureActive.value = active
      return true
    } catch (err) {
      shortcutCaptureError.value = err instanceof Error ? err.message : String(err)
      shortcutCaptureActive.value = false
      return false
    }
  }

  function clearTrialListeners() {
    while (trialUnsubs.length > 0) {
      const off = trialUnsubs.pop()
      off?.()
    }
  }

  function trialMode(): SpeechMode {
    const m = textMode.value
    return m === 'raw' || m === 'smart' || m === 'rewrite' ? m : 'fast'
  }

  function trialAccepts(gen: number, evSessionId?: string): boolean {
    if (gen !== trialGeneration) return false
    if (trialState.value === 'completed' || trialState.value === 'error') return false
    if (!evSessionId || evSessionId !== trialSessionId.value) return false
    return true
  }

  function failTrial(code: TrialErrorCode, message?: string) {
    trialState.value = 'error'
    trialErrorCode.value = code
    trialError.value = message ?? null
    clearTrialListeners()
  }

  /**
   * 页内试用开始：独立本地 Speech/ASR 会话。
   * 只调用 Speech 桥（设备传空，由 AudioService 当前选择决定），不调用听写 StartManual，
   * 不写剪贴板、不写历史、不投递到任何外部应用，也不会被任何入口自动触发。
   */
  async function startTrial(): Promise<boolean> {
    if (trialActive.value) return false
    trialError.value = null
    trialErrorCode.value = null
    if (isActive.value || shortcutCaptureActive.value) {
      failTrial('busy')
      return false
    }
    try {
      if (useRuntimeStore().snapshot.capabilities.asr.status === 'missing') {
        failTrial('model')
        return false
      }
    } catch {
      // 无运行时快照时交由 Speech 启动错误路径呈现
    }
    clearTrialListeners()
    const gen = ++trialGeneration
    trialState.value = 'starting'
    trialText.value = ''
    trialPartial.value = ''
    trialSessionId.value = ''
    const speech = getSpeechBridge()
    try {
      const perm = await speech.getPermissionStatus()
      if (gen !== trialGeneration) return false
      if (perm.microphone === 'denied') {
        failTrial('microphone')
        return false
      }
    } catch {
      // 权限查询失败时继续，启动失败会给出可重试错误
    }
    if (gen !== trialGeneration) return false
    if (isActive.value) {
      failTrial('busy')
      return false
    }
    trialUnsubs.push(
      speech.onASRPartial((ev: ASRTextEvent) => {
        if (!trialAccepts(gen, ev.sessionId)) return
        trialPartial.value = ev.text
      }),
      speech.onASRFinal((ev: ASRTextEvent) => {
        if (!trialAccepts(gen, ev.sessionId)) return
        trialPartial.value = ''
        if (ev.text) trialText.value = ev.text
      }),
      speech.onASRCompleted((ev: ASRTextEvent) => {
        if (!trialAccepts(gen, ev.sessionId)) return
        trialText.value = ev.selectedText || ev.text || ev.rawText || trialText.value
        trialPartial.value = ''
        trialState.value = 'completed'
        trialSessionId.value = ''
        clearTrialListeners()
      }),
      speech.onTaskFailed((ev) => {
        if (ev.kind !== 'asr.realtime' || !trialAccepts(gen, ev.taskId)) return
        failTrial('failed', ev.error?.message || ev.message || '试用识别失败')
      })
    )
    try {
      const ref = await speech.startRealtime({
        deviceId: '',
        model: usePreferenceStore().preferences.audio.dictationModel || '',
        language: '',
        mode: trialMode()
      })
      const sid = ref.sessionId || ref.taskId
      if (gen !== trialGeneration) {
        // 启动返回前已被取消：销毁迟到的后端会话，不呈现迟到结果
        if (sid) {
          try {
            await speech.cancelRealtime(sid)
          } catch {
            // 忽略迟到清理失败
          }
        }
        return false
      }
      trialSessionId.value = sid
      trialState.value = 'recording'
      return true
    } catch (err) {
      if (gen !== trialGeneration) return false
      failTrial('failed', err instanceof Error ? err.message : String(err))
      return false
    }
  }

  async function stopTrial(): Promise<boolean> {
    if (trialState.value !== 'recording' || !trialSessionId.value) return false
    const gen = trialGeneration
    const sid = trialSessionId.value
    trialState.value = 'finalizing'
    try {
      const ev = await getSpeechBridge().stopRealtime(sid)
      if (gen !== trialGeneration) return false // 取消后的迟到结果丢弃
      trialText.value = ev.selectedText || ev.text || ev.rawText || ''
      trialPartial.value = ''
      trialState.value = 'completed'
      trialSessionId.value = ''
      clearTrialListeners()
      return true
    } catch (err) {
      if (gen !== trialGeneration) return false
      failTrial('failed', err instanceof Error ? err.message : String(err))
      return false
    }
  }

  async function cancelTrial(): Promise<boolean> {
    const sid = trialSessionId.value
    trialGeneration += 1
    clearTrialListeners()
    trialState.value = 'idle'
    trialPartial.value = ''
    trialSessionId.value = ''
    trialErrorCode.value = null
    trialError.value = null
    if (!sid) return true
    try {
      await getSpeechBridge().cancelRealtime(sid)
      return true
    } catch (err) {
      trialError.value = err instanceof Error ? err.message : String(err)
      return false
    }
  }

  /** 切页清理：使迟到事件失效、取消未完成试用并清空页内结果（不影响 AppShell 的全局听写订阅）。 */
  function cleanupTrial() {
    const sid = trialSessionId.value
    trialGeneration += 1
    clearTrialListeners()
    trialState.value = 'idle'
    trialText.value = ''
    trialPartial.value = ''
    trialSessionId.value = ''
    if (sid) {
      void getSpeechBridge()
        .cancelRealtime(sid)
        .catch(() => {})
    }
  }

  async function copyRetainedResult(): Promise<string> {
    if (retainedText.value) {
      return retainedText.value
    }
    return getDictationBridge().copyLastResult()
  }

  return {
    hotkey,
    textMode,
    modeSaving,
    showHud, hudStyle, selectHudStyle, styleBusy, styleFailed,
    voiceCommands,
    voiceCommandLanguage,
    voiceCommandsEnabled,
    voiceCommandsLoading,
    voiceCommandsLoadFailed,
    voiceCommandsSaving,
    voiceCommandsError,
    voiceCommandsErrorDetail,
    lastAttemptedVoiceCommands,
    saveVoiceCommands,
    setVoiceCommandsEnabled,
    retryVoiceCommands,
    wakeStatus,
    wakeEnabled,
    wakeInstalled,
    wakePhase,
    wakeReason,
    wakeLoading,
    wakeLoadFailed,
    wakeActionBusy,
    wakeSupported,
    wakeError,
    wakeErrorDetail,
    lastWakeAction,
    subscribeWakeEvents,
    unsubscribeWakeEvents,
    loadWakeStatus,
    setWakeEnabled,
    installWakeModel,
    cancelWakeInstall,
    retryWakeAction,
    voicePhrasesConfig,
    voicePhrasesLoading,
    voicePhrasesLoadFailed,
    voicePhrasesSaving,
    voicePhrasesSupported,
    voicePhrasesError,
    voicePhrasesErrorField,
    voicePhrasesErrorDetail,
    lastAttemptedVoicePhrases,
    clearVoicePhrasesError,
    loadVoicePhrases,
    saveVoicePhrases,
    resetVoicePhrases,
    retryVoicePhrases,
    conflicts,
    permissions,
    snapshot,
    previewVisible,
    saving,
    saveSuccess,
    saveWarning,
    error,
    lastSavedHotkey,
    shortcutCaptureActive,
    shortcutCaptureError,
    trialState,
    trialText,
    trialPartial,
    trialError,
    trialErrorCode,
    trialSessionId,
    trialActive,
    isActive,
    retainedText,
    hudVisible,
    subscribeEvents,
    unsubscribeEvents,
    applySnapshot,
    loadConfig,
    validateConflictsLocally,
    saveHotkeyConfig,
    updateMode,
    startManual,
    stopManual,
    cancelSession,
    previewHudState,
    hideHudPreview,
    setShortcutCapture,
    startTrial,
    stopTrial,
    cancelTrial,
    cleanupTrial,
    copyRetainedResult
  }
})
