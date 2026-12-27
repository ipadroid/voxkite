<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, FolderOpen, LoaderCircle, RefreshCw } from 'lucide-vue-next'
import { localImport, type ImportItem, type ImportPreview, type ImportSource } from '@/services/modelImport'

const emit = defineEmits<{ installed: []; installing: [value: boolean] }>()
const { locale } = useI18n()
const en = computed(() => locale.value === 'en')
const preview = ref<ImportPreview>()
const accepted = ref<Record<string, boolean>>({})
const scanning = ref(false)
const installing = ref('')
const busy = computed(() => scanning.value || !!installing.value)
const error = ref('')
let pending: ReturnType<typeof localImport.preview> | undefined

const wakeModelId = 'kws-zipformer-zh-en-int8'

function failure(reason: unknown) {
  error.value = reason instanceof Error ? reason.message :
    (en.value ? 'Check file integrity and permissions, then scan again.' : '请检查文件完整性和目录权限后重新扫描。')
}

function disallowedReason(item: ImportItem): string {
  if (item.verification === 'blocked') {
    return en.value ? 'Blocked by catalog' : '清单已停用'
  }
  if (item.id === wakeModelId) {
    return en.value ? 'Managed by Voice Control; local import is not supported' : '由语音控制管理，不支持从此入口导入'
  }
  return en.value ? 'Not permitted by the current local service' : '当前服务未允许导入此模型'
}

async function scan(origin: ImportSource) {
  if (busy.value) return
  scanning.value = true
  error.value = ''
  try {
    pending = localImport.preview(origin)
    const next = await pending
    if (next.canceled) return
    accepted.value = {}
    preview.value = next
  } catch (e) {
    preview.value = undefined
    failure(e)
  } finally {
    pending = undefined
    scanning.value = false
  }
}

async function openInbox() {
  try {
    await localImport.openInbox()
    await scan('inbox')
  } catch (e) {
    failure(e)
  }
}

async function install(item: ImportItem) {
  if (busy.value || !item.allowed || item.installed || !accepted.value[item.token]) return
  installing.value = item.token
  emit('installing', true)
  error.value = ''
  try {
    await localImport.install(item.token, true)
    item.installed = true
    emit('installed')
  } catch (e) {
    failure(e)
  } finally {
    accepted.value[item.token] = false
    installing.value = ''
    emit('installing', false)
  }
}

onMounted(() => void scan('rescan'))
onUnmounted(() => pending?.cancel?.())
</script>

<template>
  <section class="v-card space-y-3 p-4 text-xs" data-testid="import-panel" :aria-busy="busy">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <div>
        <h2 class="text-sm font-semibold">{{ en ? 'Import from this device' : '从本机导入' }}</h2>
        <p class="mt-1 text-[var(--muted)]">{{ en ? 'Only matching files are copied. No downloads or model loading.' : '只复制校验通过的模型，不联网下载，也不会自动加载。' }}</p>
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <button type="button" class="v-btn v-btn-secondary px-2 py-1.5" data-testid="import-inbox" :disabled="busy" @click="openInbox">
          {{ en ? 'Open inbox' : '打开导入目录' }}
        </button>
        <button type="button" class="v-btn v-btn-secondary px-2 py-1.5" data-testid="import-rescan" :disabled="busy" @click="scan('rescan')">
          <RefreshCw :size="13" aria-hidden="true" />{{ en ? 'Rescan' : '重新扫描' }}
        </button>
        <button type="button" class="v-btn v-btn-primary px-3 py-1.5" data-testid="import-choose" :disabled="busy" @click="scan('choose')">
          <FolderOpen :size="14" aria-hidden="true" />{{ en ? 'Choose file or folder' : '选择文件或文件夹' }}
        </button>
      </div>
    </div>
    <p v-if="scanning" class="inline-flex items-center gap-1.5 text-[var(--muted)]" role="status">
      <LoaderCircle class="animate-spin" :size="14" aria-hidden="true" />
      {{ en ? 'Checking sizes and SHA-256…' : '正在核对文件大小与 SHA-256…' }}
    </p>
    <template v-else-if="preview">
      <p class="select-text break-all text-[var(--muted)]">{{ preview.location }}</p>
      <p v-if="!preview.items.length" role="status" class="text-[var(--muted)]">
        {{ en ? 'No complete match. Choose an official tar, tar.gz or tar.bz2 package, a supported model file or its complete folder, then rescan.' :
        '未找到与清单完全匹配的模型。请选择官方 tar、tar.gz、tar.bz2 包、受支持的模型文件或完整文件夹，再重新扫描。' }}
      </p>
      <article v-for="item in preview.items" :key="item.id + '@' + item.version"
        class="flex flex-wrap items-center justify-between gap-2 border-t border-[var(--line)] pt-3">
        <div class="min-w-0 space-y-1.5">
          <div class="flex flex-wrap items-center gap-2">
            <strong class="break-all">{{ item.id }}</strong>
            <span class="text-[var(--muted)]">{{ item.version }} · {{ (item.size / 1048576).toFixed(1) }} MiB</span>
            <span v-if="item.verification === 'unverified'" class="text-[var(--warn)]">
              {{ en ? 'Experimental · not verified' : '实验模型 · 尚未认证' }}
            </span>
          </div>
          <div v-if="item.allowed && !item.installed" class="flex flex-wrap items-center gap-1 text-[var(--muted)]">
            <label class="inline-flex items-center gap-1">
              <input v-model="accepted[item.token]" :disabled="busy" type="checkbox" data-testid="import-license" />
              {{ en ? 'I accept the license:' : '我已阅读并同意许可：' }}
            </label>
            <a v-if="item.licenseUrl?.startsWith('https://')" :href="item.licenseUrl"
              target="_blank" rel="noopener noreferrer" class="text-[var(--accent)] underline">
              {{ item.license || (en ? 'Model terms' : '模型许可') }}
            </a>
            <span v-else>{{ item.license || (en ? 'Unknown' : '待确认') }}</span>
            <span v-if="item.commercialWarning" class="text-[var(--warn)]">{{ en ? 'Commercial use not confirmed.' : '商用许可未确认或受限。' }}</span>
          </div>
        </div>
        <span v-if="item.installed" class="inline-flex items-center gap-1 text-[var(--green)]">
          <Check :size="14" aria-hidden="true" /> {{ en ? 'Installed' : '已安装' }}
        </span>
        <span v-else-if="!item.allowed" class="text-[var(--muted)]">
          {{ disallowedReason(item) }}
        </span>
        <button v-else type="button" class="v-btn v-btn-primary px-3 py-1.5"
          data-testid="import-install" :disabled="busy || !accepted[item.token]" @click="install(item)">
          <LoaderCircle v-if="installing === item.token" :size="13" class="animate-spin" aria-hidden="true" />
          {{ installing === item.token ? (en ? 'Verifying and installing…' : '正在校验并安装…') :
            (en ? 'Confirm import' : '确认导入') }}
        </button>
      </article>
    </template>
    <p v-if="error" role="alert" class="text-[var(--danger)]">{{ error }}</p>
  </section>
</template>
