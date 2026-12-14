<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { BookOpen, Edit3, Plus, Search, Trash2, X } from 'lucide-vue-next'
import { usePreferenceStore } from '@/stores/preferences'
import { settingsMessages } from '@/locales/settings'
import type { VocabularyTerm } from '@/types/preferences'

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
  locale.value === 'en' ? settingsMessages.en.dictionary : settingsMessages['zh-CN'].dictionary
)

const searchInput = ref('')
const modalOpen = ref(false)
const formError = ref<string | null>(null)
const submitting = ref(false)

const editingId = ref<string>('')
const formSource = ref('')
const formTarget = ref('')
const formScope = ref('global')
const formNote = ref('')
const formCaseSensitive = ref(false)
const formEnabled = ref(true)

onMounted(() => {
  if (props.autoLoad) {
    void store.loadTerms('')
  }
})

function handleSearchInput() {
  void store.loadTerms(searchInput.value)
}

function openCreateModal() {
  editingId.value = ''
  formSource.value = ''
  formTarget.value = ''
  formScope.value = 'global'
  formNote.value = ''
  formCaseSensitive.value = false
  formEnabled.value = true
  formError.value = null
  modalOpen.value = true
}

function openEditModal(term: VocabularyTerm) {
  editingId.value = term.id
  formSource.value = term.source
  formTarget.value = term.target
  formScope.value = term.scope || 'global'
  formNote.value = term.note || ''
  formCaseSensitive.value = term.caseSensitive
  formEnabled.value = term.enabled
  formError.value = null
  modalOpen.value = true
}

function closeModal() {
  modalOpen.value = false
  formError.value = null
}

async function submitTerm() {
  const source = formSource.value.trim()
  const target = formTarget.value.trim()
  if (!source || !target) {
    formError.value = msg.value.validationEmpty
    return
  }
  if ([...source].length > 64 || [...target].length > 64) {
    formError.value = msg.value.validationLength
    return
  }

  submitting.value = true
  formError.value = null
  try {
    const saved = await store.upsertTerm({
      id: editingId.value,
      source,
      target,
      scope: formScope.value.trim() || 'global',
      caseSensitive: formCaseSensitive.value,
      enabled: formEnabled.value,
      note: formNote.value.trim()
    })
    if (saved) {
      closeModal()
    } else if (store.termsError) {
      formError.value = store.termsError
    }
  } finally {
    submitting.value = false
  }
}

async function handleToggle(term: VocabularyTerm) {
  await store.toggleTerm(term.id, !term.enabled)
}

async function handleDelete(term: VocabularyTerm) {
  await store.deleteTerm(term.id)
}
</script>

<template>
  <section class="v-card p-5" data-testid="dictionary-panel">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div>
        <div class="flex items-center gap-2">
          <BookOpen class="h-4 w-4 text-[var(--accent)]" />
          <h2 class="text-base font-semibold text-[var(--ink)]">{{ msg.title }}</h2>
        </div>
        <p class="mt-1 text-xs text-[var(--muted)]">{{ msg.desc }}</p>
      </div>
      <button
        type="button"
        class="v-btn v-btn-primary"
        data-testid="dict-add-btn"
        @click="openCreateModal"
      >
        <Plus class="h-4 w-4" />
        {{ msg.addBtn }}
      </button>
    </div>

    <div class="mt-4 flex flex-wrap items-center justify-between gap-3">
      <div class="relative min-w-[240px] flex-1">
        <Search class="pointer-events-none absolute left-3 top-2.5 h-4 w-4 text-[var(--muted)]" />
        <input
          v-model="searchInput"
          type="search"
          data-testid="dict-search-input"
          :placeholder="msg.searchPlaceholder"
          class="w-full rounded-[var(--radius-control)] border border-[var(--line)] bg-[var(--paper)] py-1.5 pl-9 pr-3 text-sm text-[var(--ink)]"
          @input="handleSearchInput"
        />
      </div>
      <span class="tabular-nums text-xs text-[var(--muted)]" data-testid="dict-count">
        {{ store.terms.length }} {{ msg.countUnit }}
      </span>
    </div>

    <div
      v-if="store.termsError && !modalOpen"
      class="mt-3 flex items-center justify-between rounded-[var(--radius-control)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2 text-xs text-[var(--danger)]"
      data-testid="dict-error"
    >
      <span>{{ store.termsError }}</span>
      <button type="button" class="underline" @click="store.loadTerms(searchInput)">
        {{ locale === 'en' ? 'Retry' : '重试' }}
      </button>
    </div>

    <div class="mt-4 overflow-x-auto">
      <table class="w-full border-collapse text-left text-sm">
        <thead>
          <tr class="border-b border-[var(--line)] text-xs font-medium text-[var(--muted)]">
            <th class="py-2 pr-3">{{ msg.colTarget }}</th>
            <th class="py-2 pr-3">{{ msg.colSource }}</th>
            <th class="py-2 pr-3">{{ msg.colScope }}</th>
            <th class="py-2 pr-3">{{ msg.colStatus }}</th>
            <th class="py-2 text-right">{{ msg.colActions }}</th>
          </tr>
        </thead>
        <tbody>
          <tr v-if="store.termsLoading">
            <td colspan="5" class="py-6 text-center text-xs text-[var(--muted)]">
              {{ locale === 'en' ? 'Loading...' : '正在加载词典...' }}
            </td>
          </tr>
          <tr v-else-if="store.terms.length === 0">
            <td colspan="5" class="py-6 text-center text-xs text-[var(--muted)]" data-testid="dict-empty">
              {{ searchInput.trim() ? msg.noMatch : msg.empty }}
            </td>
          </tr>
          <tr
            v-for="term in store.terms"
            v-else
            :key="term.id"
            class="border-b border-[var(--line)] last:border-b-0"
            :data-testid="`dict-row-${term.id}`"
          >
            <td class="py-2.5 pr-3 font-medium text-[var(--ink)]">
              <div>{{ term.target }}</div>
              <div v-if="term.note" class="text-xs font-normal text-[var(--muted)]">{{ term.note }}</div>
            </td>
            <td class="py-2.5 pr-3 font-mono text-xs text-[var(--ink)]">
              {{ term.source }}
              <span
                v-if="term.caseSensitive"
                class="ml-1 rounded bg-[var(--bg)] px-1.5 py-0.5 text-xs text-[var(--muted)]"
              >
                Aa
              </span>
            </td>
            <td class="py-2.5 pr-3 text-xs text-[var(--muted)]">{{ term.scope || 'global' }}</td>
            <td class="py-2.5 pr-3">
              <button
                type="button"
                role="switch"
                :aria-checked="term.enabled"
                :data-testid="`dict-toggle-${term.id}`"
                class="inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-xs font-medium"
                :class="
                  term.enabled
                    ? 'bg-[var(--green-light)] text-[var(--green)]'
                    : 'bg-[var(--bg)] text-[var(--muted)]'
                "
                @click="handleToggle(term)"
              >
                {{ term.enabled ? msg.enabled : msg.disabled }}
              </button>
            </td>
            <td class="py-2.5 text-right">
              <div class="inline-flex items-center gap-1.5">
                <button
                  type="button"
                  class="v-btn v-btn-secondary !px-2.5 !py-1 !text-xs"
                  :data-testid="`dict-edit-${term.id}`"
                  @click="openEditModal(term)"
                >
                  <Edit3 class="h-3.5 w-3.5" />
                  {{ msg.edit }}
                </button>
                <button
                  type="button"
                  class="v-btn v-btn-danger !px-2.5 !py-1 !text-xs"
                  :data-testid="`dict-delete-${term.id}`"
                  @click="handleDelete(term)"
                >
                  <Trash2 class="h-3.5 w-3.5" />
                  {{ msg.del }}
                </button>
              </div>
            </td>
          </tr>
        </tbody>
      </table>
    </div>

    <div class="mt-4 rounded-[var(--radius-control)] bg-[var(--accent-light)] px-3 py-2.5 text-xs text-[var(--ink)]">
      {{ msg.note }}
    </div>

    <!-- 新增 / 编辑词条弹窗 -->
    <div
      v-if="modalOpen"
      class="fixed inset-0 z-50 flex items-center justify-center bg-black/30 p-4"
      role="dialog"
      aria-modal="true"
      data-testid="dict-modal"
      @keydown.escape="closeModal"
    >
      <div class="v-card w-full max-w-md p-5 shadow-lg">
        <div class="flex items-center justify-between">
          <h3 class="text-base font-semibold text-[var(--ink)]">
            {{ editingId ? msg.modalEditTitle : msg.modalAddTitle }}
          </h3>
          <button
            type="button"
            class="rounded p-1 text-[var(--muted)] hover:bg-[var(--bg)]"
            @click="closeModal"
          >
            <X class="h-4 w-4" />
          </button>
        </div>

        <form class="mt-4 space-y-3" @submit.prevent="submitTerm">
          <div>
            <label class="mb-1 block text-xs font-medium text-[var(--ink)]">{{ msg.fieldTarget }}</label>
            <input
              v-model="formTarget"
              type="text"
              data-testid="dict-input-target"
              placeholder="Voxkite"
              class="w-full rounded-[var(--radius-control)] border border-[var(--line)] px-3 py-1.5 text-sm"
            />
          </div>
          <div>
            <label class="mb-1 block text-xs font-medium text-[var(--ink)]">{{ msg.fieldSource }}</label>
            <input
              v-model="formSource"
              type="text"
              data-testid="dict-input-source"
              placeholder="voice kite"
              class="w-full rounded-[var(--radius-control)] border border-[var(--line)] px-3 py-1.5 text-sm"
            />
          </div>
          <div class="grid grid-cols-2 gap-3">
            <div>
              <label class="mb-1 block text-xs font-medium text-[var(--ink)]">{{ msg.fieldScope }}</label>
              <input
                v-model="formScope"
                type="text"
                data-testid="dict-input-scope"
                class="w-full rounded-[var(--radius-control)] border border-[var(--line)] px-3 py-1.5 text-sm"
              />
            </div>
            <div>
              <label class="mb-1 block text-xs font-medium text-[var(--ink)]">{{ msg.fieldNote }}</label>
              <input
                v-model="formNote"
                type="text"
                data-testid="dict-input-note"
                class="w-full rounded-[var(--radius-control)] border border-[var(--line)] px-3 py-1.5 text-sm"
              />
            </div>
          </div>

          <div class="flex flex-wrap items-center gap-4 pt-1 text-xs text-[var(--ink)]">
            <label class="inline-flex items-center gap-2">
              <input v-model="formCaseSensitive" type="checkbox" data-testid="dict-input-case" />
              {{ msg.fieldCase }}
            </label>
            <label class="inline-flex items-center gap-2">
              <input v-model="formEnabled" type="checkbox" data-testid="dict-input-enabled" />
              {{ msg.fieldEnabled }}
            </label>
          </div>

          <div
            v-if="formError"
            class="rounded-[var(--radius-control)] border border-[var(--danger-line)] bg-[var(--danger-light)] px-3 py-2 text-xs text-[var(--danger)]"
            data-testid="dict-form-error"
          >
            {{ formError }}
          </div>

          <div class="flex justify-end gap-2 pt-2">
            <button type="button" class="v-btn v-btn-secondary" @click="closeModal">
              {{ msg.cancel }}
            </button>
            <button
              type="submit"
              class="v-btn v-btn-primary"
              :disabled="submitting"
              data-testid="dict-submit-btn"
            >
              {{ msg.save }}
            </button>
          </div>
        </form>
      </div>
    </div>
  </section>
</template>
