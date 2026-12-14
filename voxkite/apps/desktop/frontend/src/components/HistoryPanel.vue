<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Check, Copy, History, Search, Shield, Trash2 } from 'lucide-vue-next'
import { usePreferenceStore } from '@/stores/preferences'
import { settingsMessages } from '@/locales/settings'

const props = withDefaults(
  defineProps<{
    autoLoad?: boolean
  }>(),
  {
    autoLoad: true
  }
)

const { locale } = useI18n()
const store = usePreferenceStore()

const msg = computed(() =>
  locale.value === 'en' ? settingsMessages.en.history : settingsMessages['zh-CN'].history
)

const searchInput = ref('')
const copiedId = ref<string | null>(null)
const disablePromptOpen = ref(false)
const clearConfirmOpen = ref(false)

onMounted(() => {
  if (props.autoLoad) {
    void store.loadHistory('')
  }
})

function handleSearch() {
  void store.loadHistory(searchInput.value)
}

async function handleToggleSwitch() {
  if (!store.historyConfig.enabled) {
    await store.setHistoryEnabled(true, false)
    return
  }
  if (store.historyItems.length > 0) {
    disablePromptOpen.value = true
    return
  }
  await store.setHistoryEnabled(false, false)
}

async function confirmDisable(clearExisting: boolean) {
  await store.setHistoryEnabled(false, clearExisting)
  disablePromptOpen.value = false
}

async function handleRetentionChange(event: Event) {
  const days = Number((event.target as HTMLSelectElement).value)
  await store.setHistoryRetention(days, store.historyConfig.maxEntries || 500)
}

async function copyHistoryText(id: string, text: string) {
  if (typeof navigator !== 'undefined' && navigator.clipboard?.writeText) {
    await navigator.clipboard.writeText(text)
  }
  copiedId.value = id
  setTimeout(() => {
    if (copiedId.value === id) {
      copiedId.value = null
    }
  }, 1500)
}

async function confirmClearAll() {
  await store.clearHistory()
  clearConfirmOpen.value = false
}
</script>

<template>
  <section class="v-card p-5" data-testid="history-panel">
    <div class="flex flex-wrap items-center justify-between gap-3 border-b border-[var(--line)] pb-4">
      <div>
        <div class="flex items-center gap-2">
          <History class="h-4 w-4 text-[var(--accent)]" />
          <h2 class="text-base font-semibold text-[var(--ink)]">{{ msg.title }}</h2>
        </div>
        <p class="mt-1 text-xs text-[var(--muted)]">{{ msg.subtitle }}</p>
      </div>
      <button
        type="button"
        role="switch"
        :aria-checked="store.historyConfig.enabled"
        data-testid="history-toggle-btn"
        class="inline-flex h-6 w-11 items-center rounded-full p-0.5 transition-colors"
        :class="store.historyConfig.enabled ? 'bg-[var(--accent)]' : 'bg-[var(--line)]'"
        @click="handleToggleSwitch"
      >
        <span
          class="h-5 w-5 rounded-full bg-white shadow transition-transform"
          :class="store.historyConfig.enabled ? 'translate-x-5' : 'translate-x-0'"
        />
      </button>
    </div>

    <div
      v-if="store.historyError"
      class="mt-3 rounded-[var(--radius-control)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2 text-xs text-[var(--danger)]"
    >
      {{ store.historyError }}
    </div>

    <!-- 关闭态 (UI13) -->
    <div
      v-if="!store.historyConfig.enabled"
      class="mt-5 flex flex-col items-center justify-center rounded-[var(--radius-control)] border border-dashed border-[var(--line)] bg-[var(--bg)] px-6 py-10 text-center"
      data-testid="history-disabled-view"
    >
      <div class="flex h-11 w-11 items-center justify-center rounded-full bg-[var(--green-light)] text-[var(--green)]">
        <Shield class="h-5 w-5" />
      </div>
      <h3 class="mt-3 text-sm font-semibold text-[var(--ink)]">{{ msg.closedTitle }}</h3>
      <p class="mt-1 max-w-md text-xs text-[var(--muted)]">{{ msg.closedDesc }}</p>
      <button
        type="button"
        class="v-btn v-btn-primary mt-4"
        data-testid="history-enable-btn"
        @click="store.setHistoryEnabled(true, false)"
      >
        {{ msg.enableBtn }}
      </button>
    </div>

    <!-- 开启态 (UI13b) -->
    <div v-else class="mt-4 space-y-4" data-testid="history-enabled-view">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div class="relative min-w-[220px] flex-1">
          <Search class="pointer-events-none absolute left-3 top-2.5 h-4 w-4 text-[var(--muted)]" />
          <input
            v-model="searchInput"
            type="search"
            data-testid="history-search-input"
            :placeholder="msg.searchPlaceholder"
            class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] py-1.5 pl-9 pr-3 text-sm text-[var(--ink)]"
            @input="handleSearch"
          />
        </div>

        <div class="flex items-center gap-2">
          <label class="text-xs text-[var(--muted)]">{{ msg.retentionLabel }}</label>
          <select
            :value="store.historyConfig.retentionDays"
            data-testid="history-retention-select"
            class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-2.5 py-1.5 text-xs text-[var(--ink)]"
            @change="handleRetentionChange"
          >
            <option :value="7">{{ msg.retention7 }}</option>
            <option :value="30">{{ msg.retention30 }}</option>
            <option :value="90">{{ msg.retention90 }}</option>
            <option :value="0">{{ msg.retentionForever }}</option>
          </select>

          <button
            type="button"
            class="v-btn v-btn-danger !py-1.5 !text-xs"
            :disabled="store.historyItems.length === 0"
            data-testid="history-clear-btn"
            @click="clearConfirmOpen = true"
          >
            <Trash2 class="h-3.5 w-3.5" />
            {{ msg.clearBtn }}
          </button>
        </div>
      </div>

      <div
        v-if="store.historyItems.length === 0"
        class="rounded-[var(--radius-control)] bg-[var(--bg)] py-8 text-center text-xs text-[var(--muted)]"
        data-testid="history-empty"
      >
        {{ msg.empty }}
      </div>

      <div v-else class="divide-y divide-[var(--line)] rounded-[var(--radius-control)] border border-[var(--line)]">
        <div
          v-for="item in store.historyItems"
          :key="item.id"
          class="flex items-start justify-between gap-4 px-4 py-3"
          :data-testid="`history-item-${item.id}`"
        >
          <div class="min-w-0 flex-1">
            <div class="flex flex-wrap items-center gap-2 text-xs text-[var(--muted)]">
              <span class="tabular-nums">{{ item.createdAt }}</span>
              <span>·</span>
              <span class="uppercase">{{ item.mode }}</span>
              <span v-if="item.targetApp">· {{ item.targetApp }}</span>
            </div>
            <p class="mt-1 break-words text-sm text-[var(--ink)]">{{ item.text }}</p>
          </div>
          <div class="flex shrink-0 items-center gap-1.5">
            <button
              type="button"
              class="v-btn v-btn-secondary !px-2.5 !py-1 !text-xs"
              :data-testid="`history-copy-${item.id}`"
              @click="copyHistoryText(item.id, item.text)"
            >
              <Check v-if="copiedId === item.id" class="h-3.5 w-3.5 text-[var(--green)]" />
              <Copy v-else class="h-3.5 w-3.5" />
              {{ copiedId === item.id ? msg.copiedBtn : msg.copyBtn }}
            </button>
            <button
              type="button"
              class="v-btn v-btn-danger !px-2.5 !py-1 !text-xs"
              :data-testid="`history-delete-${item.id}`"
              @click="store.deleteHistoryItem(item.id)"
            >
              {{ msg.deleteBtn }}
            </button>
          </div>
        </div>
      </div>
    </div>

    <!-- 关闭历史时保留或清除已有记录的明确决策弹窗 -->
    <div
      v-if="disablePromptOpen"
      class="fixed inset-0 z-50 flex items-center justify-center bg-black/30 p-4"
      role="dialog"
      aria-modal="true"
      data-testid="history-disable-modal"
      @keydown.escape="disablePromptOpen = false"
    >
      <div class="v-card w-full max-w-md p-5 shadow-lg">
        <h3 class="text-base font-semibold text-[var(--ink)]">{{ msg.disableModalTitle }}</h3>
        <p class="mt-2 text-xs text-[var(--muted)]">{{ msg.disableModalDesc }}</p>
        <div class="mt-4 flex flex-wrap justify-end gap-2">
          <button type="button" class="v-btn v-btn-secondary" @click="disablePromptOpen = false">
            {{ msg.cancelBtn }}
          </button>
          <button
            type="button"
            class="v-btn v-btn-secondary"
            data-testid="history-disable-keep"
            @click="confirmDisable(false)"
          >
            {{ msg.disableKeepBtn }}
          </button>
          <button
            type="button"
            class="v-btn v-btn-danger"
            data-testid="history-disable-clear"
            @click="confirmDisable(true)"
          >
            {{ msg.disableClearBtn }}
          </button>
        </div>
      </div>
    </div>

    <!-- 清空确认弹窗 -->
    <div
      v-if="clearConfirmOpen"
      class="fixed inset-0 z-50 flex items-center justify-center bg-black/30 p-4"
      role="dialog"
      aria-modal="true"
      data-testid="history-clear-modal"
      @keydown.escape="clearConfirmOpen = false"
    >
      <div class="v-card w-full max-w-md p-5 shadow-lg">
        <h3 class="text-base font-semibold text-[var(--ink)]">{{ msg.clearModalTitle }}</h3>
        <p class="mt-2 text-xs text-[var(--muted)]">{{ msg.clearModalDesc }}</p>
        <div class="mt-4 flex justify-end gap-2">
          <button type="button" class="v-btn v-btn-secondary" @click="clearConfirmOpen = false">
            {{ msg.cancelBtn }}
          </button>
          <button
            type="button"
            class="v-btn v-btn-danger"
            data-testid="history-confirm-clear"
            @click="confirmClearAll"
          >
            {{ msg.confirmClearBtn }}
          </button>
        </div>
      </div>
    </div>
  </section>
</template>
