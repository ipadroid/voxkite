<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { APPEARANCE_CHOICES, useAppearance, type AppearanceChoice } from '@/composables/useAppearance'
import { settingsMessages } from '@/locales/settings'

const { locale } = useI18n()
const msg = computed(() => locale.value === 'en' ? settingsMessages.en.general : settingsMessages['zh-CN'].general)
const { choice, setChoice } = useAppearance()
const notice = ref<'saved' | 'error' | null>(null)

function select(next: AppearanceChoice, event: Event) {
  notice.value = setChoice(next) ? 'saved' : 'error'
  if (notice.value === 'error') {
    const picked = event.target as HTMLInputElement
    const previous = picked.closest('fieldset')?.querySelector<HTMLInputElement>(`[value="${choice.value}"]`)
    if (previous) previous.checked = true
  }
}
</script>

<template>
  <fieldset class="appearance-field" data-testid="appearance-picker" aria-describedby="appearance-hint">
    <legend class="v-text-body font-semibold text-[var(--ink)]">{{ msg.theme }}</legend>
    <p id="appearance-hint" class="v-text-aux text-[var(--muted)]">{{ msg.themeDesc }}</p>
    <div class="appearance-options">
      <label v-for="mode in APPEARANCE_CHOICES" :key="mode" class="appearance-option">
        <span class="appearance-swatch" :data-swatch="mode" aria-hidden="true" />
        <input
          type="radio"
          name="voxkite-appearance"
          :value="mode"
          :checked="choice === mode"
          :data-testid="`appearance-${mode}`"
          @change="select(mode, $event)"
        />
        <span class="v-text-aux">{{ mode === 'system' ? msg.themeSystem : mode === 'light' ? msg.themeLight : msg.themeDark }}</span>
      </label>
    </div>
    <p v-if="notice === 'saved'" class="mt-1 v-text-aux text-[var(--accent)]" role="status">{{ msg.themeApplied }}</p>
    <p v-else-if="notice === 'error'" class="mt-1 v-text-aux text-[var(--danger)]" role="alert">{{ msg.themeSaveError }}</p>
  </fieldset>
</template>

<style scoped>
.appearance-field { min-width: 0; margin: .75rem 0 .2rem; padding: 0 0 .65rem; }
.appearance-options { display: grid; grid-template-columns: repeat(3, minmax(0, 1fr)); gap: .45rem; margin-top: .45rem; }
.appearance-option {
  cursor: pointer; display: grid; grid-template-columns: auto minmax(0, 1fr); align-items: center; gap: .2rem .35rem;
  padding: .3rem .4rem; border: 1px solid var(--line-strong); border-radius: var(--radius-control); color: var(--ink);
}
.appearance-option:has(input:checked) { border-color: var(--accent); background: var(--accent-light); }
.appearance-option:has(input:focus-visible) { outline: 2px solid var(--accent); outline-offset: 2px; }
.appearance-option input { accent-color: var(--accent); }
.appearance-swatch { grid-column: 1/-1; height: 1.22rem; border: 1px solid #829aab; border-radius: 4px; position: relative; }
.appearance-swatch[data-swatch="system"] { background: linear-gradient(115deg, #edf5f5 48%, #233344 49%); }
.appearance-swatch[data-swatch="light"] { background: linear-gradient(90deg, #d8e6e8 24%, #f7fbfc 24%); }
.appearance-swatch[data-swatch="dark"] { background: linear-gradient(90deg, #334b5b 24%, #1c2732 24%); }
.appearance-swatch::after { content: ''; position: absolute; top: 30%; left: 36%; width: 34%; height: 2px; border-radius: 4px; background: #448878; box-shadow: 0 4px #8aada3; }
@media (max-width: 700px) { .appearance-options { grid-template-columns: 1fr; } .appearance-option { grid-template-columns: auto minmax(0, 1fr) 34%; } .appearance-swatch { grid-row: 1; grid-column: 3; } }
</style>
