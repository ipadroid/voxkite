import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { Call } from '@wailsio/runtime'
import ModelsPage from '@/pages/ModelsPage.vue'
import { createDesktopI18n } from '@/locales'
import { setModelsBridge, type ModelsBridge } from '@/services/models'

vi.mock('@wailsio/runtime', () => ({ Call: { ByName: vi.fn() }, Events: { On: vi.fn() } }))

const base = 'github.com/ipadroid/voxkite/apps/desktop/services.ModelService.'
const folder = '/test/cache/imports'
const item = { id:'sample', version:'v2', token:'consent-key', size:1048576, verification:'verified',
  installed:false, allowed:true, license:'Local terms', licenseUrl:'https://example.invalid/license', commercialWarning:true }
const show = (items: unknown[] = [{ ...item }]) => ({ location:folder, inbox:folder, items })
const bridge = {
  listCatalog:vi.fn(async () => []), onEvent:vi.fn(() => () => {}),
  getResourceOverview:vi.fn(async () => ({})), getModelDirectory:vi.fn(async () => ({})),
  getAutoLoadModels:vi.fn(async () => []), installModel:vi.fn()
} as unknown as ModelsBridge

function page() {
  return mount(ModelsPage,{global:{plugins:[createDesktopI18n('zh-CN')]}})
}

describe('ModelsPage local import',()=>{
  beforeEach(()=>{
    vi.resetAllMocks()
    setActivePinia(createPinia())
    setModelsBridge(bridge)
  })

  it('scans only on demand, requests consent, refreshes and never downloads',async()=>{
    const wrapper=page()
    await flushPromises()
    expect(Call.ByName).not.toHaveBeenCalled()
    vi.mocked(Call.ByName).mockResolvedValueOnce(show())
    await wrapper.get('[data-testid="import-toggle"]').trigger('click')
    await flushPromises()
    expect(Call.ByName).toHaveBeenCalledWith(base+'PreviewImports','rescan')
    expect(wrapper.text()).toContain(folder)
    expect(wrapper.text()).toContain('Local terms')
    const button=wrapper.get('[data-testid="import-install"]')
    expect(button.attributes('disabled')).toBeDefined()
    await wrapper.get('[data-testid="import-license"]').setValue(true)
    vi.mocked(Call.ByName).mockResolvedValueOnce(undefined)
    await button.trigger('click')
    await flushPromises()
    expect(Call.ByName).toHaveBeenCalledWith(base+'ImportModel','consent-key',true)
    expect(wrapper.get('[data-testid="import-panel"]').text()).toContain('已安装')
    expect(bridge.installModel).not.toHaveBeenCalled()
    expect(bridge.listCatalog).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('offers file/folder choice and rescan, does not persist old consent or offer blocked packages',async()=>{
    const wrapper=page()
    await flushPromises()
    vi.mocked(Call.ByName).mockResolvedValueOnce(show([]))
    await wrapper.get('[data-testid="import-toggle"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('未找到')
    vi.mocked(Call.ByName).mockResolvedValueOnce({...show(),location:'/test/voice.tar.bz2'})
    await wrapper.get('[data-testid="import-choose"]').trigger('click')
    await flushPromises()
    expect(Call.ByName).toHaveBeenCalledWith(base+'PreviewImports','choose')
    expect(wrapper.text()).toContain('voice.tar.bz2')
    await wrapper.get('[data-testid="import-license"]').setValue(true)
    vi.mocked(Call.ByName).mockResolvedValueOnce(show())
    await wrapper.get('[data-testid="import-rescan"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="import-install"]').attributes('disabled')).toBeDefined()
    vi.mocked(Call.ByName).mockResolvedValueOnce(show([{...item,allowed:false,verification:'unverified'}]))
    await wrapper.get('[data-testid="import-rescan"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="import-install"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('实验')
    wrapper.unmount()
  })

  it('reports changed files, leaves failed imports uninstalled and permits another scan',async()=>{
    const wrapper=page()
    await flushPromises()
    vi.mocked(Call.ByName).mockResolvedValueOnce(show())
    await wrapper.get('[data-testid="import-toggle"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="import-license"]').setValue(true)
    vi.mocked(Call.ByName).mockRejectedValueOnce(new Error('IMPORT_FAILED: 校验未通过'))
    await wrapper.get('[data-testid="import-install"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-testid="import-panel"] [role="alert"]').text()).toContain('校验')
    expect(bridge.listCatalog).toHaveBeenCalledTimes(1)
    vi.mocked(Call.ByName).mockResolvedValueOnce(show([]))
    await wrapper.get('[data-testid="import-rescan"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="import-panel"] [role="alert"]').exists()).toBe(false)
    wrapper.unmount()
  })
})
