<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { CircleHelp, Sun, Moon, Languages } from 'lucide-vue-next'
import { useOnboardingStore } from '@/stores/onboarding'
import { useAppearance, APPEARANCE_CHOICES, type AppearanceChoice } from '@/composables/useAppearance'
import { settingsMessages } from '@/locales/settings'

defineProps<{ title: string; subtitle?: string }>()
const { t, locale } = useI18n()
const onboarding = useOnboardingStore()
const { choice, setChoice } = useAppearance()
const msg = computed(() => (locale.value === 'en' ? settingsMessages.en : settingsMessages['zh-CN']).general)
function change(event: Event) {
  const field = event.target as HTMLSelectElement
  if (!setChoice(field.value as AppearanceChoice)) {
    field.value = choice.value
    window.alert(msg.value.themeSaveError)
  }
}
</script>

<template>
  <header class="page-head window-drag">
    <div>
      <h1>{{ title }}</h1>
      <p v-if="subtitle" class="sr-only">{{ subtitle }}</p>
    </div>
    <div class="window-controls">
      <slot name="actions" />
      <label :title="msg.theme">
        <Moon v-if="choice === 'dark'" :size="19" aria-hidden="true"/>
        <Sun v-else :size="19" aria-hidden="true"/>
        <select :aria-label="msg.theme" :value="choice" @change="change">
          <option v-for="mode in APPEARANCE_CHOICES" :key="mode" :value="mode">
            {{ mode === 'system' ? msg.themeSystem : mode === 'dark' ? msg.themeDark : msg.themeLight }}
          </option>
        </select>
      </label>
      <button class="tool" type="button" aria-label="切换语言 / Switch Language"
        :title="msg.language" @click="locale = locale === 'zh-CN' ? 'en' : 'zh-CN'">
        <Languages :size="18" aria-hidden="true"/>
      </button>
      <button class="tool" type="button" :title="t('app.openOnboarding')"
        :aria-label="t('app.openOnboarding')" data-testid="open-onboarding-btn" @click="onboarding.openWizard()">
        <CircleHelp :size="19" aria-hidden="true"/>
      </button>
    </div>
  </header>
</template>

<style scoped>
.page-head, .window-controls { display:flex; flex-wrap:wrap; gap:9px; align-items:center; }
.page-head { justify-content:space-between; min-height:36px; }
h1 { font-size:1.41rem; line-height:1.35; letter-spacing:-.03em; font-weight:620; }
.tool, label { width:31px; height:31px; border-radius:8px; color:var(--muted); position:relative;
  display:inline-flex; align-items:center; justify-content:center; }
.tool:hover, label:hover { color:var(--accent); background:var(--surface); }
label:focus-within { outline:2px solid var(--accent); }
select { position:absolute; inset:0; width:100%; height:100%; opacity:0; }
</style>
