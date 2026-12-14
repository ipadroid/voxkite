import { Call, Dialogs, Events } from '@wailsio/runtime'
import type {
  BatchEnqueueRequest,
  BatchQueueSnapshot,
  SubtitleExportResult,
  SubtitleFormat,
  SubtitleFormatResult
} from '@/types/speech'

const BATCH_SERVICE_FQN = 'github.com/ipadroid/voxkite/apps/desktop/services.BatchTranscriptionService'

export interface BatchBridge {
  enqueueFiles(req: BatchEnqueueRequest): Promise<BatchQueueSnapshot>
  getQueue(): Promise<BatchQueueSnapshot>
  cancelItem(itemId: string): Promise<void>
  cancelAll(): Promise<void>
  retryItem(itemId: string): Promise<void>
  removeItem(itemId: string): Promise<void>
  clearCompleted(): Promise<BatchQueueSnapshot>
  formatItemSubtitle(itemId: string, format: SubtitleFormat): Promise<SubtitleFormatResult>
  exportItemSubtitle(itemId: string, format: SubtitleFormat, outPath: string): Promise<SubtitleExportResult>
  exportBatchSubtitles(itemIds: string[], format: SubtitleFormat, outDir: string): Promise<SubtitleExportResult[]>
  pickMediaFiles(): Promise<string[]>
  pickSubtitleSavePath(defaultFilename: string): Promise<string>
  pickExportDirectory(): Promise<string>
  onBatchUpdated(handler: (snap: BatchQueueSnapshot) => void): () => void
  /** Wails v3 本地文件拖放（Go 侧过滤 data-file-drop-target=batch-asr 后以真实路径回发）。可选以兼容旧桥接替身。 */
  onFilesDropped?(handler: (filePaths: string[]) => void): () => void
}

export const BATCH_FILES_DROPPED_EVENT = 'batch.files-dropped'

function isWailsRuntimeAvailable(): boolean {
  return typeof window !== 'undefined' && Boolean((window as Record<string, unknown>)._wails)
}

async function callBatch<T>(method: string, ...args: unknown[]): Promise<T> {
  if (!isWailsRuntimeAvailable()) {
    throw new Error('Wails runtime is not available in current environment')
  }
  return Call.ByName(`${BATCH_SERVICE_FQN}.${method}`, ...args)
}

export const wailsBatchBridge: BatchBridge = {
  enqueueFiles: (req) => callBatch<BatchQueueSnapshot>('EnqueueFiles', req),
  getQueue: () => callBatch<BatchQueueSnapshot>('GetQueue'),
  cancelItem: (itemId) => callBatch<void>('CancelItem', itemId),
  cancelAll: () => callBatch<void>('CancelAll'),
  retryItem: (itemId) => callBatch<void>('RetryItem', itemId),
  removeItem: (itemId) => callBatch<void>('RemoveItem', itemId),
  clearCompleted: () => callBatch<BatchQueueSnapshot>('ClearCompleted'),
  formatItemSubtitle: (itemId, format) =>
    callBatch<SubtitleFormatResult>('FormatItemSubtitle', itemId, format),
  exportItemSubtitle: (itemId, format, outPath) =>
    callBatch<SubtitleExportResult>('ExportItemSubtitle', itemId, format, outPath),
  exportBatchSubtitles: (itemIds, format, outDir) =>
    callBatch<SubtitleExportResult[]>('ExportBatchSubtitles', itemIds, format, outDir),
  async pickMediaFiles(): Promise<string[]> {
    if (!isWailsRuntimeAvailable()) {
      throw new Error('Wails runtime is not available')
    }
    const picked = await Dialogs.OpenFile({
      Title: '选择需要批量转写的音视频文件',
      CanChooseFiles: true,
      AllowsMultipleSelection: true,
      Filters: [
        {
          DisplayName: 'Audio & Video (*.wav, *.mp3, *.m4a, *.flac, *.ogg, *.mp4, *.mov)',
          Pattern: '*.wav;*.mp3;*.m4a;*.flac;*.ogg;*.aac;*.mp4;*.mov;*.webm'
        }
      ]
    })
    if (Array.isArray(picked)) {
      return picked.filter(Boolean)
    }
    return picked ? [picked] : []
  },
  async pickSubtitleSavePath(defaultFilename: string): Promise<string> {
    if (!isWailsRuntimeAvailable()) {
      throw new Error('Wails runtime is not available')
    }
    const target = await Dialogs.SaveFile({
      Title: '导出识别文本 / 字幕',
      Filename: defaultFilename
    })
    return target ?? ''
  },
  async pickExportDirectory(): Promise<string> {
    if (!isWailsRuntimeAvailable()) {
      throw new Error('Wails runtime is not available')
    }
    const picked = await Dialogs.OpenFile({
      Title: '选择批量导出目录',
      CanChooseDirectories: true,
      CanChooseFiles: false,
      AllowsMultipleSelection: false
    })
    return Array.isArray(picked) ? picked[0] ?? '' : picked ?? ''
  },
  onBatchUpdated(handler) {
    if (!isWailsRuntimeAvailable()) {
      return () => {}
    }
    const off = Events.On('batch.updated', (ev: { data?: BatchQueueSnapshot }) => {
      handler((ev?.data ?? ev) as BatchQueueSnapshot)
    })
    return typeof off === 'function' ? off : () => {}
  },
  onFilesDropped(handler) {
    if (!isWailsRuntimeAvailable()) {
      return () => {}
    }
    const off = Events.On(BATCH_FILES_DROPPED_EVENT, (ev: { data?: string[] } | string[]) => {
      const raw = (ev as { data?: string[] })?.data ?? (ev as string[])
      const paths = Array.isArray(raw) ? raw.filter((p) => typeof p === 'string' && p.trim().length > 0) : []
      if (paths.length > 0) handler(paths)
    })
    return typeof off === 'function' ? off : () => {}
  }
}

let activeBridge: BatchBridge = wailsBatchBridge

export function setBatchBridge(bridge: BatchBridge): void {
  activeBridge = bridge
}

export function getBatchBridge(): BatchBridge {
  return activeBridge
}
