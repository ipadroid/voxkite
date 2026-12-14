<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  Check,
  Eye,
  RotateCcw,
  ShieldAlert,
  ShieldCheck,
  Sparkles,
  Trash2,
  X
} from 'lucide-vue-next'
import { useLearningStore } from '@/stores/learning'

const { locale } = useI18n()
const learningStore = useLearningStore()

const sampleContext = ref('Voxkite Kubernetes deployment note')
const isEn = computed(() => locale.value.startsWith('en'))

onMounted(() => {
  learningStore.subscribeEvents()
  void learningStore.loadState()
})

onUnmounted(() => {
  learningStore.unsubscribeEvents()
})

async function handleToggleAutoLearn() {
  await learningStore.setAutoLearnEnabled(!learningStore.state.config.autoLearnEnabled)
}

async function handleToggleContextAware() {
  await learningStore.setContextAwareEnabled(!learningStore.state.config.contextAwareEnabled)
}

async function handlePreviewContext() {
  await learningStore.previewContext(sampleContext.value)
}
</script>

<template>
  <div class="space-y-4" data-testid="learning-context-panel">
    <!-- 错误提示 -->
    <div
      v-if="learningStore.error"
      class="flex items-center gap-2 rounded-lg border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2 text-xs text-[var(--danger)]"
      data-testid="learning-error-banner"
    >
      <ShieldAlert class="h-4 w-4 shrink-0" />
      <span>{{ learningStore.error }}</span>
    </div>

    <!-- 自动词汇学习总开关与安全边界 -->
    <div class="rounded-xl border border-[var(--line)] bg-[var(--paper-strong)] p-4">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div class="space-y-1">
          <div class="flex items-center gap-2">
            <Sparkles class="h-4 w-4 text-[var(--accent)]" />
            <h3 class="text-sm font-semibold text-[var(--ink)]">
              {{ isEn ? 'Automatic Vocabulary Learning' : '自动词汇学习' }}
            </h3>
            <span
              class="rounded-full px-2 py-0.5 text-xs font-medium"
              :class="
                learningStore.state.config.autoLearnEnabled
                  ? 'bg-emerald-50 text-[var(--green)]'
                  : 'bg-[var(--side)] text-[var(--muted)]'
              "
            >
              {{
                learningStore.state.config.autoLearnEnabled
                  ? isEn
                    ? 'Enabled'
                    : '已开启'
                  : isEn
                    ? 'Disabled'
                    : '已关闭'
              }}
            </span>
          </div>
          <p class="text-xs text-[var(--muted)]">
            {{
              isEn
                ? 'Only learns after a verified delivery to the same trusted, editable, non-sensitive field, within 15 seconds. Ignores full rewrites, secrets, tokens, and URLs.'
                : '仅在向同一可信、可编辑、非敏感控件成功投递后的 15 秒内学习。自动拦截密码框、应用切换、整句重写与疑似密钥/Token。'
            }}
          </p>
        </div>
        <button
          type="button"
          data-testid="toggle-auto-learn"
          :disabled="learningStore.saving"
          class="rounded-lg px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer disabled:opacity-50"
          :class="
            learningStore.state.config.autoLearnEnabled
              ? 'bg-slate-600 text-white hover:bg-slate-700'
              : 'bg-[var(--accent)] text-[var(--on-accent)] hover:bg-[var(--accent-hover)]'
          "
          @click="handleToggleAutoLearn"
        >
          {{
            learningStore.state.config.autoLearnEnabled
              ? isEn
                ? 'Disable Learning'
                : '关闭自动学习'
              : isEn
                ? 'Enable Learning'
                : '开启自动学习'
          }}
        </button>
      </div>

      <!-- 参数摘要 -->
      <div class="mt-3 grid grid-cols-3 gap-2 rounded-lg bg-[var(--paper)] p-2.5 text-xs">
        <div>
          <span class="text-[var(--muted)]">{{ isEn ? 'Retention:' : '保留期：' }}</span>
          <span class="font-medium text-[var(--ink)]">
            {{ learningStore.state.config.retentionDays }} {{ isEn ? 'days' : '天' }}
          </span>
        </div>
        <div>
          <span class="text-[var(--muted)]">{{ isEn ? 'Max Learned:' : '词条上限：' }}</span>
          <span class="font-medium text-[var(--ink)]">
            {{ learningStore.state.config.maxEntries }}
          </span>
        </div>
        <div>
          <span class="text-[var(--muted)]">{{ isEn ? 'Min Repeats:' : '自动晋升阈值：' }}</span>
          <span class="font-medium text-[var(--ink)]">
            {{ learningStore.state.config.minOccurrences }} {{ isEn ? 'times' : '次' }}
          </span>
        </div>
      </div>
    </div>

    <!-- D14 观察范围与限制说明（中英） -->
    <details class="text-sm leading-relaxed text-[var(--muted)]" data-testid="auto-learn-boundary-note">
      <summary class="cursor-pointer font-medium text-[var(--ink)]">
        {{ isEn ? 'What is read and how to undo learning' : '读取范围与撤销方式' }}
      </summary>
      <p v-if="isEn" class="mt-2">
        Learning is off by default. For up to 15 seconds after delivery, it checks only the just-inserted
        range for stable corrections. It does not read the clipboard or record keystrokes.
        In fields with existing text, only length-preserving edits qualify. Unsupported fields are skipped.
        Switching fields, starting another session, clearing learned terms or turning learning off ends the check.
        Revoke removes the automatic entry and preserves your own edits.
      </p>
      <p v-else class="mt-2">
        首次使用时，自动学习默认关闭。投递成功后 15 秒内仅读取刚插入的文本，确认修改稳定后才计入学习次数。不会读取剪贴板或记录按键。
        输入框已有内容时，只接受长度不变的修改。不支持核对插入范围的输入框会跳过。
        切换输入框、开始新听写、清空已学习词条或关闭学习都会结束观察。撤销只移除自动添加的词条，保留你手动修改过的内容。
      </p>
    </details>

    <!-- 候选词条审核列表 -->
    <div class="rounded-xl border border-[var(--line)] bg-[var(--paper-strong)] p-4 space-y-3">
      <div class="flex items-center justify-between">
        <h3 class="text-sm font-semibold text-[var(--ink)]">
          {{ isEn ? 'Candidate Corrections' : '待审核候选词条' }}
          <span class="ml-1 text-xs font-normal text-[var(--muted)]">
            ({{ learningStore.state.candidates.length }})
          </span>
        </h3>
      </div>

      <div
        v-if="learningStore.state.candidates.length === 0"
        class="rounded-lg border border-dashed border-[var(--line)] py-5 text-center text-xs text-[var(--muted)]"
        data-testid="learning-candidates-empty"
      >
        {{ isEn ? 'No candidate corrections yet.' : '暂无待审核候选词条' }}
      </div>

      <div v-else class="divide-y divide-[var(--line)]">
        <div
          v-for="cand in learningStore.state.candidates"
          :key="cand.id"
          class="flex flex-wrap items-center justify-between gap-2 py-2.5 text-xs"
          :data-testid="`candidate-row-${cand.id}`"
        >
          <div class="space-y-0.5">
            <div class="flex items-center gap-2">
              <span class="rounded bg-[var(--side)] px-1.5 py-0.5 font-mono text-[var(--muted)] line-through">
                {{ cand.original }}
              </span>
              <span class="text-[var(--muted)]">→</span>
              <span class="rounded bg-[var(--accent-light)] px-1.5 py-0.5 font-mono font-medium text-[var(--accent)]">
                {{ cand.corrected }}
              </span>
            </div>
            <div class="text-xs text-[var(--muted)]">
              {{ isEn ? 'Source:' : '来源应用：' }}{{ cand.sourceApp || '-' }} ·
              {{ isEn ? 'Count:' : '出现次数：' }}{{ cand.occurrences }}
            </div>
          </div>

          <div class="flex items-center gap-1.5">
            <button
              type="button"
              :data-testid="`adopt-candidate-${cand.id}`"
              :disabled="learningStore.saving"
              class="inline-flex items-center gap-1 rounded-md bg-[var(--accent)] px-2.5 py-1 text-xs font-medium text-[var(--on-accent)] hover:bg-[var(--accent-hover)] cursor-pointer disabled:opacity-50"
              @click="learningStore.adoptCandidate(cand.id)"
            >
              <Check class="h-3 w-3" />
              {{ isEn ? 'Adopt' : '采纳' }}
            </button>
            <button
              type="button"
              :data-testid="`dismiss-candidate-${cand.id}`"
              :disabled="learningStore.saving"
              class="inline-flex items-center gap-1 rounded-md border border-[var(--line)] px-2.5 py-1 text-xs font-medium text-[var(--muted)] hover:bg-[var(--paper)] cursor-pointer disabled:opacity-50"
              @click="learningStore.dismissCandidate(cand.id)"
            >
              <X class="h-3 w-3" />
              {{ isEn ? 'Dismiss' : '忽略' }}
            </button>
          </div>
        </div>
      </div>
    </div>

    <!-- 已学习词条与一键撤销 -->
    <div class="rounded-xl border border-[var(--line)] bg-[var(--paper-strong)] p-4 space-y-3">
      <div class="flex items-center justify-between">
        <h3 class="text-sm font-semibold text-[var(--ink)]">
          {{ isEn ? 'Learned Vocabulary' : '已学习词条（联动个人词典）' }}
          <span class="ml-1 text-xs font-normal text-[var(--muted)]">
            ({{ learningStore.state.learned.length }})
          </span>
        </h3>
        <button
          v-if="learningStore.state.learned.length > 0 || learningStore.state.candidates.length > 0"
          type="button"
          data-testid="clear-all-learning"
          :disabled="learningStore.saving"
          class="inline-flex items-center gap-1 rounded-md border border-[var(--danger-line)] px-2.5 py-1 text-xs font-medium text-[var(--danger)] hover:bg-[var(--danger-light)] cursor-pointer disabled:opacity-50"
          @click="learningStore.clearAll()"
        >
          <Trash2 class="h-3 w-3" />
          {{ isEn ? 'Clear All' : '全部清空' }}
        </button>
      </div>

      <div
        v-if="learningStore.state.learned.length === 0"
        class="rounded-lg border border-dashed border-[var(--line)] py-5 text-center text-xs text-[var(--muted)]"
        data-testid="learning-learned-empty"
      >
        {{ isEn ? 'No learned entries yet.' : '暂无已学习词条' }}
      </div>

      <div v-else class="divide-y divide-[var(--line)]">
        <div
          v-for="term in learningStore.state.learned"
          :key="term.id"
          class="flex flex-wrap items-center justify-between gap-2 py-2.5 text-xs"
          :data-testid="`learned-row-${term.id}`"
        >
          <div class="space-y-0.5">
            <div class="flex items-center gap-2">
              <span class="font-mono text-[var(--muted)]">{{ term.original }}</span>
              <span class="text-[var(--muted)]">→</span>
              <span class="font-mono font-medium text-[var(--ink)]">{{ term.corrected }}</span>
              <span
                class="rounded-full px-2 py-0.5 text-xs"
                :class="
                  term.enabled
                    ? 'bg-emerald-50 text-[var(--green)]'
                    : 'bg-[var(--side)] text-[var(--muted)]'
                "
              >
                {{ term.enabled ? (isEn ? 'Active' : '生效中') : isEn ? 'Paused' : '已停用' }}
              </span>
            </div>
            <div class="text-xs text-[var(--muted)]">
              {{ isEn ? 'Source:' : '来源：' }}{{ term.sourceApp || '-' }}
            </div>
          </div>

          <div class="flex items-center gap-1.5">
            <button
              type="button"
              :data-testid="`toggle-learned-${term.id}`"
              :disabled="learningStore.saving"
              class="rounded-md border border-[var(--line)] px-2 py-1 text-xs text-[var(--ink)] hover:bg-[var(--paper)] cursor-pointer"
              @click="learningStore.toggleLearnedTerm(term.id, !term.enabled)"
            >
              {{ term.enabled ? (isEn ? 'Disable' : '停用') : isEn ? 'Enable' : '启用' }}
            </button>
            <button
              type="button"
              :data-testid="`revoke-learned-${term.id}`"
              :disabled="learningStore.saving"
              class="inline-flex items-center gap-1 rounded-md border border-[var(--danger-line)] px-2.5 py-1 text-xs font-medium text-[var(--danger)] hover:bg-[var(--danger-light)] cursor-pointer"
              @click="learningStore.revokeLearnedTerm(term.id)"
            >
              <RotateCcw class="h-3 w-3" />
              {{ isEn ? 'Revoke' : '一键撤销' }}
            </button>
          </div>
        </div>
      </div>
    </div>

    <!-- 受控上下文感知与安全边界 -->
    <div class="rounded-xl border border-[var(--line)] bg-[var(--paper-strong)] p-4 space-y-3">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div class="space-y-1">
          <div class="flex items-center gap-2">
            <ShieldCheck class="h-4 w-4 text-emerald-600" />
            <h3 class="text-sm font-semibold text-[var(--ink)]">
              {{ isEn ? 'Context Awareness (Read-Only Data Boundary)' : '上下文感知（默认关闭）' }}
            </h3>
            <span
              class="rounded-full px-2 py-0.5 text-xs font-medium"
              :class="
                learningStore.state.config.contextAwareEnabled
                  ? 'bg-emerald-50 text-[var(--green)]'
                  : 'bg-[var(--side)] text-[var(--muted)]'
              "
            >
              {{
                learningStore.state.config.contextAwareEnabled
                  ? isEn
                    ? 'Enabled'
                    : '已开启'
                  : isEn
                    ? 'Disabled'
                    : '已关闭'
              }}
            </span>
          </div>
          <p class="text-xs text-[var(--muted)]">
            {{
              isEn
                ? 'Blocked on password fields & unverified targets. Raw/Fast never calls LLM. In Smart/Rewrite mode, context is strictly isolated as untrusted read-only data.'
                : '密码框与未验证目标自动拦截；Raw/Fast 模式绝不调用 LLM 或读取上下文；仅在显式 Smart/Rewrite 时以严格隔离的不可信数据块提供参考，防 Prompt Injection。'
            }}
          </p>
        </div>

        <button
          type="button"
          data-testid="toggle-context-aware"
          :disabled="learningStore.saving"
          class="rounded-lg px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer disabled:opacity-50"
          :class="
            learningStore.state.config.contextAwareEnabled
              ? 'bg-slate-600 text-white hover:bg-slate-700'
              : 'bg-[var(--accent)] text-[var(--on-accent)] hover:bg-[var(--accent-hover)]'
          "
          @click="handleToggleContextAware"
        >
          {{
            learningStore.state.config.contextAwareEnabled
              ? isEn
                ? 'Disable Context'
                : '关闭上下文感知'
              : isEn
                ? 'Enable Context'
                : '开启上下文感知'
          }}
        </button>
      </div>

      <!-- 受控上下文预览检查 -->
      <div class="flex flex-wrap items-center gap-2 pt-1">
        <input
          v-model="sampleContext"
          type="text"
          data-testid="context-preview-input"
          class="flex-1 min-w-[200px] rounded-lg border border-[var(--line)] bg-[var(--paper)] px-3 py-1.5 text-xs text-[var(--ink)]"
          :placeholder="isEn ? 'Sample context text to sanitize...' : '输入示例上下文以检测安全过滤与边界隔离...'"
        />
        <button
          type="button"
          data-testid="preview-context-btn"
          class="inline-flex items-center gap-1 rounded-lg border border-[var(--line)] bg-[var(--paper)] px-3 py-1.5 text-xs font-medium text-[var(--ink)] hover:bg-[var(--side)] cursor-pointer"
          @click="handlePreviewContext"
        >
          <Eye class="h-3.5 w-3.5" />
          {{ isEn ? 'Inspect Boundary' : '检查安全边界' }}
        </button>
      </div>

      <div
        v-if="learningStore.previewPacket"
        class="rounded-lg border border-[var(--line)] bg-[var(--paper)] p-3 text-xs space-y-1"
        data-testid="context-preview-result"
      >
        <div class="flex items-center gap-2 font-medium">
          <span
            :class="learningStore.previewPacket.allowed ? 'text-[var(--green)]' : 'text-[var(--warn)]'"
          >
            {{
              learningStore.previewPacket.allowed
                ? isEn
                  ? 'Allowed (Isolated Data Block)'
                  : '已通过校验（已封装为不可信数据块）'
                : `${isEn ? 'Blocked:' : '已拦截：'}${learningStore.previewPacket.blockedReason}`
            }}
          </span>
        </div>
        <pre
          v-if="learningStore.previewPacket.formattedBlock"
          class="whitespace-pre-wrap break-all font-mono text-xs text-[var(--muted)]"
        >{{ learningStore.previewPacket.formattedBlock }}</pre>
      </div>
    </div>
  </div>
</template>
