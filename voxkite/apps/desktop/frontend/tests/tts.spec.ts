import { localDictation } from '@/localDictation'
import { usePreferenceStore } from '@/stores/preferences'
import { useSynthesisStore } from '@/stores/synthesis'
import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import TtsPage from '@/pages/TtsPage.vue'
import { createDesktopI18n } from '@/locales'
import { setRuntimeBridge, type RuntimeBridge } from '@/services/runtime'
import { setSynthesisBridge, type SynthesisBridge } from '@/services/synthesis'
import { createEmptySnapshot, useRuntimeStore } from '@/stores/runtime'
import type { TTSProgressEvent, TTSVoicesResult } from '@/types/synthesis'

function createMockRuntimeBridge(ttsAvailable: boolean): RuntimeBridge {
  const snap = createEmptySnapshot()
  snap.connState = 'connected'
  snap.capabilities.tts = {
    task: 'tts',
    status: ttsAvailable ? 'available' : 'missing',
    modelId: ttsAvailable ? 'kokoro-int8-multi-lang-v1_1' : undefined
  }
  return {
    connect: vi.fn(async () => snap),
    connectOrStart: vi.fn(async () => snap),
    snapshot: vi.fn(async () => snap),
    capabilities: vi.fn(async () => snap.capabilities),
    startManaged: vi.fn(async () => snap),
    stopManaged: vi.fn(async () => snap),
    forceStopManaged: vi.fn(async () => snap),
    restartManaged: vi.fn(async () => snap),
    releaseIdleModels: vi.fn(async () => ({ released: [] })),
    getKeepModelsResident: vi.fn(async () => false),
    setKeepModelsResident: vi.fn(async (keep: boolean) => ({ ...snap, keepModelsResident: keep })),
    onEvent: () => () => {}
  }
}

function createTestRouter() {
  return createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/tts', component: TtsPage },
      { path: '/models', component: { template: '<div>Models</div>' } }
    ]
  })
}

const installedVoicesFixture: TTSVoicesResult = {
  installed: true,
  models: [
    {
      id: 'kokoro-int8-multi-lang-v1_1',
      version: '1.1',
      state: 'loaded',
      sampleRate: 24000,
      minSpeed: 0.5,
      maxSpeed: 2.0,
      defaultSpeed: 1.0,
      voiceCount: 3,
      languages: ['zh', 'en-us']
    }
  ],
  voices: [
    {
      id: 'zf_001',
      modelId: 'kokoro-int8-multi-lang-v1_1',
      name: 'zf_001 (中文 · 女声)',
      language: 'zh',
      gender: 'female',
      sampleRate: 24000
    },
    {
      id: 'zm_009',
      modelId: 'kokoro-int8-multi-lang-v1_1',
      name: 'zm_009 (中文 · 男声)',
      language: 'zh',
      gender: 'male',
      sampleRate: 24000
    },
    {
      id: 'af_maple',
      modelId: 'kokoro-int8-multi-lang-v1_1',
      name: 'Maple (美式英语 · 女声)',
      language: 'en-us',
      gender: 'female',
      sampleRate: 24000
    }
  ]
}

describe('TtsPage (UI03) & AudioPlayer', () => {
  let progressHandler: ((ev: TTSProgressEvent) => void) | null = null

  beforeEach(() => {
    setActivePinia(createPinia())
    progressHandler = null
    localStorage.clear()
  })

  function mountTtsPage(
    bridgeOverrides?: Partial<SynthesisBridge>,
    ttsAvailable = true,
    locale = 'zh-CN'
  ) {
    let taskSeq = 0
    const bridge: SynthesisBridge = {
      listVoices: vi.fn(async () => installedVoicesFixture),
      listOutputDevices: vi.fn(async () => [
        { id: 'dev-1', name: 'MacBook Pro Speakers', isDefault: true }
      ]),
      selectOutputDevice: vi.fn(async () => {}),
      synthesizeAndPlay: vi.fn(async () => ({ taskId: `tts-task-${++taskSeq}` })),
      cancelSynthesis: vi.fn(async () => {}),
      stopPlayback: vi.fn(async () => {}),
      exportWAV: vi.fn(async () => ({
        taskId: 'export-1',
        outputPath: '/tmp/out.wav',
        bytesWritten: 96044,
        sampleRate: 24000,
        channels: 1,
        durationMs: 2000
      })),
      pickExportWavPath: vi.fn(async () => '/tmp/out.wav'),
      onProgress: vi.fn((cb) => {
        progressHandler = cb
        return () => {
          progressHandler = null
        }
      }),
      ...bridgeOverrides
    }

    setRuntimeBridge(createMockRuntimeBridge(ttsAvailable))
    setSynthesisBridge(bridge)

    const runtimeStore = useRuntimeStore()
    runtimeStore.snapshot.connState = 'connected'
    runtimeStore.snapshot.capabilities.tts = {
      task: 'tts',
      status: ttsAvailable ? 'available' : 'missing'
    }

    const router = createTestRouter()
    void router.push('/tts')

    const wrapper = mount(TtsPage, {
      attachTo: document.body,
      global: {
        plugins: [createDesktopI18n(locale), router]
      }
    })
    return { wrapper, bridge, router }
  }

  it('inserts local dictation at the caret and updates Vue and the UTF-8 counter once', async () => {
    const { wrapper } = mountTtsPage()
    await flushPromises()
    const field = wrapper.get('textarea')
    const el = field.element as HTMLTextAreaElement
    await field.setValue('Parakeet V3')
    el.focus()
    el.setSelectionRange(8, 8)
    expect(localDictation('start', 'one')).toBe(1)
    expect(await localDictation('insert', 'one', '你好')).toBe(1)
    expect(el.value).toBe('Parakeet你好 V3')
    expect(useSynthesisStore().text).toBe(el.value)
    expect(wrapper.get('[data-testid="tts-byte-counter"]').text()).toContain('17 /')
    expect(await localDictation('insert', 'one', '你好')).toBe(0)
    expect(localDictation('start', 'two')).toBe(1)
    el.blur()
    el.focus()
    expect(await localDictation('insert', 'two', 'oops')).toBe(0)
    expect(localDictation('start', 'three')).toBe(1)
    el.setSelectionRange(1,2)
    expect(await localDictation('insert', 'three', 'oops')).toBe(0)
    expect(el.value).toBe('Parakeet你好 V3')
    wrapper.unmount()
  })

  it('uses the saved FP32 default and locks the selected model while generating', async () => {
    const id = 'kokoro-multi-lang-v1_1'
    usePreferenceStore().preferences.audio.ttsModel = id
    const { wrapper, bridge } = mountTtsPage({
      listVoices: async () => ({
        installed: true,
        models: [...installedVoicesFixture.models, { ...installedVoicesFixture.models[0], id }],
        voices: [...installedVoicesFixture.voices, ...installedVoicesFixture.voices.map(v => ({ ...v, modelId: id }))]
      })
    })
    await flushPromises()
    const select = wrapper.get('[data-testid="tts-model-select"]')
    expect((select.element as HTMLSelectElement).value).toBe(id)
    await wrapper.get('textarea').setValue('Hello')
    await wrapper.get('[data-testid="tts-synthesize-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.synthesizeAndPlay).toHaveBeenCalledWith(expect.objectContaining({ model: id }))
    expect(select.attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  function emitProgress(partial: Partial<TTSProgressEvent>) {
    progressHandler?.({
      taskId: 'tts-task-1',
      synthState: 'synthesizing',
      playState: 'playing',
      chunkIndex: 1,
      totalChunks: 1,
      playedBytes: 24000,
      totalBytes: 48000,
      sampleRate: 24000,
      durationMs: 1000,
      ...partial
    })
  }

  it('合成失败不显示满进度，明确说明文本错误，重试清除提示', async () => {
    const { wrapper } = mountTtsPage()
    await flushPromises()
    const store = useSynthesisStore()
    store.text = 'Parakeet V3 is recommended for English and European languages. It’s generally very fast on all machines, and very accurate.'
    await store.synthesizeAndPlay()
    emitProgress({ synthState: 'error', playState: 'idle', playedBytes: 0, totalBytes: 0,
      error: { code: 'INVALID_ARGUMENT', message: 'the request is invalid', retryable: false } })
    await flushPromises()
    expect(store.progressPercent).toBe(0)
    expect(wrapper.get('[data-testid="tts-error-banner"]').text()).toContain('无法朗读')
    await store.synthesizeAndPlay()
    expect(store.error).toBeNull()
  })

  it('离开页面仍接收正文终态，销毁 store 后解除监听', async () => {
    const { wrapper } = mountTtsPage()
    await flushPromises()
    const store = useSynthesisStore()
    store.text = '跨页任务'
    await store.synthesizeAndPlay()
    wrapper.unmount()
    emitProgress({ synthState: 'completed', playState: 'idle' })
    expect(store.canExport).toBe(true)
    store.$dispose()
    expect(progressHandler).toBeNull()
  })

  it('启动时只应用后端确认的任务事件，忽略其他来源的终态', async () => {
    mountTtsPage({
      synthesizeAndPlay: async () => {
        emitProgress({ taskId: 'mine', synthState: 'completed', playState: 'idle' })
        emitProgress({ taskId: 'selection', synthState: 'error', playState: 'error' })
        return { taskId: 'mine' }
      }
    })
    await flushPromises()
    const store = useSynthesisStore()
    store.text = '我的正文'
    await store.synthesizeAndPlay()
    expect(store.currentTaskId).toBe('mine')
    expect(store.canExport).toBe(true)
  })

  it('选择保存位置时修改了正文则不导出旧版本', async () => {
    const { bridge } = mountTtsPage({
      pickExportWavPath: async () => {
        useSynthesisStore().text = '修订稿'
        return '/tmp/stale.wav'
      }
    })
    await flushPromises()
    const store = useSynthesisStore()
    store.text = '初稿'
    await store.synthesizeAndPlay()
    emitProgress({ synthState: 'completed', playState: 'idle' })
    await store.exportWAV()
    expect(bridge.exportWAV).not.toHaveBeenCalled()
    expect(store.exporting).toBe(false)
  })

  it('uses the new output selection after changing devices in settings', async () => {
    const { bridge } = mountTtsPage()
    await flushPromises()
    const store = useSynthesisStore()
    await store.selectOutputDevice('dev-1')
    await usePreferenceStore().applyDeviceSelections('', 'dev-2')
    expect(store.selectedDeviceId).toBe('dev-2')
    store.text = 'output selection'
    await store.synthesizeAndPlay()
    expect(bridge.synthesizeAndPlay).toHaveBeenCalledWith(expect.objectContaining({ deviceId: 'dev-2' }))
    await store.stopPlayback()
  })

  it('停止请求失败后仍可收到原任务的完成事件', async () => {
    mountTtsPage({ stopPlayback: async () => { throw new Error('无法停止') } })
    await flushPromises()
    const store = useSynthesisStore()
    store.text = '停止失败'
    await store.synthesizeAndPlay()
    emitProgress({ playState: 'playing' })
    await store.stopPlayback()
    expect(store.error?.message).toBe('无法停止')
    emitProgress({ synthState: 'completed', playState: 'idle' })
    expect(store.canExport).toBe(true)
  })

  it('shows missing TTS model guide and disables actions when uninstalled', async () => {
    const { wrapper } = mountTtsPage(
      {
        listVoices: vi.fn(async () => ({
          installed: false,
          models: [],
          voices: [],
          reason: '未安装本地 TTS 模型'
        }))
      },
      false
    )
    await flushPromises()

    expect(wrapper.find('[data-testid="tts-missing-model-banner"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="go-models-btn"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="tts-synthesize-btn"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="tts-disabled-reason"]').text()).toContain(
      '安装朗读模型后即可使用'
    )
    // 未生成完整音频：播放器不提供生成/假重播入口，也不显示导出。
    expect(wrapper.find('[data-testid="player-play-btn"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="player-export-btn"]').exists()).toBe(false)
  })

  it('音色可读显示名、ID 可搜、当前置顶、最近保留且不重复显示采样率', async () => {
    const { wrapper } = mountTtsPage()
    await flushPromises()

    const zfItem = wrapper.find('[data-testid="voice-item-zf_001"]')
    expect(zfItem.text()).toContain('中文女声 01')
    expect(zfItem.text()).toContain('zf_001')
    expect(wrapper.find('[data-testid="voice-item-af_maple"]').text()).toContain('Maple')
    expect(wrapper.find('[data-testid="voice-item-af_maple"]').text()).toContain('af_maple')
    expect(wrapper.find('[data-testid="tts-voice-list"]').text()).not.toContain('24000')

    const voiceOrder = () =>
      wrapper
        .findAll('[data-testid^="voice-item-"]')
        .map((item) => item.attributes('data-testid'))
    expect(voiceOrder()[0]).toBe('voice-item-zf_001')

    await wrapper
      .find('[data-testid="voice-item-zm_009"] input[type="radio"]')
      .setValue(true)
    await flushPromises()
    expect(voiceOrder()[0]).toBe('voice-item-zm_009')
    expect(wrapper.find('[data-testid="voice-item-zm_009"]').text()).toContain('当前音色')

    await wrapper
      .find('[data-testid="voice-item-af_maple"] input[type="radio"]')
      .setValue(true)
    await flushPromises()
    expect(voiceOrder()[0]).toBe('voice-item-af_maple')
    expect(voiceOrder()[1]).toBe('voice-item-zm_009')
    expect(wrapper.find('[data-testid="voice-item-zm_009"]').text()).toContain('最近使用')

    // 最近使用只持久化无敏感的音色 ID，不保存正文或音频。
    const recentRaw = localStorage.getItem('voxkite.tts.recentVoiceIds.v1')
    expect(recentRaw).toBeTruthy()
    const recent = JSON.parse(recentRaw!) as unknown[]
    expect(recent).toEqual(['af_maple', 'zm_009'])
    expect(recent.every((id) => typeof id === 'string')).toBe(true)

    await wrapper.find('[data-testid="tts-voice-filter"]').setValue('zm_009')
    expect(wrapper.find('[data-testid="voice-item-zm_009"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="voice-item-zf_001"]').exists()).toBe(false)

    await wrapper.find('[data-testid="tts-voice-filter"]').setValue('中文男声 09')
    expect(wrapper.find('[data-testid="voice-item-zm_009"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="voice-item-af_maple"]').exists()).toBe(false)

    await wrapper.find('[data-testid="tts-voice-filter"]').setValue('')
    await wrapper.find('[data-testid="tts-lang-select"]').setValue('en-us')
    expect(wrapper.find('[data-testid="voice-item-zf_001"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="voice-item-af_maple"]').exists()).toBe(true)
  })

  it('试听独立于正文任务，并发不抢播，取消后迟到事件不复活', async () => {
    const { wrapper, bridge } = mountTtsPage()
    await flushPromises()

    await wrapper.find('[data-testid="tts-text-input"]').setValue('正文不能被试听覆盖')

    await wrapper.find('[data-testid="preview-voice-af_maple"]').trigger('click')
    await flushPromises()
    expect(bridge.synthesizeAndPlay).toHaveBeenCalledWith(
      expect.objectContaining({
        text: 'Hello, this is a local voice preview.',
        voice: 'af_maple',
        model: 'kokoro-int8-multi-lang-v1_1',
        speed: 1
      })
    )
    expect((wrapper.find('[data-testid="tts-text-input"]').element as HTMLTextAreaElement).value).toBe(
      '正文不能被试听覆盖'
    )
    expect(
      (
        wrapper.find('[data-testid="voice-item-zf_001"] input[type="radio"]')
          .element as HTMLInputElement
      ).checked
    ).toBe(true)
    expect(wrapper.find('[data-testid="synth-state-badge"]').text()).toContain('待命')

    emitProgress({ taskId: 'tts-task-1', synthState: 'synthesizing', playState: 'playing' })
    await flushPromises()
    expect(wrapper.find('[data-testid="synth-state-badge"]').text()).toContain('待命')
    expect(wrapper.find('[data-testid="tts-preview-status"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="tts-preview-status"]').text()).toContain('Maple')
    // 试听进行时正文生成被禁用，另一路试听不能抢播。
    expect(wrapper.find('[data-testid="tts-synthesize-btn"]').attributes('disabled')).toBeDefined()
    await wrapper.find('[data-testid="preview-voice-zm_009"]').trigger('click')
    expect(bridge.synthesizeAndPlay).toHaveBeenCalledTimes(1)

    await wrapper.find('[data-testid="tts-preview-stop-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.stopPlayback).toHaveBeenCalledExactlyOnceWith('tts-task-1')
    expect(wrapper.find('[data-testid="tts-preview-status"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="synth-state-badge"]').text()).toContain('待命')

    // 正文生成进行时试听被禁用。
    await wrapper.find('[data-testid="tts-synthesize-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.synthesizeAndPlay).toHaveBeenCalledTimes(2)
    emitProgress({ taskId: 'tts-task-2', synthState: 'synthesizing', playState: 'playing' })
    await flushPromises()
    expect(wrapper.find('[data-testid="synth-state-badge"]').text()).toContain('合成中')
    expect(wrapper.find('[data-testid="preview-voice-zm_009"]').attributes('disabled')).toBeDefined()
    await wrapper.find('[data-testid="preview-voice-zm_009"]').trigger('click')
    expect(bridge.synthesizeAndPlay).toHaveBeenCalledTimes(2)

    await wrapper.find('[data-testid="player-cancel-synth-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.cancelSynthesis).toHaveBeenCalledWith('tts-task-2')
    expect(wrapper.find('[data-testid="synth-state-badge"]').text()).toContain('已取消')
    expect(wrapper.find('[data-testid="play-state-badge"]').text()).toContain('已停止')

    emitProgress({ taskId: 'tts-task-2', synthState: 'synthesizing', playState: 'playing' })
    await flushPromises()
    expect(wrapper.find('[data-testid="synth-state-badge"]').text()).toContain('已取消')
    expect(wrapper.find('[data-testid="play-state-badge"]').text()).toContain('已停止')

    await wrapper.find('[data-testid="tts-synthesize-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.synthesizeAndPlay).toHaveBeenCalledTimes(3)
    emitProgress({ taskId: 'tts-task-2', synthState: 'completed', playState: 'idle' })
    await flushPromises()
    expect(wrapper.find('[data-testid="synth-state-badge"]').text()).toContain('合成中')

    emitProgress({ taskId: 'tts-task-3', synthState: 'completed', playState: 'idle' })
    await flushPromises()
    expect(wrapper.find('[data-testid="synth-state-badge"]').text()).toContain('合成完成')
  })

  it('只有一个生成入口、重复点击只发一次，参数变更标记上一版且导出指向本次生成', async () => {
    const { wrapper, bridge } = mountTtsPage()
    await flushPromises()

    await wrapper.find('[data-testid="tts-text-input"]').setValue('   ')
    expect(wrapper.find('[data-testid="tts-synthesize-btn"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="tts-disabled-reason"]').text()).toContain(
      '先输入要朗读的文字。'
    )

    await wrapper.find('[data-testid="tts-text-input"]').setValue('第一版正文。')
    expect(
      wrapper.findAll('[data-testid="tts-synthesize-btn"], [data-testid="player-play-btn"]')
    ).toHaveLength(1)
    expect(wrapper.find('[data-testid="player-play-btn"]').exists()).toBe(false)

    const synthesizeBtn = wrapper.find('[data-testid="tts-synthesize-btn"]')
    await synthesizeBtn.trigger('click')
    await synthesizeBtn.trigger('click')
    await flushPromises()
    expect(bridge.synthesizeAndPlay).toHaveBeenCalledTimes(1)
    expect(bridge.synthesizeAndPlay).toHaveBeenCalledWith(
      expect.objectContaining({ text: '第一版正文。', voice: 'zf_001', speed: 1 })
    )
    expect(wrapper.find('[data-testid="player-export-btn"]').exists()).toBe(false)

    emitProgress({ taskId: 'tts-task-1', synthState: 'synthesizing', playState: 'playing' })
    await flushPromises()
    expect(wrapper.find('[data-testid="player-export-btn"]').exists()).toBe(false)

    emitProgress({ taskId: 'tts-task-1', synthState: 'completed', playState: 'playing' })
    await flushPromises()
    expect(wrapper.find('[data-testid="player-play-btn"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="player-no-replay-hint"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="player-export-btn"]').attributes('disabled')).toBeDefined()

    emitProgress({ taskId: 'tts-task-1', synthState: 'completed', playState: 'idle' })
    await flushPromises()
    expect(wrapper.find('[data-testid="tts-synthesize-btn"]').text()).toContain('重新生成并播放')
    expect(wrapper.find('[data-testid="player-export-btn"]').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-testid="player-export-btn"]').text()).toContain('导出 WAV')

    await wrapper.find('[data-testid="player-export-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.exportWAV).toHaveBeenCalledWith(
      expect.objectContaining({ text: '第一版正文。', voice: 'zf_001', speed: 1 }),
      '/tmp/out.wav'
    )
    expect(wrapper.find('[data-testid="export-success-banner"]').text()).toContain('/tmp/out.wav')

    await wrapper.find('[data-testid="tts-text-input"]').setValue('第二版正文。')
    await flushPromises()
    expect(wrapper.find('[data-testid="player-stale-banner"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="player-stale-banner"]').text()).toContain('上一版')
    expect(wrapper.find('[data-testid="player-export-btn"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="export-success-banner"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="tts-synthesize-btn"]').text()).toContain('重新生成并播放')

    await wrapper.find('[data-testid="tts-synthesize-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.synthesizeAndPlay).toHaveBeenCalledTimes(2)
    expect(bridge.synthesizeAndPlay).toHaveBeenLastCalledWith(
      expect.objectContaining({ text: '第二版正文。', voice: 'zf_001', speed: 1 })
    )
  })

  it('handles synthesize & play, speed control, stop, and WAV export with error recovery', async () => {
    const exportWAV = vi
      .fn()
      .mockRejectedValueOnce({
        code: 'UNAVAILABLE',
        message: '合成服务暂时不可用',
        retryable: true
      })
      .mockResolvedValueOnce({
        taskId: 'export-2',
        outputPath: '/tmp/out.wav',
        bytesWritten: 48044,
        sampleRate: 24000,
        channels: 1,
        durationMs: 1000
      })

    const { wrapper, bridge } = mountTtsPage({ exportWAV })
    await flushPromises()

    await wrapper.find('[data-testid="tts-text-input"]').setValue('测试语音合成与导出。')
    await wrapper.find('[data-testid="tts-speed-range"]').setValue('1.3')
    expect(wrapper.find('[data-testid="tts-speed-value"]').text()).toBe('1.3×')

    await wrapper.find('[data-testid="tts-synthesize-btn"]').trigger('click')
    expect(bridge.synthesizeAndPlay).toHaveBeenCalledWith(
      expect.objectContaining({
        text: '测试语音合成与导出。',
        speed: 1.3
      })
    )

    emitProgress({ taskId: 'tts-task-1', synthState: 'completed', playState: 'playing' })
    await flushPromises()

    await wrapper.find('[data-testid="player-stop-btn"]').trigger('click')
    await flushPromises()
    expect(bridge.stopPlayback).toHaveBeenCalledExactlyOnceWith('tts-task-1')
    expect(wrapper.find('[data-testid="play-state-badge"]').text()).toContain('已停止')
    expect(wrapper.find('[data-testid="synth-state-badge"]').text()).toContain('合成完成')

    emitProgress({ taskId: 'tts-task-1', synthState: 'completed', playState: 'playing' })
    await flushPromises()
    expect(wrapper.find('[data-testid="play-state-badge"]').text()).toContain('已停止')

    await wrapper.find('[data-testid="player-export-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="tts-error-banner"]').text()).toContain('合成服务暂时不可用')
    expect(wrapper.find('[data-testid="tts-retry-btn"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="export-success-banner"]').exists()).toBe(false)

    await wrapper.find('[data-testid="player-export-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="export-success-banner"]').text()).toContain('/tmp/out.wav')

    // 用户取消文件选择时不调用导出后端，不生成半文件或假成功。
    vi.mocked(bridge.pickExportWavPath).mockResolvedValueOnce('')
    await wrapper.find('[data-testid="player-export-btn"]').trigger('click')
    await flushPromises()
    expect(exportWAV).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="export-success-banner"]').exists()).toBe(false)
  })

  it('试听完成后正文快照、所选音色与导出仍保持不变', async () => {
    const { wrapper, bridge } = mountTtsPage()
    await flushPromises()

    await wrapper.find('[data-testid="tts-text-input"]').setValue('正文保持不变。')
    await wrapper.find('[data-testid="tts-synthesize-btn"]').trigger('click')
    emitProgress({ taskId: 'tts-task-1', synthState: 'completed', playState: 'idle' })
    await flushPromises()
    expect(wrapper.find('[data-testid="player-export-btn"]').attributes('disabled')).toBeUndefined()

    await wrapper.find('[data-testid="preview-voice-af_maple"]').trigger('click')
    await flushPromises()
    expect(bridge.synthesizeAndPlay).toHaveBeenLastCalledWith(
      expect.objectContaining({ text: 'Hello, this is a local voice preview.', voice: 'af_maple' })
    )
    expect((wrapper.find('[data-testid="tts-text-input"]').element as HTMLTextAreaElement).value).toBe(
      '正文保持不变。'
    )
    expect(
      (
        wrapper.find('[data-testid="voice-item-zf_001"] input[type="radio"]')
          .element as HTMLInputElement
      ).checked
    ).toBe(true)
    expect(wrapper.find('[data-testid="synth-state-badge"]').text()).toContain('合成完成')
    expect(wrapper.find('[data-testid="player-export-btn"]').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-testid="player-stale-banner"]').exists()).toBe(false)

    emitProgress({ taskId: 'tts-task-2', synthState: 'synthesizing', playState: 'playing' })
    await flushPromises()
    expect(wrapper.find('[data-testid="synth-state-badge"]').text()).toContain('合成完成')
    expect(wrapper.find('[data-testid="tts-preview-status"]').exists()).toBe(true)

    await wrapper.find('[data-testid="tts-preview-stop-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="synth-state-badge"]').text()).toContain('合成完成')
    expect(wrapper.find('[data-testid="player-export-btn"]').attributes('disabled')).toBeUndefined()
  })

  it('English locale explains disabled synthesis, readable voices and specific preview labels', async () => {
    const { wrapper } = mountTtsPage(undefined, true, 'en')
    await flushPromises()

    const synthesizeBtn = wrapper.find('[data-testid="tts-synthesize-btn"]')
    expect(synthesizeBtn.attributes('disabled')).toBeDefined()
    expect(synthesizeBtn.attributes('aria-describedby')).toBe('tts-disabled-reason')
    expect(wrapper.find('[data-testid="tts-disabled-reason"]').text()).toContain(
      'Enter text above before synthesizing'
    )
    expect(wrapper.find('[data-testid="voice-item-zf_001"]').text()).toContain('Chinese female 01')
    expect(
      wrapper.find('[data-testid="preview-voice-af_maple"]').attributes('aria-label')
    ).toContain('Maple')
    expect(wrapper.find('[data-testid="preview-voice-af_maple"]').attributes('aria-label')).toContain(
      'af_maple'
    )
    expect(wrapper.find('[data-testid="tts-text-input"]').attributes('aria-label')).toBeTruthy()

    await wrapper.find('[data-testid="tts-text-input"]').setValue('Hello preview.')
    await wrapper.find('[data-testid="tts-synthesize-btn"]').trigger('click')
    emitProgress({ taskId: 'tts-task-1', synthState: 'completed', playState: 'idle' })
    await flushPromises()
    expect(wrapper.find('[data-testid="tts-synthesize-btn"]').text()).toContain('Regenerate & Play')
    expect(wrapper.find('[data-testid="player-export-btn"]').text()).toContain(
      'Export WAV'
    )
  })

  it('当 TTS 模型已下载但未加载时展示提示条与立即加载按钮，且文本为空时说明按钮不可点击原因', async () => {
    const unloadedFixture: TTSVoicesResult = {
      ...installedVoicesFixture,
      models: [{ ...installedVoicesFixture.models[0], state: 'INSTALLED' }]
    }
    const { setModelsBridge } = await import('@/services/models')
    const loadModelMock = vi.fn(async () => ({ modelId: 'kokoro-int8-multi-lang-v1_1', action: 'load', state: 'READY' }))
    setModelsBridge({
      listCatalog: vi.fn(async () => []),
      getModelDetail: vi.fn(),
      getModelStatus: vi.fn(),
      installModel: vi.fn(),
      cancelInstall: vi.fn(),
      loadModel: loadModelMock,
      unloadModel: vi.fn(),
      deleteModel: vi.fn(),
      getResourceOverview: vi.fn(),
      releaseIdleModels: vi.fn(),
      getModelDirectory: vi.fn(),
      setModelDirectory: vi.fn(),
      pickModelDirectory: vi.fn(),
      getAutoLoadModels: vi.fn(async () => []),
      setAutoLoadModel: vi.fn(async () => []),
      onEvent: () => () => {}
    } as unknown as import('@/services/models').ModelsBridge)

    const { wrapper } = mountTtsPage({
      listVoices: vi.fn(async () => unloadedFixture)
    })
    await flushPromises()

    expect((wrapper.find('[data-testid="tts-synthesize-btn"]').element as HTMLButtonElement).disabled).toBe(true)
    expect(wrapper.find('[data-testid="tts-disabled-reason"]').text()).toContain('先输入要朗读的文字。')

    const banner = wrapper.find('[data-testid="tts-unloaded-model-banner"]')
    expect(banner.exists()).toBe(true)
    expect(banner.text()).toContain('kokoro-int8-multi-lang-v1_1')
    expect(banner.text()).toContain('首次朗读时会自动加载')

    await wrapper.find('[data-testid="tts-load-model-btn"]').trigger('click')
    await flushPromises()
    expect(loadModelMock).toHaveBeenCalledWith('kokoro-int8-multi-lang-v1_1')
  })
})
