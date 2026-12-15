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
        <span class="appearance-swatch" :data-swatch="mode" aria-hidden="true">
          <span v-for="shade in (mode === 'system' ? ['light', 'dark'] : [mode])"
            :key="shade" class="preview" :class="shade">
            <span class="mini">
              <span class="mini-menu"><i/><i/><i/><i/></span>
              <span class="mini-main"><i/><b/><span><i/><i/><i/><i/></span></span>
            </span>
          </span>
        </span>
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
.appearance-field { position:relative; margin-bottom:22px; }
#appearance-hint { position:absolute; right:0; top:-1.3rem; max-width:66%; text-align:right; }
.appearance-options { display:grid; grid-template-columns:repeat(3,minmax(0,1fr)); gap:20px; margin-top:16px; }
.appearance-option { position:relative; cursor:pointer; text-align:center; }
.appearance-option input { position:absolute; top:10px; right:10px; appearance:none; width:18px; height:18px; border-radius:50%; cursor:pointer; }
.appearance-option input:checked { background:var(--solid); }
.appearance-option input:checked::after { content:''; display:block; width:9px; height:5px; margin:5px auto; transform:rotate(-45deg);
  border:solid white; border-width:0 0 1.5px 1.5px; }
.appearance-option:has(input:checked) { color:var(--accent); font-weight:580; }
.appearance-option:has(input:focus-visible) .appearance-swatch { outline:2px solid var(--accent); outline-offset:3px; }
.appearance-swatch { display:block; aspect-ratio:2.2; max-height:165px; margin-bottom:9px;
  overflow:hidden; border-radius:15px; isolation:isolate; position:relative; }
.appearance-swatch:after { content:''; position:absolute; inset:0; border:1px solid var(--line); border-radius:inherit; }
.appearance-option:has(input:checked) .appearance-swatch:after { border:2px solid var(--solid); }
.preview { position:absolute; inset:0; background:#e9edf6; --card:white; --bar:#d9deeb; --tile:#edf0f7; }
.preview.dark { background:#242938; --card:#171a23; --bar:#4a5365; --tile:#292e3d; }
[data-swatch=system] .dark { clip-path:inset(0 0 0 50%); }
.mini { position:absolute; display:flex; inset:15% 13% -4%; border-radius:10px; overflow:hidden; background:var(--card); box-shadow:0 2px 14px #1a294a1a; }
.mini-menu { width:24%; padding:4% 3%; background:var(--card); border-inline-end:1px solid var(--bar); }
.mini-menu:before { content:""; display:block; width:4px; height:4px; background:var(--bar); border-radius:50%; box-shadow:7px 0 var(--bar),14px 0 var(--bar); margin-bottom:30%; }
.mini-menu i,.mini-main>i { display:block; height:4%; width:84%; border-radius:5px; margin:0 auto 18%; background:var(--bar); }
.mini-menu i:first-child { height:10%; width:100%; background:#4283ff42; }
.mini-main { flex:1; padding:5%; }
.mini-main > i { width:22%; margin:0 0 5%; }
.mini-main b { display:block; background:#101832 url('@/assets/silk-trial.webp') center right/77% auto no-repeat;
  height:43%; border-radius:5px; overflow:hidden; padding:6%; }
.mini-main b:before { content:''; display:block; width:36%; height:12%; border-radius:8px; background:white; box-shadow:0 7px #e3e9faad; }
.mini-main > span { display:flex; height:24%; gap:4%; margin-top:7%; }
.mini-main > span i { flex:1; border-radius:4px; background:var(--tile); }
@container(max-width:38rem) { .appearance-options { gap:10px; } .appearance-swatch { aspect-ratio:1.75; } }
</style>
