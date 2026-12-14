import { afterEach, describe, expect, it, vi } from 'vitest'
import { createAppearance } from '@/composables/useAppearance'

describe('desktop appearance', () => {
  const key = 'voxkite.desktop.appearance'
  afterEach(() => {
    localStorage.clear()
    delete document.documentElement.dataset.theme
    vi.unstubAllGlobals()
  })

  function systemTheme(initial: boolean) {
    const media = new EventTarget() as MediaQueryList
    Object.defineProperty(media, 'matches', { value: initial, writable: true })
    vi.stubGlobal('matchMedia', vi.fn(() => media))
    return (matches: boolean) => {
      Object.defineProperty(media, 'matches', { value: matches })
      media.dispatchEvent(new Event('change'))
    }
  }

  it('follows the system by default and updates an open window', () => {
    const change = systemTheme(false)
    const appearance = createAppearance(window, document.documentElement)
    expect(appearance.choice.value).toBe('system')
    expect(document.documentElement.dataset.theme).toBe('light')
    change(true)
    expect(document.documentElement.dataset.theme).toBe('dark')
    appearance.dispose()
    change(false)
    expect(document.documentElement.dataset.theme).toBe('dark')
  })

  it('keeps a manual choice across restart until system mode is selected', () => {
    const change = systemTheme(true)
    const first = createAppearance(window, document.documentElement)
    expect(first.setChoice('light')).toBe(true)
    change(false)
    change(true)
    expect(document.documentElement.dataset.theme).toBe('light')
    first.dispose()
    const restored = createAppearance(window, document.documentElement)
    expect(restored.choice.value).toBe('light')
    expect(restored.setChoice('system')).toBe(true)
    expect(document.documentElement.dataset.theme).toBe('dark')
    restored.dispose()
  })

  it('ignores invalid saved values and reports a failed write without changing the choice', () => {
    localStorage.setItem(key, 'unsupported')
    systemTheme(false)
    const appearance = createAppearance(window, document.documentElement)
    const blocked = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('blocked') })
    try {
      expect(appearance.setChoice('dark')).toBe(false)
      expect(appearance.choice.value).toBe('system')
      expect(document.documentElement.dataset.theme).toBe('light')
    } finally {
      blocked.mockRestore()
      appearance.dispose()
    }
  })
})
