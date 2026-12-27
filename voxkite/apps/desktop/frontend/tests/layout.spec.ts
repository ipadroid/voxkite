import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import App from '@/App.vue'
import { routes } from '@/router'
import { createDesktopI18n } from '@/locales'
import { setRuntimeBridge, type RuntimeBridge } from '@/services/runtime'
import { createEmptySnapshot } from '@/stores/runtime'
import type { RuntimeSnapshot } from '@/types/runtime'
import { useOnboardingStore } from '@/stores/onboarding'
import shellSource from '@/components/AppShell.vue?raw'
import sidebarSource from '@/components/SidebarNav.vue?raw'
import onboardingSource from '@/components/OnboardingWizard.vue?raw'

const mainCss = readFileSync(resolve(process.cwd(), 'src/styles/main.css'), 'utf8')

interface CssRule {
  selectors: string[]
  body: string
}

function cssRules(source: string): CssRule[] {
  const sanitized = source.replace(/\/\*[\s\S]*?\*\//g, '')
  const rules: CssRule[] = []
  const pattern = /([^{}]+)\{([^{}]*)\}/g
  let match: RegExpExecArray | null
  while ((match = pattern.exec(sanitized))) {
    rules.push({
      selectors: match[1].split(',').map((s) => s.trim()),
      body: match[2]
    })
  }
  return rules
}

function ruleFor(rules: CssRule[], selector: string): CssRule | undefined {
  return rules.find((rule) => rule.selectors.includes(selector))
}

function createMockRuntimeBridge(): RuntimeBridge {
  const snapshot: RuntimeSnapshot = createEmptySnapshot()
  return {
    connect: vi.fn(async () => snapshot),
    connectOrStart: vi.fn(async () => snapshot),
    snapshot: vi.fn(async () => snapshot),
    capabilities: vi.fn(async () => snapshot.capabilities),
    startManaged: vi.fn(async () => snapshot),
    stopManaged: vi.fn(async () => snapshot),
    forceStopManaged: vi.fn(async () => snapshot),
    restartManaged: vi.fn(async () => snapshot),
    releaseIdleModels: vi.fn(async () => ({ released: [] })),
    getKeepModelsResident: vi.fn(async () => false),
    setKeepModelsResident: vi.fn(async () => snapshot),
    onEvent: vi.fn(() => () => {})
  }
}

describe('macOS whole-window overscroll shell (D01)', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('pins the document root so the window chrome cannot scroll or rubber-band', () => {
    const rules = cssRules(mainCss)
    const root = rules.find((rule) =>
      rule.selectors.includes('html') && rule.selectors.includes('body') && /overflow:\s*hidden/.test(rule.body)
    )
    expect(root?.body).toMatch(/height:\s*100%/)
    expect(root?.body).toMatch(/overscroll-behavior:\s*none/)

    const pinnedBody = rules.find((rule) =>
      rule.selectors.includes('body') && /position:\s*fixed/.test(rule.body)
    )
    expect(pinnedBody?.body).toMatch(/inset:\s*0/)

    const app = rules.find((rule) =>
      rule.selectors.includes('#app') && /overflow:\s*hidden/.test(rule.body)
    )
    expect(app?.body).toMatch(/height:\s*100%/)
  })

  it('keeps workspace and sidebar scrolling independent and contained', () => {
    const workspace = ruleFor(cssRules(mainCss), '.workspace-scroll')
    expect(workspace?.body).toMatch(/overflow-y:\s*auto/)
    expect(workspace?.body).toMatch(/overscroll-behavior:\s*none/)

    const sidebarNav = ruleFor(cssRules(sidebarSource), 'nav')
    expect(sidebarNav?.body).toMatch(/overflow-y:\s*auto/)
    expect(sidebarNav?.body).toMatch(/overscroll-behavior:\s*none/)
  })

  it('keeps dialogs and onboarding overlays fixed outside the scrolling workspace', () => {
    const wizard = onboardingSource.match(/<div\s+v-if="store\.wizardOpen"[\s\S]*?data-testid="onboarding-wizard"[^>]*>/)
    expect(wizard?.[0]).toMatch(/class="[^"]*\bfixed\b[^"]*\binset-0\b/)
    expect(shellSource).toMatch(/<ServiceControlDialog\s*\/>\s*<OnboardingWizard\s*\/>/)
  })

  it('mounts the fixed shell around an internal workspace scroller on the TTS page', async () => {
    setRuntimeBridge(createMockRuntimeBridge())
    const pinia = createPinia()
    setActivePinia(pinia)
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/tts')
    await router.isReady()

    const wrapper = mount(App, {
      global: { plugins: [pinia, router, createDesktopI18n('zh-CN')] }
    })
    try {
      await flushPromises()

      const shell = wrapper.get('[data-testid="app-shell"]')
      expect(shell.classes()).toContain('h-full')
      expect(shell.classes()).toContain('overflow-hidden')

      const main = wrapper.get('main')
      expect(main.classes()).toContain('workspace-scroll')
      expect(main.classes()).toContain('overflow-y-auto')
      expect(main.classes()).toContain('overscroll-none')
      expect(main.classes()).toContain('min-h-0')
      expect(main.find('[data-testid="workspace-canvas"]').exists()).toBe(true)

      const sidebar = wrapper.get('aside.sidebar')
      expect(sidebar.element.closest('main')).toBeNull()
      expect(wrapper.get('[data-testid="window-drag-strip"]').element.closest('main')).toBeNull()

      const onboarding = useOnboardingStore()
      await onboarding.openWizard()
      const wizard = wrapper.get('[data-testid="onboarding-wizard"]')
      expect(wizard.classes()).toContain('fixed')
      expect(wizard.classes()).toContain('inset-0')
      expect(wizard.element.closest('main')).toBeNull()
    } finally {
      wrapper.unmount()
    }
  })
})
