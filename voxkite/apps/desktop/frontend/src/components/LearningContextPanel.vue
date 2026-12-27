<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ArrowRight,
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

const emit = defineEmits<{
  (e: 'open-dictionary'): void
}>()

const { locale } = useI18n()
const learningStore = useLearningStore()

const sampleContext = ref('Voxkite Kubernetes deployment note')
const isEn = computed(() => locale.value.startsWith('en'))

function openDictionary() {
  emit('open-dictionary')
}

function isSingleCharOriginal(original: string) {
  return Array.from(original.trim()).length === 1
}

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
              {{ isEn ? 'Learn from your edits' : '从你的修改中学习' }}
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
                ? 'Off by default. Checks just the text you dictated for up to 15 seconds. No clipboard or keystroke access.'
                : '默认关闭。开启后，只观察刚输入的片段，最长 15 秒；不读剪贴板、不记录按键。'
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
      <div class="mt-3 grid grid-cols-1 gap-2 rounded-lg bg-[var(--paper)] p-2.5 text-xs sm:grid-cols-3">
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
          <span class="text-[var(--muted)]">{{ isEn ? 'Min Repeats:' : '自动加入所需次数：' }}</span>
          <span class="font-medium text-[var(--ink)]">
            {{ learningStore.state.config.minOccurrences }} {{ isEn ? 'times' : '次' }}
          </span>
        </div>
      </div>

      <!-- 首次使用操作引导 -->
      <div
        class="mt-3 space-y-2 rounded-lg border border-[var(--line)] bg-[var(--paper)] p-3 text-xs"
        data-testid="learning-how-to"
      >
        <div class="grid grid-cols-1 gap-2 sm:grid-cols-3">
          <div class="rounded-md bg-[var(--paper-strong)] p-2 text-[var(--ink)]">
            {{
              isEn
                ? '1. Enable above, then dictate into a supported external app field with your shortcut.'
                : '1. 开启后，在支持的其他应用输入框中用语音输入快捷键听写。'
            }}
          </div>
          <div class="rounded-md bg-[var(--paper-strong)] p-2 text-[var(--ink)]">
            {{
              isEn
                ? '2. Within 15s after input, fix one wrong word in place, keep context, and wait ~1s before switching.'
                : '2. 成功输入后 15 秒内，在原处改一个错词并保留上下文，等约 1 秒再切换。'
            }}
          </div>
          <div class="rounded-md bg-[var(--paper-strong)] p-2 text-[var(--ink)]">
            {{
              isEn
                ? `3. Adopt once under Candidate Corrections, or repeat across ${learningStore.state.config.minOccurrences} dictations to auto-add to your dictionary.`
                : `3. 改 1 次可在「建议词条」手动采纳；不同次听写重复同一纠错达 ${learningStore.state.config.minOccurrences} 次自动加入个人词典。`
            }}
          </div>
        </div>
        <div class="space-y-1 text-[var(--muted)]">
          <p>
            {{
              isEn
                ? 'Example (same-length fix, keep context): "Check openai docs today" → fix "openai" to "OpenAI"'
                : '例句（等长替换，保留上下文）：「今天找小鹿开会」→ 把「小鹿」改为「晓露」'
            }}
          </p>
          <p>
            {{
              isEn
                ? 'External dictation only: Transcribe and Try it here do not trigger learning, and Context assistance is not required.'
                : '仅外部语音输入触发：「语音转写」与「试说一句」不触发，也无需开启「上下文辅助」。'
            }}
          </p>
        </div>
      </div>
    </div>

    <!-- D14 观察范围与限制说明（中英） -->
    <details class="text-sm leading-relaxed text-[var(--muted)]" data-testid="auto-learn-boundary-note">
      <summary class="cursor-pointer font-medium text-[var(--ink)]">
        {{ isEn ? 'What is read and how to undo learning' : '查看读取范围' }}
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
          {{ isEn ? 'Candidate Corrections' : '建议词条' }}
          <span class="ml-1 text-xs font-normal text-[var(--muted)]">
            ({{ learningStore.state.candidates.length }})
          </span>
        </h3>
      </div>

      <div
        v-if="learningStore.state.candidates.length === 0"
        class="flex flex-col items-center gap-2 rounded-lg border border-dashed border-[var(--line)] px-3 py-5 text-center text-xs text-[var(--muted)]"
        data-testid="learning-candidates-empty"
      >
        <span>{{ isEn ? 'No candidate corrections yet.' : '还没有建议词条' }}</span>
        <button
          type="button"
          data-testid="open-dictionary-from-candidates"
          class="inline-flex items-center gap-1 rounded-md border border-[var(--line)] bg-[var(--paper)] px-2.5 py-1 text-xs font-medium text-[var(--accent)] hover:bg-[var(--side)] cursor-pointer"
          @click="openDictionary"
        >
          {{ isEn ? 'Open Personal Dictionary' : '前往个人词典手动添加' }}
          <ArrowRight class="h-3 w-3" />
        </button>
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
            <div
              v-if="isSingleCharOriginal(cand.original)"
              :data-testid="`single-char-candidate-hint-${cand.id}`"
              class="text-xs text-[var(--warn)]"
            >
              {{
                isEn
                  ? 'Single-character source is manual-only and may affect other words; consider adding the full word.'
                  : '单字原词仅支持手动加入，可能影响其他包含该字的词，建议添加完整词。'
              }}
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
              {{ isEn ? 'Add to dictionary' : '加入词典' }}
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
          {{ isEn ? 'Learned Vocabulary' : '已学习词条' }}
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
              {{ isEn ? 'Undo learning' : '撤销学习' }}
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
              {{ isEn ? 'Context assistance' : '上下文辅助' }}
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
                ? 'Off by default. Smart correction and rewriting can use context. Passwords and unverified fields are skipped.'
                : '默认关闭，只在智能纠错或智能润色时为本次处理提供参考。密码框或未验证目标会跳过。'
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
                : '关闭上下文辅助'
              : isEn
                ? 'Enable Context'
                : '开启上下文辅助'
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
          :placeholder="isEn ? 'Sample context text to sanitize...' : '输入一段示例文字，查看哪些内容会被过滤'"
        />
        <button
          type="button"
          data-testid="preview-context-btn"
          class="inline-flex items-center gap-1 rounded-lg border border-[var(--line)] bg-[var(--paper)] px-3 py-1.5 text-xs font-medium text-[var(--ink)] hover:bg-[var(--side)] cursor-pointer"
          @click="handlePreviewContext"
        >
          <Eye class="h-3.5 w-3.5" />
          {{ isEn ? 'Inspect Boundary' : '检查示例' }}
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
                  : '检查通过，仅用作参考'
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
