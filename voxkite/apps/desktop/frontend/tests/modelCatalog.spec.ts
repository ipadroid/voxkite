import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { Call } from '@wailsio/runtime'
import { useRuntimeStore } from '@/stores/runtime'
import ModelsPage from '@/pages/ModelsPage.vue'
import { createDesktopI18n } from '@/locales'
import { setModelsBridge, wailsModelsBridge, type ModelsBridge } from '@/services/models'

vi.mock('@wailsio/runtime', () => ({ Call: { ByName: vi.fn() }, Events: { On: vi.fn() } }))

const url = 'https://example.com/catalog.json'
const original = { url, defaultUrl: url, active: 0, pending: 0, added: 0 }
const source = vi.fn(async () => ({ ...original }))
const save = vi.fn(async (value: string) => ({ ...original, url: value || url }))
const refresh = vi.fn(async () => ({ ...original }))
const bridge = {
  listCatalog: vi.fn(async () => []), onEvent: vi.fn(() => () => {}),
  getResourceOverview: vi.fn(async () => ({})), getModelDirectory: vi.fn(async () => ({})),
  getAutoLoadModels: vi.fn(async () => []), installModel: vi.fn(),
  getCatalogSource: source, saveCatalogSource: save, refreshCatalog: refresh
} as unknown as ModelsBridge

function page() {
  return mount(ModelsPage,{ attachTo: document.body, global: { plugins: [createDesktopI18n('zh-CN')] } })
}
const refreshBtn = '[data-testid="catalog-refresh"]'
const input = '[data-testid="catalog-address"]'

describe('ModelsPage manual signed catalog refresh', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    setActivePinia(createPinia())
    setModelsBridge(bridge)
  })

  it('uses the registered ModelService bindings; refresh accepts no caller-supplied URL or key', async () => {
    const win = window as unknown as { _wails?: object }
    win._wails = {}
    const api = 'github.com/ipadroid/voxkite/apps/desktop/services.ModelService.'
    try {
      vi.mocked(Call.ByName).mockResolvedValue(original)
      await wailsModelsBridge.getCatalogSource!()
      await wailsModelsBridge.saveCatalogSource!(url)
      await wailsModelsBridge.refreshCatalog!()
      expect(vi.mocked(Call.ByName).mock.calls).toEqual([
        [api + 'GetCatalogSource'], [api + 'SaveCatalogSource', url], [api + 'RefreshCatalog']
      ])
    } finally {
      delete win._wails
    }
  })

  it('saves only on confirmation, can revert to default, makes no network call when navigating or saving', async () => {
    const w = page()
    await flushPromises()
    expect(w.find(refreshBtn).exists()).toBe(true)
    expect(refresh).not.toHaveBeenCalled()
    await w.get('[data-testid="catalog-config"]').trigger('click')
    expect((w.get(input).element as HTMLInputElement).value).toBe(url)
    await w.get(input).setValue('https://mirror.example.com/list.json')
    expect(w.get(refreshBtn).attributes('disabled')).toBeDefined()
    expect(save).not.toHaveBeenCalled()
    await w.get('[data-testid="catalog-save"]').trigger('click')
    await flushPromises()
    expect(save).toHaveBeenCalledWith('https://mirror.example.com/list.json')
    await w.get('[data-testid="catalog-reset"]').trigger('click')
    await flushPromises()
    expect(save).toHaveBeenLastCalledWith('')
    expect((w.get(input).element as HTMLInputElement).value).toBe(url)
    await w.get('[data-testid="refresh-models-btn"]').trigger('click')
    await flushPromises()
    expect(refresh).not.toHaveBeenCalled()
    w.unmount()
  })

  it('differentiates no additions from staged changes and validation failures; never installs', async () => {
    const w = page()
    await flushPromises()
    await w.get(refreshBtn).trigger('click')
    await flushPromises()
    expect(w.text()).toContain('已是最新')
    expect(w.text()).not.toContain('重启 Voxkite')
    refresh.mockResolvedValueOnce({ ...original, added: 2, pending: 2 })
    await w.get(refreshBtn).trigger('click')
    await flushPromises()
    expect(w.text()).toContain('新增 2')
    expect(w.text()).toContain('重启 Voxkite')
    refresh.mockRejectedValueOnce(new Error('CATALOG_INVALID: not verified'))
    await w.get(refreshBtn).trigger('click')
    await flushPromises()
    expect(w.get('[data-testid="catalog-error"]').text()).toContain('校验')
    expect(w.text()).toContain('重启 Voxkite')
    expect(bridge.installModel).not.toHaveBeenCalled()
    expect(bridge.listCatalog).toHaveBeenCalledTimes(1)
    w.unmount()
  })

  it('preserves invalid draft for correction and calls out a retained background service', async () => {
    source.mockResolvedValueOnce({ ...original, active: 2, restartService: true })
    const w = page()
    await flushPromises()
    expect(w.text()).toContain('重启本地服务')
    await w.get('[data-testid="catalog-config"]').trigger('click')
    await w.get(input).setValue('http://example.com/list.json')
    save.mockRejectedValueOnce(new Error('CATALOG_URL: invalid'))
    await w.get('[data-testid="catalog-save"]').trigger('click')
    await flushPromises()
    expect(w.get('[data-testid="catalog-error"]').text()).toContain('HTTPS')
    expect((w.get(input).element as HTMLInputElement).value).toBe('http://example.com/list.json')
    expect(refresh).not.toHaveBeenCalled()
    w.unmount()
  })
  it('reloads local source on runtime epoch without overwriting an unsaved draft', async () => {
    const w = page()
    await flushPromises()
    await w.get('[data-testid="catalog-config"]').trigger('click')
    await w.get(input).setValue('https://draft.example.com/list.json')
    source.mockResolvedValueOnce({ ...original, active: 1 })
    useRuntimeStore().snapshot.epoch++
    await flushPromises()
    expect((w.get(input).element as HTMLInputElement).value).toBe('https://draft.example.com/list.json')
    expect(refresh).not.toHaveBeenCalled()
    w.unmount()
  })
})
