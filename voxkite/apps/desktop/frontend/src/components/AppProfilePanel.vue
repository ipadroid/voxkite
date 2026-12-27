<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { computed, onMounted, reactive, ref } from 'vue'
import { AlertTriangle, Plus, Trash2 } from 'lucide-vue-next'
import { usePreferenceStore } from '@/stores/preferences'
import { useProfileStore } from '@/stores/profiles'
import type { AppProfile } from '@/types/dictation'

const preferenceStore = usePreferenceStore()
const profileStore = useProfileStore()
const { locale } = useI18n()
const en = computed(() => locale.value.startsWith('en'))
const modes = computed(() => en.value
  ? { raw: 'Keep original', fast: 'Quick correction', smart: 'Smart correction', rewrite: 'Rewrite' }
  : { raw: '保留原文', fast: '快速纠错', smart: '智能纠错', rewrite: '智能润色' }
)

const resolvedDisplayMode = computed(() => {
  const resolved = profileStore.activeResolved
  if (!resolved) return 'fast'
  if (!resolved.matched && resolved.fallbackReason === 'no_matching_profile') {
    return preferenceStore.preferences.textProcessing?.defaultMode || resolved.textMode
  }
  return resolved.textMode
})

const resolvedReasonText = computed(() => {
  const resolved = profileStore.activeResolved
  if (!resolved || resolved.matched || !resolved.fallbackReason) return ''
  const reason = resolved.fallbackReason
  if (reason === 'no_matching_profile') {
    return en.value ? 'No matching app profile; using global default' : '未匹配应用规则，使用全局默认'
  }
  if (/secure|password/i.test(reason)) {
    return en.value ? 'Protected input field; staying on Quick correction (Fast)' : '受保护输入框，维持快速纠错 (Fast)'
  }
  if (/unverified|unknown|no_active_target|lookup_failed/i.test(reason) || (!resolved.appName && !resolved.bundleId)) {
    return en.value ? 'Target app unverified; staying on Quick correction (Fast)' : '目标应用未验证，维持快速纠错 (Fast)'
  }
  return reason
})

const editingId = ref('')
const form = reactive<{
  appName: string
  bundleId: string
  textMode: AppProfile['textMode']
  language: string
  vocabTag: string
  enabled: boolean
}>({
  appName: '',
  bundleId: '',
  textMode: 'fast',
  language: '',
  vocabTag: '',
  enabled: true
})

onMounted(() => {
  void profileStore.loadProfiles()
  void profileStore.probeActiveTarget()
})

function resetForm() {
  editingId.value = ''
  form.appName = ''
  form.bundleId = ''
  form.textMode = 'fast'
  form.language = ''
  form.vocabTag = ''
  form.enabled = true
}

function startEdit(p: AppProfile) {
  editingId.value = p.id
  form.appName = p.appName
  form.bundleId = p.bundleId
  form.textMode = p.textMode
  form.language = p.language ?? ''
  form.vocabTag = p.vocabTag ?? ''
  form.enabled = p.enabled
}

async function handleSubmit() {
  if (!form.bundleId.trim() && !form.appName.trim()) return
  try {
    await profileStore.upsertProfile({
      id: editingId.value,
      bundleId: form.bundleId.trim(),
      appName: form.appName.trim(),
      textMode: form.textMode,
      language: form.language.trim(),
      vocabTag: form.vocabTag.trim(),
      enabled: form.enabled
    })
    resetForm()
  } catch {
    // The store exposes the error. Keep the form intact for retry.
  }
}
</script>

<template>
  <div class="space-y-4">
    <section data-testid="profile-safety-banner" class="space-y-2">
      <h2 class="text-base font-semibold">{{ en ? 'Per-app settings' : '按应用设置' }}</h2>
      <p class="text-sm text-[var(--muted)]">
        {{ en ? 'Only the apps you choose use these settings. Others follow the default.'
          : '只改变选中应用的语音输入方式；其他应用使用默认设置。' }}
      </p>
      <details class="text-xs text-[var(--muted)]">
        <summary class="cursor-pointer text-[var(--accent)]">{{ en ? 'How this works' : '录音时如何应用' }}</summary>
        <p class="mt-2">
          {{ en ? 'The target and mode are set when recording starts. If the target changes, the result is kept for copying.'
            : '开始录音时确定目标和处理方式。若结束时目标已变化，保留结果供复制。' }}
        </p>
        <p v-if="profileStore.activeResolved" data-testid="profile-active-resolved" class="mt-1">
          {{ profileStore.activeResolved.appName || (en ? 'Unknown app' : '未知应用') }}
          · {{ modes[resolvedDisplayMode] }}
          <span v-if="resolvedReasonText">
            ({{ resolvedReasonText }})
          </span>
        </p>
      </details>
    </section>

    <div
      v-if="profileStore.error"
      class="rounded-[var(--radius-control)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2 text-xs text-[var(--danger)]"
    >
      {{ profileStore.error }}
    </div>

    <!-- 新增/编辑表单 -->
    <section class="v-card space-y-3 p-5">
      <h3 class="text-sm font-semibold text-[var(--ink)]">
        {{ editingId ? (en ? 'Edit settings' : '编辑应用配置') : (en ? 'Add an app' : '添加应用配置') }}
      </h3>
      <div class="grid gap-3 grid-cols-[repeat(auto-fit,minmax(min(100%,13rem),1fr))] [&>*]:min-w-0">
        <input
          v-model="form.appName"
          data-testid="profile-appname-input"
          type="text"
          :aria-label="en ? 'App name' : '应用名称'" :placeholder="en ? 'App name, e.g. VS Code' : '应用名称，如 VS Code'"
          class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-1.5 text-xs text-[var(--ink)]"
        />
        <input
          v-model="form.bundleId"
          data-testid="profile-bundleid-input"
          type="text"
          aria-label="Bundle ID" placeholder="Bundle ID"
          class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-1.5 font-mono text-xs text-[var(--ink)]"
        />
        <select
          v-model="form.textMode"
          data-testid="profile-mode-select" :aria-label="en ? 'Text mode' : '处理方式'"
          class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-1.5 text-xs text-[var(--ink)]"
        >
          <option v-for="(label, key) in modes" :key="key" :value="key">{{ label }}</option>
        </select>
        <input
          v-model="form.language"
          data-testid="profile-language-input"
          type="text"
          :aria-label="en ? 'Language' : '语言'" :placeholder="en ? 'Language (optional), e.g. zh' : '语言（可选），如 zh / en'"
          class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-1.5 text-xs text-[var(--ink)]"
        />
        <div class="flex items-center gap-2">
          <button
            type="button"
            data-testid="btn-profile-save"
            class="v-btn v-btn-primary !py-1.5 !px-3 !text-xs flex-1"
            :disabled="profileStore.saving || (!form.bundleId.trim() && !form.appName.trim())"
            @click="handleSubmit"
          >
            <Plus class="h-3.5 w-3.5" />
            {{ editingId ? (en ? 'Save changes' : '保存更改') : (en ? 'Add app' : '添加应用配置') }}
          </button>
          <button
            v-if="editingId"
            type="button"
            class="v-btn v-btn-secondary !py-1.5 !px-2.5 !text-xs"
            @click="resetForm"
          >
            {{ en ? 'Cancel' : '取消' }}
          </button>
        </div>
      </div>

      <div
        v-if="form.textMode === 'smart' || form.textMode === 'rewrite'"
        class="flex items-center gap-2 rounded-[var(--radius-control)] border border-[var(--warn-line)] bg-[var(--warn-light)] px-3 py-2 text-xs text-[var(--warn)]"
      >
        <AlertTriangle class="h-3.5 w-3.5 shrink-0" />
        <span>{{ en ? 'A local model can change your wording. Choose Keep original for verbatim text.' : '本地模型可能改变措辞。需要逐字记录时，请选择「保留原文」。' }}</span>
      </div>
    </section>

    <!-- 规则表格 -->
    <section class="v-card overflow-auto">
      <div
        v-if="profileStore.profiles.length === 0"
        data-testid="profile-empty-state"
        class="p-8 text-center text-xs text-[var(--muted)]"
      >
        {{ en ? 'No apps have custom settings yet.' : '还没有单独设置的应用。' }}
      </div>
      <table v-else class="w-full text-left text-xs" data-testid="profile-table">
        <thead class="border-b border-[var(--line)] bg-[var(--bg)] text-[var(--muted)]">
          <tr>
            <th class="px-4 py-2.5 font-medium">{{ en ? 'App' : '应用' }}</th>
            <th class="px-4 py-2.5 font-medium">Bundle ID</th>
            <th class="px-4 py-2.5 font-medium">{{ en ? 'Text mode' : '处理方式' }}</th>
            <th class="px-4 py-2.5 font-medium">{{ en ? 'Language' : '语言' }}</th>
            <th class="px-4 py-2.5 font-medium">{{ en ? 'Enabled' : '启用' }}</th>
            <th class="px-4 py-2.5 text-right font-medium">{{ en ? 'Actions' : '操作' }}</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-[var(--line)]">
          <tr v-for="p in profileStore.profiles" :key="p.id" :data-testid="`profile-row-${p.id}`">
            <td class="px-4 py-2.5 font-medium text-[var(--ink)]">{{ p.appName }}</td>
            <td class="px-4 py-2.5 font-mono text-[var(--muted)]">{{ p.bundleId || '—' }}</td>
            <td class="px-4 py-2.5">
              <span class="rounded-full bg-[var(--accent-light)] px-2 py-0.5 text-xs font-medium text-[var(--accent)]">
                {{ modes[p.textMode] }}
              </span>
            </td>
            <td class="px-4 py-2.5 text-[var(--muted)]">| '自动' }}|{{ p.language || (en ? 'Auto' : '自动') }}|| '自动' }}</td>
            <td class="px-4 py-2.5">
              <input
                type="checkbox"
                :checked="p.enabled" :aria-label="(en ? 'Enable ' : '启用 ') + (p.appName || p.bundleId)"
                :data-testid="`profile-toggle-${p.id}`"
                class="accent-[#2458D6]"
                @change="profileStore.toggleProfile(p.id, ($event.target as HTMLInputElement).checked)"
              />
            </td>
            <td class="px-4 py-2.5 text-right space-x-2">
              <button
                type="button"
                class="text-[var(--accent)] hover:underline"
                @click="startEdit(p)"
              >
                {{ en ? 'Edit' : '编辑' }}
              </button>
              <button
                type="button"
                :data-testid="`profile-delete-${p.id}`"
                class="inline-flex items-center text-[var(--danger)] hover:underline"
                :aria-label="(en ? 'Remove ' : '移除 ') + (p.appName || p.bundleId)" @click="profileStore.deleteProfile(p.id)"
              >
                <Trash2 class="h-3.5 w-3.5" />
              </button>
            </td>
          </tr>
        </tbody>
      </table>
    </section>
  </div>
</template>
