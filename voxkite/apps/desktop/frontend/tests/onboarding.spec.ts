import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import OnboardingWizard from '@/components/OnboardingWizard.vue'
import { createDesktopI18n } from '@/locales'
import { setOnboardingBridge, type OnboardingBridge } from '@/services/onboarding'
import { useOnboardingStore } from '@/stores/onboarding'
import type {
  AudioDeviceInfo,
  EnvironmentReport,
  ModelProgressEvent,
  OnboardingState
} from '@/types/onboarding'

function createMockOnboardingBridge(): {
  bridge: OnboardingBridge
  emit: (eventName: string, payload: unknown) => void
} {
  let state: OnboardingState = {
    status: 'pending',
    currentStep: 0,
    acceptedLicenses: {},
    updatedAt: '2026-12-13T00:00:00Z'
  }
  const listeners = new Map<string, Array<(payload: unknown) => void>>()
  let opSeq = 0

  const report: EnvironmentReport = {
    os: 'darwin',
    arch: 'amd64',
    cpuCores: 8,
    availableDiskBytes: 64 * 1024 * 1024 * 1024,
    totalDiskBytes: 256 * 1024 * 1024 * 1024,
    recommendedProfile: 'balanced',
    daemonConnState: 'connected',
    daemonConnected: true,
    daemonHealthy: true,
    daemonReady: true,
    verifiedInstalledModels: [],
    recommendedModels: [
      {
        id: 'silero-vad',
        version: 'v4',
        provider: 'sherpa-onnx',
        task: 'vad',
        verification: 'verified',
        capabilities: ['vad:speech_detection'],
        license: 'MIT',
        commercialUse: 'allowed',
        redistribution: 'restricted',
        archiveSizeBytes: 643854,
        state: 'not_installed',
        refCount: 0,
        recommended: true,
        requiredForOnboarding: true,
        requiresLicenseConfirm: true,
        commercialWarning: false
      },
      {
        id: 'sensevoice-int8',
        version: '2024-07-17',
        provider: 'sherpa-onnx',
        task: 'asr',
        verification: 'verified',
        capabilities: ['offline'],
        license: 'FunASR Model Open Source License Agreement v1.1',
        commercialUse: 'unknown',
        redistribution: 'restricted',
        archiveSizeBytes: 163002883,
        state: 'not_installed',
        refCount: 0,
        recommended: true,
        requiredForOnboarding: true,
        requiresLicenseConfirm: true,
        commercialWarning: true
      }
    ],
    permissions: {
      microphone: {
        kind: 'microphone',
        state: 'granted',
        granted: true,
        canPrompt: false,
        description: '用于实时录音',
        settingsUrl: ''
      },
      accessibility: {
        kind: 'accessibility',
        state: 'not_determined',
        granted: false,
        canPrompt: true,
        description: '用于跨应用文本投递',
        settingsUrl: ''
      },
      inputMonitoring: {
        kind: 'input_monitoring',
        state: 'not_determined',
        granted: false,
        canPrompt: true,
        description: '用于全局热键',
        settingsUrl: ''
      },
      platform: 'darwin/amd64',
      checkedAt: '2026-12-13T00:00:00Z'
    },
    checkedAt: '2026-12-13T00:00:00Z'
  }

  const devices: AudioDeviceInfo[] = [
    { id: 'default', name: 'Built-in Microphone', isDefault: true, channels: 1 }
  ]

  const bridge: OnboardingBridge = {
    getState: vi.fn(async () => ({ ...state })),
    shouldShowWizard: vi.fn(async () => state.status === 'pending'),
    setStep: vi.fn(async (step: number) => {
      state = { ...state, currentStep: step }
      return { ...state }
    }),
    selectInputDevice: vi.fn(async (deviceID: string) => {
      state = { ...state, selectedInputDevice: deviceID }
      return { ...state }
    }),
    skip: vi.fn(async () => {
      state = { ...state, status: 'skipped' }
      return { ...state }
    }),
    complete: vi.fn(async () => {
      state = { ...state, status: 'completed', currentStep: 3 }
      return { ...state }
    }),
    reset: vi.fn(async () => {
      state = { ...state, status: 'pending', currentStep: 0 }
      return { ...state }
    }),
    detectEnvironment: vi.fn(async () => JSON.parse(JSON.stringify(report))),
    getPermissions: vi.fn(async () => JSON.parse(JSON.stringify(report.permissions))),
    openSystemPermissionSettings: vi.fn(async () => {}),
    listRecommendedModels: vi.fn(async () => report.recommendedModels),
    installModel: vi.fn(async (modelID: string, acceptedLicense: boolean) => {
      if (!acceptedLicense) {
        throw new Error('LICENSE_NOT_ACCEPTED')
      }
      opSeq += 1
      return {
        operationId: `op-${opSeq}`,
        modelId: modelID,
        stage: 'queued'
      }
    }),
    cancelInstall: vi.fn(async () => {}),
    listInputDevices: vi.fn(async () => devices),
    startMicTest: vi.fn(async (deviceID: string) => ({
      sessionId: 'mic-1',
      deviceId: deviceID,
      active: true
    })),
    stopMicTest: vi.fn(async () => {}),
    startQuickASR: vi.fn(async () => ({ taskId: 'qa-1', sessionId: 'qa-1' })),
    stopQuickASR: vi.fn(async () => ({
      sessionId: 'qa-1',
      text: '你好 Voxkite',
      durationMs: 1100,
      modelId: 'sensevoice-int8'
    })),
    cancelQuickASR: vi.fn(async () => {}),
    onEvent(eventName, handler) {
      const list = listeners.get(eventName) ?? []
      list.push(handler as (payload: unknown) => void)
      listeners.set(eventName, list)
      return () => {
        const current = listeners.get(eventName) ?? []
        listeners.set(
          eventName,
          current.filter((fn) => fn !== handler)
        )
      }
    }
  }

  return {
    bridge,
    emit(eventName: string, payload: unknown) {
      for (const fn of listeners.get(eventName) ?? []) {
        fn(payload)
      }
    }
  }
}

describe('OnboardingWizard (D02 UI09/a–d)', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
  })

  it('支持 4 步向导推进、试音与首次体验完成', async () => {
    const { bridge } = createMockOnboardingBridge()
    setOnboardingBridge(bridge)

    const store = useOnboardingStore()
    const wrapper = mount(OnboardingWizard, {
      global: { plugins: [createDesktopI18n('zh-CN')] }
    })

    await store.init()
    await flushPromises()

    expect(wrapper.find('[data-testid="onboarding-wizard"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="wizard-step-0"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('darwin / amd64')

    // 前进到 Step 2 (麦克风测试)
    await wrapper.find('[data-testid="wizard-next-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="wizard-step-1"]').exists()).toBe(true)
    await wrapper.find('[data-testid="mic-start-test-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.startMicTest).toHaveBeenCalledWith('default')

    // 前进到 Step 3 (推荐模型)
    await wrapper.find('[data-testid="wizard-next-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="wizard-step-2"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="model-card-silero-vad"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="model-card-sensevoice-int8"]').exists()).toBe(true)

    // 前进到 Step 4 (首次体验)
    await wrapper.find('[data-testid="wizard-next-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="wizard-step-3"]').exists()).toBe(true)
    await wrapper.find('[data-testid="quick-asr-start-btn"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="quick-asr-stop-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="quick-asr-result"]').text()).toContain('你好 Voxkite')

    // 点击完成关闭向导
    await wrapper.find('[data-testid="wizard-next-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.complete).toHaveBeenCalledTimes(1)
    expect(store.wizardOpen).toBe(false)
  })

  it('取消与安装完成同时发生时保留服务端确认的结果', async () => {
    const { bridge } = createMockOnboardingBridge()
    setOnboardingBridge(bridge)
    const store = useOnboardingStore()
    store.toggleLicenseAccepted('silero-vad', true)
    await store.installModel('silero-vad')
    const pending = store.modelProgressMap['silero-vad']
    vi.mocked(bridge.cancelInstall).mockImplementationOnce(async () => {
      store.handleModelProgress({ ...pending, stage: 'completed' })
    })
    await store.cancelInstall('silero-vad')
    expect(store.modelProgressMap['silero-vad'].stage).toBe('completed')
  })

  it('严格执行许可确认门禁并支持下载失败重试与取消', async () => {
    const { bridge, emit } = createMockOnboardingBridge()
    setOnboardingBridge(bridge)

    const store = useOnboardingStore()
    const wrapper = mount(OnboardingWizard, {
      global: { plugins: [createDesktopI18n('zh-CN')] }
    })

    await store.init()
    await store.goToStep(2)
    await flushPromises()

    // 1. 未勾选许可时点击下载被阻止
    await wrapper.find('[data-testid="install-btn-sensevoice-int8"]').trigger('click')
    await flushPromises()
    expect(bridge.installModel).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="model-error-sensevoice-int8"]').exists()).toBe(true)

    // 2. 勾选许可后发起下载，展示不定进度条
    await wrapper.find('[data-testid="license-checkbox-sensevoice-int8"]').setValue(true)
    await wrapper.find('[data-testid="install-btn-sensevoice-int8"]').trigger('click')
    await flushPromises()
    expect(bridge.installModel).toHaveBeenCalledWith('sensevoice-int8', true)
    expect(wrapper.find('[data-testid="progress-box-sensevoice-int8"]').exists()).toBe(true)

    // 3. 模拟哈希失败事件 -> 显示错误并允许重试
    const failedEv: ModelProgressEvent = {
      operationId: 'op-1',
      modelId: 'sensevoice-int8',
      stage: 'failed',
      bytesDone: 0,
      bytesTotal: -1,
      error: {
        code: 'CHECKSUM_MISMATCH',
        message: '模型文件哈希校验未通过，已阻止激活',
        retryable: true
      },
      updatedAt: '2026-12-13T00:01:00Z'
    }
    emit('model.progress', failedEv)
    await flushPromises()
    expect(wrapper.find('[data-testid="model-error-sensevoice-int8"]').text()).toContain('哈希校验未通过')

    // 4. 重试下载并推送完成事件
    await wrapper.find('[data-testid="install-btn-sensevoice-int8"]').trigger('click')
    await flushPromises()
    expect(bridge.installModel).toHaveBeenCalledTimes(2)

    emit('model.progress', {
      operationId: 'op-2',
      modelId: 'sensevoice-int8',
      stage: 'completed',
      bytesDone: 0,
      bytesTotal: -1,
      updatedAt: '2026-12-13T00:02:00Z'
    } satisfies ModelProgressEvent)
    await flushPromises()
    expect(wrapper.find('[data-testid="model-installed-sensevoice-int8"]').exists()).toBe(true)
  })

  it('支持跳过向导、Esc 关闭与重新进入恢复', async () => {
    const { bridge } = createMockOnboardingBridge()
    setOnboardingBridge(bridge)

    const store = useOnboardingStore()
    const wrapper = mount(OnboardingWizard, {
      global: { plugins: [createDesktopI18n('zh-CN')] }
    })

    await store.init()
    await flushPromises()
    expect(store.wizardOpen).toBe(true)

    // 跳过向导
    await wrapper.find('[data-testid="wizard-skip-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.skip).toHaveBeenCalledTimes(1)
    expect(store.wizardOpen).toBe(false)

    // 重新进入向导
    await store.reopenWizard()
    await flushPromises()
    expect(bridge.reset).toHaveBeenCalledTimes(1)
    expect(store.wizardOpen).toBe(true)

    // Esc 关闭
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }))
    await flushPromises()
    expect(store.wizardOpen).toBe(false)
  })

  it('D01 向导打开后焦点进入弹窗、Tab 循环在弹窗内、Esc 返回触发点', async () => {
    const { bridge } = createMockOnboardingBridge()
    // 保持 pending 时 init 才自动打开；先挂载再初始化以便记录触发点
    setOnboardingBridge(bridge)
    const store = useOnboardingStore()
    const host = document.createElement('div')
    document.body.appendChild(host)
    const trigger = document.createElement('button')
    trigger.textContent = '打开向导'
    host.appendChild(trigger)
    trigger.focus()

    const wrapper = mount(OnboardingWizard, {
      attachTo: host,
      global: { plugins: [createDesktopI18n('zh-CN')] }
    })
    await store.init()
    await flushPromises()
    expect(store.wizardOpen).toBe(true)
    const dialog = wrapper.get('[role="dialog"]')
    expect(dialog.element.contains(document.activeElement)).toBe(true)

    // Tab 在最后一个焦点元素时应绕回第一个，而不是逸出到触发按钮
    const focusables = dialog.findAll('button:not([disabled])')
    const last = focusables[focusables.length - 1]
    ;(last.element as HTMLElement).focus()
    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Tab', bubbles: true }))
    await flushPromises()
    expect(dialog.element.contains(document.activeElement)).toBe(true)
    expect(document.activeElement).not.toBe(trigger)

    window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(store.wizardOpen).toBe(false)
    expect(document.activeElement).toBe(trigger)
    wrapper.unmount()
    host.remove()
  })
})
