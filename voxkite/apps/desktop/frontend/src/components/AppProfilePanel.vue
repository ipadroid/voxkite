<script setup lang="ts">
import { onMounted, reactive, ref } from 'vue'
import { AlertTriangle, Plus, ShieldCheck, Trash2 } from 'lucide-vue-next'
import { useProfileStore } from '@/stores/profiles'
import type { AppProfile } from '@/types/dictation'

const profileStore = useProfileStore()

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
}
</script>

<template>
  <div class="space-y-4">
    <!-- 安全回退策略说明 -->
    <div
      data-testid="profile-safety-banner"
      class="flex items-start gap-2.5 rounded-[var(--radius-card)] border border-[var(--accent-line)] bg-[var(--accent-light)] p-3.5 text-xs text-[var(--ink)]"
    >
      <ShieldCheck class="mt-0.5 h-4 w-4 shrink-0 text-[var(--accent)]" />
      <div class="space-y-1">
        <p class="font-medium">
          安全回退策略：未配置、未启用、应用识别失败或密码框时，一律强制回退默认「快速纠错（Fast）」模式（绝不调用 LLM）。
        </p>
        <p class="text-[var(--muted)]">
          语音输入会话在开始时捕获可信目标后解析并冻结本次会话模式（预览与执行一致），录音中切换应用或修改偏好不改变本次会话；目标复验失败时仅保留结果供复制，不调用 LLM、不自动上屏。
        </p>
        <p v-if="profileStore.activeResolved" class="text-[var(--muted)]">
          当前探测目标：
          {{ profileStore.activeResolved.appName || '未知应用' }}
          → 生效模式 <strong>{{ profileStore.activeResolved.textMode }}</strong>
          <span v-if="!profileStore.activeResolved.matched">（回退原因：{{ profileStore.activeResolved.fallbackReason }}）</span>
        </p>
      </div>
    </div>

    <div
      v-if="profileStore.error"
      class="rounded-[var(--radius-control)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2 text-xs text-[var(--danger)]"
    >
      {{ profileStore.error }}
    </div>

    <!-- 新增/编辑表单 -->
    <section class="v-card space-y-3 p-5">
      <h3 class="text-sm font-semibold text-[var(--ink)]">
        {{ editingId ? '编辑应用 Profile' : '新增应用 Profile' }}
      </h3>
      <div class="grid gap-3 md:grid-cols-5">
        <input
          v-model="form.appName"
          data-testid="profile-appname-input"
          type="text"
          placeholder="应用名称（如 VS Code）"
          class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-1.5 text-xs text-[var(--ink)]"
        />
        <input
          v-model="form.bundleId"
          data-testid="profile-bundleid-input"
          type="text"
          placeholder="Bundle ID（如 com.microsoft.VSCode）"
          class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-1.5 font-mono text-xs text-[var(--ink)]"
        />
        <select
          v-model="form.textMode"
          data-testid="profile-mode-select"
          class="rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] px-3 py-1.5 text-xs text-[var(--ink)]"
        >
          <option value="raw">原始识别（raw）</option>
          <option value="fast">快速纠错（fast · 默认）</option>
          <option value="smart">智能纠错（smart · 本地 LLM）</option>
          <option value="rewrite">智能润色（rewrite · 本地 LLM）</option>
        </select>
        <input
          v-model="form.language"
          data-testid="profile-language-input"
          type="text"
          placeholder="语言（可选，如 zh / en）"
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
            {{ editingId ? '保存修改' : '添加规则' }}
          </button>
          <button
            v-if="editingId"
            type="button"
            class="v-btn v-btn-secondary !py-1.5 !px-2.5 !text-xs"
            @click="resetForm"
          >
            取消
          </button>
        </div>
      </div>

      <div
        v-if="form.textMode === 'smart' || form.textMode === 'rewrite'"
        class="flex items-center gap-2 rounded-[var(--radius-control)] border border-[var(--warn-line)] bg-[var(--warn-light)] px-3 py-2 text-xs text-[var(--warn)]"
      >
        <AlertTriangle class="h-3.5 w-3.5 shrink-0" />
        <span>注意：为该应用启用「{{ form.textMode }}」模式后，最终听写结果将调用本地文本模型进行改写，请勿用于高敏感专业原文。</span>
      </div>
    </section>

    <!-- 规则表格 -->
    <section class="v-card overflow-hidden">
      <div
        v-if="profileStore.profiles.length === 0"
        data-testid="profile-empty-state"
        class="p-8 text-center text-xs text-[var(--muted)]"
      >
        暂无自定义应用 Profile，所有应用当前均安全运行于默认「快速纠错（Fast）」模式。
      </div>
      <table v-else class="w-full text-left text-xs" data-testid="profile-table">
        <thead class="border-b border-[var(--line)] bg-[var(--bg)] text-[var(--muted)]">
          <tr>
            <th class="px-4 py-2.5 font-medium">应用</th>
            <th class="px-4 py-2.5 font-medium">Bundle ID</th>
            <th class="px-4 py-2.5 font-medium">处理模式</th>
            <th class="px-4 py-2.5 font-medium">语言</th>
            <th class="px-4 py-2.5 font-medium">启停</th>
            <th class="px-4 py-2.5 text-right font-medium">操作</th>
          </tr>
        </thead>
        <tbody class="divide-y divide-[var(--line)]">
          <tr v-for="p in profileStore.profiles" :key="p.id" :data-testid="`profile-row-${p.id}`">
            <td class="px-4 py-2.5 font-medium text-[var(--ink)]">{{ p.appName }}</td>
            <td class="px-4 py-2.5 font-mono text-[var(--muted)]">{{ p.bundleId || '—' }}</td>
            <td class="px-4 py-2.5">
              <span class="rounded-full bg-[var(--accent-light)] px-2 py-0.5 text-xs font-medium text-[var(--accent)]">
                {{ p.textMode }}
              </span>
            </td>
            <td class="px-4 py-2.5 text-[var(--muted)]">{{ p.language || '自动' }}</td>
            <td class="px-4 py-2.5">
              <input
                type="checkbox"
                :checked="p.enabled"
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
                编辑
              </button>
              <button
                type="button"
                :data-testid="`profile-delete-${p.id}`"
                class="inline-flex items-center text-[var(--danger)] hover:underline"
                @click="profileStore.deleteProfile(p.id)"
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
