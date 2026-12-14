import { defineStore } from 'pinia'
import { computed, ref } from 'vue'
import { getDeveloperBridge } from '@/services/developer'
import { useRuntimeStore } from '@/stores/runtime'
import type {
  CosineSimilarityResult,
  DeveloperTabId,
  DiagnosticsReport,
  EmbeddingEncodeResult,
  EmbeddingProfile,
  EndpointInfo,
  SimilarityComparisonRow,
  TokenSummary
} from '@/types/developer'
import type { ServiceError } from '@/types/runtime'

export function createEmptyEndpointInfo(): EndpointInfo {
  return {
    endpoint: '',
    connState: 'disconnected',
    ownership: 'none',
    externalAccess: false,
    loopbackOnly: true,
    accessMode: 'disconnected',
    accessSummary: '本地 AI 服务未连接'
  }
}

export function createEmptyTokenSummary(): TokenSummary {
  return {
    available: false,
    inferenceMasked: '',
    adminMasked: '',
    tokenFileLabel: '',
    canRotate: false
  }
}

export const useDeveloperStore = defineStore('developer', () => {
  const runtimeStore = useRuntimeStore()

  const activeTab = ref<DeveloperTabId>('service')
  const endpointInfo = ref<EndpointInfo>(createEmptyEndpointInfo())
  const tokenSummary = ref<TokenSummary>(createEmptyTokenSummary())
  const actionBusy = ref(false)
  const actionError = ref<ServiceError | null>(null)
  const actionNotice = ref('')

  // Embedding Playground 状态
  const embeddingModelId = ref('')
  const embeddingProfile = ref<EmbeddingProfile>('retrieval-query-v1')
  const candidateProfile = ref<EmbeddingProfile>('retrieval-document-v1')
  const embeddingDimensions = ref<number>(0)
  const queryText = ref('检查服务器磁盘空间')
  const candidateTextInput = ref(
    '查看服务器文件系统剩余容量\n检查 Linux 磁盘使用率\n重启 Redis 服务\n今天的天气怎么样'
  )
  const embeddingBusy = ref(false)
  const embeddingError = ref<ServiceError | null>(null)
  const queryResult = ref<EmbeddingEncodeResult | null>(null)
  const candidateResult = ref<EmbeddingEncodeResult | null>(null)
  const similarityRows = ref<SimilarityComparisonRow[]>([])
  const similarityError = ref<ServiceError | null>(null)

  // 诊断预览与导出状态
  const diagnosticsBusy = ref(false)
  const diagnosticsPreview = ref<DiagnosticsReport | null>(null)
  const diagnosticsError = ref<ServiceError | null>(null)
  const exportPath = ref('voxkite-diagnostics-redacted.json')
  const lastExportedPath = ref('')

  const availableEmbeddingModels = computed(() =>
    (runtimeStore.snapshot.models ?? []).filter((m) => m.task === 'embedding')
  )

  const resolvedEmbeddingModel = computed(() => {
    if (embeddingModelId.value) return embeddingModelId.value
    const first = availableEmbeddingModels.value[0]
    return first ? first.id : ''
  })

  async function refreshServiceInfo() {
    actionError.value = null
    try {
      const [ep, tok] = await Promise.all([
        getDeveloperBridge().getEndpointInfo(),
        getDeveloperBridge().getTokenSummary()
      ])
      endpointInfo.value = ep
      tokenSummary.value = tok
    } catch (err) {
      actionError.value = normalizeError(err)
    }
  }

  async function toggleExternalAccess(enabled: boolean) {
    actionBusy.value = true
    actionError.value = null
    actionNotice.value = ''
    try {
      const next = await getDeveloperBridge().setExternalAccess(enabled)
      endpointInfo.value = next
      tokenSummary.value = await getDeveloperBridge().getTokenSummary()
      await runtimeStore.refreshSnapshot()
      actionNotice.value = next.externalAccess
        ? '已开启本机 loopback 外部开发端口'
        : '已关闭外部开发端口并切回桌面内部私有凭据'
    } catch (err) {
      actionError.value = normalizeError(err)
    } finally {
      actionBusy.value = false
    }
  }

  async function setServicePort(port: number): Promise<boolean> {
    actionBusy.value = true
    actionError.value = null
    actionNotice.value = ''
    try {
      const info = await getDeveloperBridge().setServicePort(port)
      endpointInfo.value = info.endpoint
      tokenSummary.value = await getDeveloperBridge().getTokenSummary()
      await runtimeStore.refreshSnapshot()
      if (info.portFallbackNotice) {
        actionNotice.value = info.portFallbackNotice
      } else if (port === 0) {
        actionNotice.value = `已恢复默认服务端口 ${info.preferredPort || 9981}`
      } else {
        actionNotice.value = `本地服务端口已更新为 ${info.actualPort || port}`
      }
      return true
    } catch (err) {
      actionError.value = normalizeError(err)
      return false
    } finally {
      actionBusy.value = false
    }
  }

  async function rotateTokens() {
    actionBusy.value = true
    actionError.value = null
    actionNotice.value = ''
    try {
      const next = await getDeveloperBridge().rotateTokens()
      tokenSummary.value = next
      actionNotice.value = next.notice || 'Token 已轮换'
    } catch (err) {
      actionError.value = normalizeError(err)
    } finally {
      actionBusy.value = false
    }
  }

  async function copyTokenToClipboard(scope: 'inference' | 'admin'): Promise<boolean> {
    actionError.value = null
    try {
      // 仅在显式点击复制时从后端获取令牌并直接写入系统剪贴板，不存入 store/localStorage/日志
      const rawToken = await getDeveloperBridge().copyToken(scope)
      if (!rawToken) return false
      if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
        await navigator.clipboard.writeText(rawToken)
      }
      return true
    } catch (err) {
      actionError.value = normalizeError(err)
      return false
    }
  }

  async function runEmbeddingPlayground() {
    const model = resolvedEmbeddingModel.value
    const query = queryText.value.trim()
    const candidates = candidateTextInput.value
      .split('\n')
      .map((line) => line.trim())
      .filter((line) => line.length > 0)

    embeddingError.value = null
    similarityError.value = null
    similarityRows.value = []

    if (!model) {
      embeddingError.value = {
        code: 'MODEL_NOT_FOUND',
        message: '未检测到可用的 Embedding 模型，请先在模型管理中安装并加载 Embedding 模型',
        retryable: false
      }
      return
    }
    if (!query) {
      embeddingError.value = {
        code: 'INVALID_ARGUMENT',
        message: '请输入查询文本',
        retryable: false
      }
      return
    }

    embeddingBusy.value = true
    try {
      const qRes = await getDeveloperBridge().encodeEmbedding({
        model,
        input: [query],
        profile: embeddingProfile.value,
        dimensions: embeddingDimensions.value > 0 ? embeddingDimensions.value : undefined
      })
      queryResult.value = qRes

      if (candidates.length === 0) {
        candidateResult.value = null
        return
      }

      const cRes = await getDeveloperBridge().encodeEmbedding({
        model,
        input: candidates,
        profile: candidateProfile.value,
        dimensions: embeddingDimensions.value > 0 ? embeddingDimensions.value : undefined
      })
      candidateResult.value = cRes

      const rows: SimilarityComparisonRow[] = []
      for (let i = 0; i < cRes.vectors.length; i++) {
        const vec = cRes.vectors[i]
        try {
          const sim: CosineSimilarityResult = await getDeveloperBridge().computeCosineSimilarity(
            qRes.vectors[0].vector,
            vec.vector,
            qRes.vectorSpaceId,
            cRes.vectorSpaceId
          )
          rows.push({
            text: candidates[i] ?? '',
            vectorSpaceId: cRes.vectorSpaceId,
            dimensions: vec.dimensions,
            norm: vec.norm,
            vectorPreview: vec.vectorPreview,
            similarity: sim.similarity
          })
        } catch (err) {
          const se = normalizeError(err)
          similarityError.value = se
          rows.push({
            text: candidates[i] ?? '',
            vectorSpaceId: cRes.vectorSpaceId,
            dimensions: vec.dimensions,
            norm: vec.norm,
            vectorPreview: vec.vectorPreview,
            similarity: null,
            error: `${se.code}: ${se.message}`
          })
        }
      }
      rows.sort((a, b) => (b.similarity ?? -2) - (a.similarity ?? -2))
      similarityRows.value = rows
    } catch (err) {
      embeddingError.value = normalizeError(err)
    } finally {
      embeddingBusy.value = false
    }
  }

  async function compareExistingSpaces() {
    similarityError.value = null
    if (!queryResult.value?.vectors?.length || !candidateResult.value?.vectors?.length) {
      return
    }
    const qVec = queryResult.value.vectors[0]
    const qSpace = queryResult.value.vectorSpaceId
    const cSpace = candidateResult.value.vectorSpaceId
    const candidates = candidateTextInput.value
      .split('\n')
      .map((line) => line.trim())
      .filter((line) => line.length > 0)

    const rows: SimilarityComparisonRow[] = []
    for (let i = 0; i < candidateResult.value.vectors.length; i++) {
      const vec = candidateResult.value.vectors[i]
      try {
        const sim = await getDeveloperBridge().computeCosineSimilarity(
          qVec.vector,
          vec.vector,
          qSpace,
          cSpace
        )
        rows.push({
          text: candidates[i] ?? `#${i + 1}`,
          vectorSpaceId: cSpace,
          dimensions: vec.dimensions,
          norm: vec.norm,
          vectorPreview: vec.vectorPreview,
          similarity: sim.similarity
        })
      } catch (err) {
        const se = normalizeError(err)
        similarityError.value = se
        rows.push({
          text: candidates[i] ?? `#${i + 1}`,
          vectorSpaceId: cSpace,
          dimensions: vec.dimensions,
          norm: vec.norm,
          vectorPreview: vec.vectorPreview,
          similarity: null,
          error: `${se.code}: ${se.message}`
        })
      }
    }
    similarityRows.value = rows
  }

  async function refreshDiagnosticsPreview() {
    diagnosticsBusy.value = true
    diagnosticsError.value = null
    try {
      diagnosticsPreview.value = await getDeveloperBridge().buildDiagnosticsPreview()
    } catch (err) {
      diagnosticsError.value = normalizeError(err)
    } finally {
      diagnosticsBusy.value = false
    }
  }

  async function exportDiagnostics() {
    diagnosticsBusy.value = true
    diagnosticsError.value = null
    lastExportedPath.value = ''
    try {
      lastExportedPath.value = await getDeveloperBridge().exportRedactedDiagnostics(exportPath.value)
    } catch (err) {
      diagnosticsError.value = normalizeError(err)
    } finally {
      diagnosticsBusy.value = false
    }
  }

  return {
    activeTab,
    endpointInfo,
    tokenSummary,
    actionBusy,
    actionError,
    actionNotice,
    embeddingModelId,
    embeddingProfile,
    candidateProfile,
    embeddingDimensions,
    queryText,
    candidateTextInput,
    embeddingBusy,
    embeddingError,
    queryResult,
    candidateResult,
    similarityRows,
    similarityError,
    diagnosticsBusy,
    diagnosticsPreview,
    diagnosticsError,
    exportPath,
    lastExportedPath,
    availableEmbeddingModels,
    resolvedEmbeddingModel,
    refreshServiceInfo,
    toggleExternalAccess,
    setServicePort,
    rotateTokens,
    copyTokenToClipboard,
    runEmbeddingPlayground,
    compareExistingSpaces,
    refreshDiagnosticsPreview,
    exportDiagnostics
  }
})

function normalizeError(err: unknown): ServiceError {
  if (typeof err === 'object' && err !== null && 'code' in err && 'message' in err) {
    const e = err as ServiceError
    return {
      code: String(e.code),
      message: String(e.message),
      retryable: Boolean(e.retryable),
      detail: e.detail ? String(e.detail) : undefined
    }
  }
  return {
    code: 'INTERNAL',
    message: err instanceof Error ? err.message : String(err),
    retryable: false
  }
}
