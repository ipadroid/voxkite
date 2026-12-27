<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { useModelsStore } from '@/stores/models'
import { usePreferenceStore } from '@/stores/preferences'
import { useRewriteStore } from '@/stores/rewrite'
import { useRuntimeStore } from '@/stores/runtime'
import type { ModelViewItem } from '@/types/models'

const props = withDefaults(
  defineProps<{
    preferredModelId?: string
  }>(),
  {
    preferredModelId: undefined
  }
)

const { locale } = useI18n()
const isEn = computed(() => locale.value.startsWith('en'))
const runtimeStore = useRuntimeStore()
const modelsStore = useModelsStore()
const preferenceStore = usePreferenceStore()
const rewriteStore = useRewriteStore()

function isLlmModel(m: { task?: string; abilityGroup?: string }): boolean {
  if (m.task === 'punctuation') return false
  return m.task === 'llm' || m.task === 'text' || m.abilityGroup === 'text'
}

function isLoadedState(state?: string): boolean {
  const s = (state || '').toUpperCase()
  return s === 'LOADED' || s === 'READY'
}

function isInstalledCatalogModel(m: ModelViewItem): boolean {
  const s = (m.state || '').toUpperCase()
  const blocked =
    (m.verification || '').toLowerCase() === 'blocked' ||
    s === 'BLOCKED' ||
    s === 'DISABLED' ||
    Boolean(m.blockedReason)
  if (blocked) return false
  return m.installedOnDisk || ['INSTALLED', 'VERIFIED', 'READY', 'LOADED'].includes(s)
}

const hint = computed(() => {
  const snap = runtimeStore.snapshot
  const textCap = snap.capabilities.text
  const rewriteCap = rewriteStore.capabilities
  const savedPreferred = (preferenceStore.preferences.audio.llmModel ?? '').trim()
  const preferred = (props.preferredModelId ?? savedPreferred).trim()
  const snapshotModels = snap.models ?? []
  const catalogModels = modelsStore.models

  // 1. 外部服务：只展示远程服务自身报告的型号，绝不用本机偏好冒充远程型号
  if (snap.ownership === 'external') {
    const externalModel = (textCap.modelId || rewriteCap.llmModelId || '').trim()
    const externalLabel = externalModel || (isEn.value ? 'External service' : '外部服务指定')
    if (
      textCap.status === 'missing' ||
      textCap.status === 'incompatible' ||
      textCap.status === 'error' ||
      (rewriteCap.serviceConnected && ['missing', 'incompatible', 'error'].includes(rewriteCap.llmStatus))
    ) {
      return {
        tone: 'warn',
        text: isEn.value
          ? `External service text model unavailable (${externalLabel}); will fall back to quick correction or keep original.`
          : `外部服务文本模型不可用（${externalLabel}），将回退快速纠错或保留原文。`
      }
    }
    return {
      tone: 'muted',
      text: isEn.value
        ? `Managed by external service (${externalLabel}); model load state is unknown.`
        : `由外部服务管理模型（${externalLabel}），当前加载状态未知。`
    }
  }

  const resolvedId = preferred || textCap.modelId || rewriteCap.llmModelId || ''
  const autoLabel = isEn.value ? 'Auto' : '自动'
  const modelLabel = resolvedId || autoLabel

  // 草稿切换到与当前已保存/后端运行模型不同的具体模型时，不得复用旧模型的 capability/loading 状态
  const isDraftSwitchToDifferentModel =
    Boolean(preferred) &&
    (preferred !== savedPreferred ||
      (Boolean(textCap.modelId) && textCap.modelId !== preferred) ||
      (Boolean(rewriteCap.llmModelId) && rewriteCap.llmModelId !== preferred))

  // 查找目标模型在运行时驻留表与模型目录中的真实状态（注：snapshot.models 的 ABSENT 仅表示未加载到内存，不代表磁盘缺失）
  const residency = resolvedId
    ? snapshotModels.find((m) => m.id === resolvedId)
    : snapshotModels.find((m) => isLlmModel(m) && isLoadedState(m.state))
  const catalogItem = resolvedId
    ? catalogModels.find((m) => m.id === resolvedId)
    : undefined

  const residencyState = (residency?.state || '').toUpperCase()
  const catalogState = (catalogItem?.state || '').toUpperCase()
  const isLoaded = isLoadedState(residencyState) || isLoadedState(catalogState)

  // 2. 正在加载（草稿切换至另一模型时不复用旧模型的 loading）
  if (
    !isDraftSwitchToDifferentModel &&
    (textCap.status === 'loading' ||
      residencyState === 'LOADING' ||
      (rewriteCap.serviceConnected && rewriteCap.llmStatus === 'loading'))
  ) {
    return {
      tone: 'muted',
      text: isEn.value
        ? `Text model (${modelLabel}) is loading; please wait.`
        : `文本模型（${modelLabel}）正在加载，请稍候。`
    }
  }

  // 3. 明确已加载（绝不把 capabilities.text.status === 'available' 当成已加载）
  if (isLoaded) {
    const loadedName = residency?.id || catalogItem?.id || modelLabel
    return {
      tone: 'muted',
      text: isEn.value
        ? `Text model loaded: ${loadedName}.`
        : `文本模型已加载：${loadedName}。`
    }
  }

  // 4. 明确缺失或不可用：
  // - 目录已加载且目标模型（含自动解析出的 resolvedId）未在目录中安装，即使还有其他模型也不能提示 resolvedId 可加载
  // - 自动且目录无任何已安装 LLM 模型
  // - 驻留表显示 FAILED/BLOCKED/DISABLED（ABSENT 不算缺失）
  // - 非草稿切换时，后端能力或 rewriteCapabilities.llmStatus 报告缺失/不兼容/错误
  const resolvedUnavailableInCatalog =
    Boolean(resolvedId) && catalogModels.length > 0 && (!catalogItem || !isInstalledCatalogModel(catalogItem))
  const preferredFailedInSnapshot =
    Boolean(residency) && ['FAILED', 'BLOCKED', 'DISABLED'].includes(residencyState)
  const noCatalogLlmInstalled =
    !preferred &&
    catalogModels.length > 0 &&
    !catalogModels.some((m) => isLlmModel(m) && isInstalledCatalogModel(m))
  const capUnavailable =
    !isDraftSwitchToDifferentModel &&
    (textCap.status === 'missing' || textCap.status === 'incompatible' || textCap.status === 'error')
  const rewriteCapUnavailable =
    !isDraftSwitchToDifferentModel &&
    rewriteCap.serviceConnected &&
    ['missing', 'incompatible', 'error'].includes(rewriteCap.llmStatus)

  if (
    resolvedUnavailableInCatalog ||
    preferredFailedInSnapshot ||
    noCatalogLlmInstalled ||
    capUnavailable ||
    rewriteCapUnavailable
  ) {
    return {
      tone: 'warn',
      text: isEn.value
        ? `Text model (${modelLabel}) is missing or unavailable; smart mode will fall back to quick correction or keep original.`
        : `文本模型（${modelLabel}）缺失或不可用，智能模式将回退快速纠错或保留原文。`
    }
  }

  // 5. 繁忙
  if (
    !isDraftSwitchToDifferentModel &&
    (textCap.status === 'busy' || (rewriteCap.serviceConnected && rewriteCap.llmStatus === 'busy'))
  ) {
    return {
      tone: 'warn',
      text: isEn.value
        ? `Text model (${modelLabel}) is busy; please wait or retry.`
        : `文本模型（${modelLabel}）当前繁忙，请稍候或完成后重试。`
    }
  }

  // 6. 可用但按需加载，或服务未连接：首次使用时按需加载，可能需要等待
  if (snap.connState !== 'connected') {
    return {
      tone: 'muted',
      text: isEn.value
        ? `Will use text model: ${modelLabel} (service disconnected; loaded on demand on first use, may take a moment).`
        : `将使用文本模型：${modelLabel}（服务未连接，首次使用时按需加载，可能需要等待）。`
    }
  }

  return {
    tone: 'muted',
    text: isEn.value
      ? `Will use text model: ${modelLabel} (loaded on demand on first use; may take a moment).`
      : `将使用文本模型：${modelLabel}（首次使用时按需加载，可能需要等待）。`
  }
})
</script>

<template>
  <p
    data-testid="rewrite-model-hint"
    class="v-text-aux"
    :class="hint.tone === 'warn' ? 'text-[var(--warn)]' : 'text-[var(--muted)]'"
  >
    {{ hint.text }}
  </p>
</template>
