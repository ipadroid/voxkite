<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { getModelsBridge } from '@/services/models'
import { getPreferenceBridge } from '@/services/preferences'
import { usePreferenceStore } from '@/stores/preferences'
import { useRuntimeStore } from '@/stores/runtime'
import { isStreamingAsrModel } from '@/stores/speech'
import type { ModelViewItem } from '@/types/models'

const props = defineProps<{ kind: 'dictationModel' | 'llmModel'; disabled: boolean }>()
const emit = defineEmits<{ changed: [] }>()
const prefs = usePreferenceStore()
const runtime = useRuntimeStore()
const { locale } = useI18n()
const en = computed(() => locale.value.startsWith('en'))
const text = computed(() => props.kind === 'llmModel')
const selected = computed(() => prefs.preferences.audio[props.kind] || '')
const automatic = computed(() => text.value ? (runtime.snapshot.ownership === 'managed' ? runtime.snapshot.capabilities.text.modelId : '') : prefs.preferences.audio.asrModel || runtime.snapshot.capabilities.asr.modelId)
const available = ref<ModelViewItem[]>([])
const failure = ref('')
const busy = ref(false)
const external = computed(() => text.value && runtime.snapshot.ownership === 'external')
async function refresh() {
  try {
    available.value = (await getModelsBridge().listCatalog(true)).filter(m =>
      m.task === (text.value ? 'llm' : 'asr') && !isStreamingAsrModel(m) &&
      m.verification !== 'blocked' && (m.installedOnDisk || /^(ready|loaded|installed)$/i.test(m.state)))
  } catch {
    failure.value = en.value ? 'Could not read installed models.' : '无法读取已安装模型'
  }
}
onMounted(refresh)
async function change(event: Event) {
  const control = event.target as HTMLSelectElement
  const value = control.value
  control.value = selected.value
  if (busy.value || props.disabled || external.value || selected.value === value) return
  failure.value = ''
  busy.value = true
  try {
    const current = await getPreferenceBridge().getPreferences()
    const saved = await prefs.savePreferences({ ...current, audio: { ...current.audio, [props.kind]: value } })
    if (!saved) throw new Error(prefs.prefsError || '')
    emit('changed')
  } catch (e) {
    failure.value = (e instanceof Error && e.message) || (en.value ? 'Could not switch models.' : '模型切换失败，请重试')
  } finally { busy.value = false }
}
</script>

<template>
  <div class="flex flex-wrap items-center gap-2 text-sm">
    <label class="flex min-w-0 flex-wrap items-center gap-3">
      {{ text ? (en ? 'Rewrite model' : '润色模型') : (en ? 'Dictation model' : '听写模型') }}
      <select :data-testid="kind" class="min-w-0 max-w-full rounded-lg border border-[var(--line)] bg-[var(--paper)] px-3 py-2 text-sm disabled:opacity-60"
        :value="external ? '' : selected" :disabled="disabled || busy || prefs.prefsSaving || prefs.prefsLoading || external" @change="change">
        <option value="">{{ external ? (en ? 'External service' : '由外部服务指定') : (en ? 'Automatic' : '自动') }}{{ automatic ? ' · ' + automatic : '' }}</option>
        <option v-if="selected && !available.some(m => m.id === selected)" :value="selected">{{ selected }}</option>
        <option v-for="m in available" :key="m.id" :value="m.id">{{ m.id }}</option>
      </select>
    </label>
    <span v-if="text && !external" class="text-xs text-[var(--muted)]">{{ en ? 'Changing the default restarts the local service.' : '切换会更改默认润色模型并重启本地服务' }}</span>
    <span v-if="failure" role="alert" class="text-sm text-[var(--danger)]">{{ failure }}</span>
  </div>
</template>
