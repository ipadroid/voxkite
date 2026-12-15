import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import { Call, Events } from '@wailsio/runtime'
import SettingsPage from '@/pages/SettingsPage.vue'
import SidebarNav from '@/components/SidebarNav.vue'
import { createDesktopI18n } from '@/locales'
import { routes } from '@/router'
import { useRuntimeStore } from '@/stores/runtime'
import { createDefaultPreferences } from '@/stores/preferences'
import { setPreferenceBridge, type PreferenceBridge } from '@/services/preferences'
import { setModelsBridge, type ModelsBridge } from '@/services/models'
import type { AppUpdateStatus } from '@/services/appUpdate'

vi.mock('@wailsio/runtime', () => ({ Call: { ByName: vi.fn() }, Events: { On: vi.fn() } }))

const prefix = 'github.com/ipadroid/voxkite/apps/desktop/services.AppUpdateService.'
const win = window as unknown as { _wails?: object }
const local: AppUpdateStatus = { version:'2.0.0', build:'2001', channel:'preview', arch:'amd64',
  configured:true, automatic:false, state:'idle', notify:false, canOpen:false }
const ready = { ...local, state:'available', notify:true, canOpen:true,
  release:{ version:'2.1.0',build:2002,download_bytes:31457280,notes:'改善识别。<em>仅显示文本</em>' } }
const check = '[data-testid="app-check"]'

async function setup(status: AppUpdateStatus = local) {
  const pinia = createPinia()
  setActivePinia(pinia)
  const router = createRouter({ history:createMemoryHistory(), routes })
  await router.push('/settings')
  await router.isReady()
  const global = { plugins:[pinia,router,createDesktopI18n('zh-CN')] }
  useRuntimeStore(pinia).snapshot.version='8.8.8'
  setPreferenceBridge({getPreferences:async () => createDefaultPreferences(),getPermissions:async () => ({})} as unknown as PreferenceBridge)
  setModelsBridge({listCatalog:async () => []} as unknown as ModelsBridge)
  vi.mocked(Call.ByName).mockImplementation(async (key: string, arg?: unknown) => {
    if (key===prefix+'GetUpdateStatus') return status
    if (key===prefix+'CheckForUpdates') return ready
    if (key===prefix+'SetAutomaticChecks') return {...status,automatic:arg}
    if (key===prefix+'RemindLater') return {...ready,notify:false}
    return undefined
  })
  const wrapper=mount(SettingsPage,{global})
  await flushPromises()
  return {wrapper,global}
}

describe('Settings → About desktop updates',()=>{
  beforeEach(()=>{vi.resetAllMocks();win._wails={}})
  afterEach(()=>{delete win._wails})
  it('distinguishes an unconfigured preview from a verified up-to-date result',async()=>{
    const {wrapper:w}=await setup({...local,state:'unconfigured',configured:false})
    const card=w.get('[data-testid="about-card"]')
    expect(card.text()).toContain('2.0.0')
    expect(card.text()).toContain('2001')
    expect(card.text()).not.toContain('8.8.8')
    expect(card.text()).toContain('未配置更新源')
    expect(card.text()).not.toContain('已是最新')
    expect(card.get(check).attributes('disabled')).toBeDefined()
    expect(card.get('[data-testid="app-auto"]').attributes('disabled')).toBeDefined()
    expect(Call.ByName).not.toHaveBeenCalledWith(prefix+'CheckForUpdates')
    w.unmount()
  })
  it('checks only when requested, presents signed plain text and opens only via a parameter-free action',async()=>{
    const {wrapper:w}=await setup()
    const toggle=w.get('[data-testid="app-auto"]')
    expect((toggle.element as HTMLInputElement).checked).toBe(false)
    await toggle.setValue(true)
    await flushPromises()
    expect(Call.ByName).toHaveBeenCalledWith(prefix+'SetAutomaticChecks',true)
    expect(Call.ByName).not.toHaveBeenCalledWith(prefix+'CheckForUpdates')
    await w.get(check).trigger('click')
    await flushPromises()
    expect(Call.ByName).toHaveBeenCalledWith(prefix+'CheckForUpdates')
    expect(w.text()).toContain('2.1.0')
    expect(w.text()).toContain('改善识别。<em>仅显示文本</em>')
    expect(w.find('[data-testid="app-notes"] em').exists()).toBe(false)
    expect(Call.ByName).not.toHaveBeenCalledWith(prefix+'OpenReleasePage')
    await w.get('[data-testid="app-release-page"]').trigger('click')
    await flushPromises()
    expect(Call.ByName).toHaveBeenCalledWith(prefix+'OpenReleasePage')
    await w.get('[data-testid="app-remind"]').trigger('click')
    await flushPromises()
    expect(Call.ByName).toHaveBeenCalledWith(prefix+'RemindLater')
    w.unmount()
  })
  it('updates the settings badge without a popup; errors are not shown as current',async()=>{
    const {wrapper:w,global}=await setup({...local,state:'offline'})
    const nav=mount(SidebarNav,{global})
    await flushPromises()
    expect(w.get('[data-testid="about-card"]').text()).toContain('网络')
    expect(w.text()).not.toContain('已是最新')
    for(const [name,handler] of vi.mocked(Events.On).mock.calls){
      if(name==='app.update') (handler as (e:unknown)=>void)({data:ready})
    }
    await flushPromises()
    expect(nav.find('[data-testid="update-dot"]').exists()).toBe(true)
    expect(w.find('[data-testid="app-release-page"]').exists()).toBe(true)
    expect(Call.ByName).not.toHaveBeenCalledWith(prefix+'OpenReleasePage')
    nav.unmount();w.unmount()
  })
})
