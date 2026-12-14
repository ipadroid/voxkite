import { readonly, ref } from 'vue'

export const APPEARANCE_CHOICES = ['system', 'light', 'dark'] as const
export type AppearanceChoice = typeof APPEARANCE_CHOICES[number]

const storageKey = 'voxkite.desktop.appearance'

export function createAppearance(win: Window, root: HTMLElement) {
  const media = typeof win.matchMedia === 'function' ? win.matchMedia('(prefers-color-scheme: dark)') : undefined
  const choice = ref<AppearanceChoice>('system')
  try {
    const saved = win.localStorage.getItem(storageKey)
    if (saved === 'light' || saved === 'dark') choice.value = saved
  } catch {
    // Storage can be unavailable; keep the system preference in that window.
  }

  function apply() {
    root.dataset.theme = choice.value === 'system' ? (media?.matches ? 'dark' : 'light') : choice.value
  }

  function setChoice(next: AppearanceChoice) {
    try {
      win.localStorage.setItem(storageKey, next)
    } catch {
      return false
    }
    choice.value = next
    apply()
    return true
  }

  apply()
  media?.addEventListener('change', apply)
  return {
    choice: readonly(choice),
    setChoice,
    dispose: () => media?.removeEventListener('change', apply)
  }
}

let appearance: ReturnType<typeof createAppearance> | undefined
export function useAppearance() {
  return appearance ??= createAppearance(window, document.documentElement)
}
