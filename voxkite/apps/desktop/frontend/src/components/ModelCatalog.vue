<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, CloudDownload } from 'lucide-vue-next'
import { getModelsBridge, type CatalogSource } from '@/services/models'

const props = defineProps<{ runtimeEpoch: number }>()
const { locale } = useI18n()
const en = computed(() => locale.value === 'en')
const bridge = getModelsBridge()
const source = ref<CatalogSource>()
const draft = ref('')
const open = ref(false)
const busy = ref<'save' | 'refresh'>()
const notice = ref('')
const error = ref('')
const dirty = computed(() => draft.value.trim() !== (source.value?.url ?? ''))
const disabled = computed(() => !!busy.value || source.value?.manual)
let revision = 0

function report(reason: unknown) {
  const msg = reason instanceof Error ? reason.message : String(reason)
  const code = msg.match(/CATALOG_[A-Z]+/)?.[0]
  const messages: Record<string, [string, string]> = {
    CATALOG_URL: ['请填写完整的公网 HTTPS 地址，不要包含账号、参数或片段。', 'Use a public HTTPS address without credentials, query or fragment.'],
    CATALOG_STORAGE: ['无法读写清单，请检查目录权限和磁盘空间。', 'Check folder permissions and available disk space.'],
    CATALOG_INVALID: ['清单或签名校验失败，已保留原清单。', 'Catalog or signature verification failed. Your previous catalog is unchanged.'],
    CATALOG_ROLLBACK: ['清单试图删除或更换已有模型，已保留原清单。', 'Catalog removed or changed existing models. Your previous catalog is unchanged.'],
    CATALOG_BUSY: ['正在刷新清单，请稍后重试。', 'An update is in progress. Try again shortly.']
  }
  error.value = (messages[code ?? ''] ?? ['无法获取清单或签名，请检查网络和地址后重试。', 'Cannot fetch the catalog or signature. Check the address and connection.'])[en.value ? 1 : 0]
}

// This local read also detects a retained daemon after the UI has restarted.
// Never replace an unsaved address when a runtime status event arrives.
watch(() => props.runtimeEpoch, async () => {
  if (!bridge.getCatalogSource || busy.value) return
  const current = ++revision
  try {
    const state = await bridge.getCatalogSource()
    if (current !== revision) return
    if (!dirty.value) draft.value = state.url
    source.value = state
  } catch (e) {
    if (current === revision) report(e)
  }
}, { immediate: true })

async function update(action: 'save' | 'refresh', value = draft.value.trim()) {
  if (disabled.value || (action === 'refresh' && dirty.value)) return
  ++revision
  busy.value = action
  notice.value = ''
  error.value = ''
  try {
    const next = action === 'save' ? await bridge.saveCatalogSource?.(value) : await bridge.refreshCatalog?.()
    if (!next) throw new Error('CATALOG_STORAGE')
    source.value = next
    draft.value = next.url
    if (action === 'save') {
      notice.value = en.value ? 'Address saved. Refresh to check for updates.' : '地址已保存，点击「刷新清单」检查更新。'
    } else if (next.added > 0) {
      notice.value = en.value ? `Added ${next.added} model(s).` : `新增 ${next.added} 个模型。`
    } else if (next.pending) {
      notice.value = en.value ? `${next.pending} model(s) pending.` : `有 ${next.pending} 个新模型待启用。`
    } else {
      notice.value = en.value ? 'Up to date. No new models.' : '已是最新，暂无新增模型。'
    }
  } catch (e) {
    report(e)
  } finally {
    busy.value = undefined
  }
}

function toggle() {
  if (open.value) {
    draft.value = source.value?.url ?? ''
    if (source.value) error.value = ''
  }
  open.value = !open.value
}
</script>

<template>
  <section class="space-y-2 text-xs" :aria-label="en ? 'Model catalog' : '模型清单'">
    <div class="flex flex-wrap items-center gap-2">
      <button type="button" class="v-btn v-btn-secondary px-3 py-1.5 text-xs"
        :disabled="disabled || dirty || !source" data-testid="catalog-refresh" @click="update('refresh')">
        <CloudDownload :size="15" aria-hidden="true" />
        {{ busy === 'refresh' ? (en ? 'Checking…' : '检查中…') : (en ? 'Refresh catalog' : '刷新清单') }}
      </button>
      <button type="button" class="inline-flex items-center gap-1 px-2 py-1.5 text-[var(--muted)] hover:text-[var(--accent)]"
        data-testid="catalog-config" aria-controls="catalog-settings" :aria-expanded="open" :disabled="disabled" @click="toggle">
        {{ en ? 'Catalog URL' : '清单地址' }}
        <ChevronDown :size="14" :class="{ 'rotate-180': open }" aria-hidden="true" />
      </button>
      <span class="flex-1"></span>
      <slot />
    </div>
    <form v-if="open" id="catalog-settings" class="v-card space-y-2 px-4 py-3" @submit.prevent="update('save')">
      <label for="catalog-address" class="font-medium">{{ en ? 'Catalog file (HTTPS)' : '清单文件地址（HTTPS）' }}</label>
      <div class="flex flex-wrap items-center gap-2">
        <input id="catalog-address" v-model="draft" type="text" inputmode="url" autocomplete="off" :spellcheck="false"
          class="min-w-0 flex-1 basis-60 rounded-lg border border-[var(--line)] bg-[var(--paper)] px-3 py-2 font-mono text-xs text-[var(--ink)] focus:border-[var(--accent)]"
          data-testid="catalog-address" :disabled="disabled" maxlength="2048" :placeholder="source?.defaultUrl"
          @input="error = ''; notice = ''" />
        <button type="submit" class="v-btn v-btn-primary px-3 py-1.5 text-xs"
          :disabled="disabled || !dirty || !draft.trim()" data-testid="catalog-save">
          {{ en ? 'Save URL' : '保存地址' }}
        </button>
        <button type="button" class="v-btn v-btn-secondary px-3 py-1.5 text-xs"
          :disabled="disabled" data-testid="catalog-reset" @click="update('save', '')">
          {{ en ? 'Restore default' : '恢复默认' }}
        </button>
      </div>
      <p class="text-[var(--muted)]">
        {{ en ? 'Only Refresh contacts this source. It checks the publisher signature and never downloads models.' :
          '仅在点击「刷新清单」时联网，验证发布者签名，不会自动下载模型或更改默认设置。' }}
      </p>
    </form>
    <p v-if="error" class="text-[var(--danger)]" role="alert" data-testid="catalog-error">{{ error }}</p>
    <div v-show="notice || source?.manual || source?.cacheRejected || source?.pending || source?.restartService || source?.external"
      class="text-[var(--muted)]" role="status" aria-live="polite">
      <span v-if="notice" class="text-[var(--accent)]">{{ notice }}</span>
      <span v-if="source?.manual">{{ en ? 'Using an offline catalog. Online refresh is disabled.' : '正在使用指定的离线清单，在线刷新已停用。' }}</span>
      <span v-else-if="source?.cacheRejected">{{ en ? 'Saved catalog unavailable. Using bundled models. Refresh to retry.' : '上次清单未能应用，已使用内置清单，请重新刷新。' }}</span>
      <span v-if="source?.pending">{{ en ? 'When tasks finish, quit and restart Voxkite. New models appear in Advanced mode.' :
        '完成当前任务后，退出并重启 Voxkite，在高级模式查看。' }}</span>
      <span v-else-if="source?.restartService">{{ en ? 'The background service is still using its previous catalog. Restart it after tasks finish.' :
        '后台仍在使用旧清单，请在任务结束后重启本地服务。' }}</span>
      <span v-if="source?.external">{{ en ? 'Updates only affect the managed service, not your external server.' : '清单更新仅适用于桌面托管服务，不会修改外部服务。' }}</span>
    </div>
  </section>
</template>
