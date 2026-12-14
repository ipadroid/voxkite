export const dictationMessages = {
  'zh-CN': {
    title: '系统语音输入',
    subtitle: '按住快捷键说话，文字输入到光标处；录音时按 Esc 取消',
    tabs: {
      general: '常规设置',
      dictionary: '个人词典',
      history: '输入历史',
      profiles: '应用配置',
      learning: '词汇学习与上下文'
    },
    options: { mode: '文字处理', hud: '悬浮窗', unknown: '待确认', refresh: '重新检查' },
    hotkeySection: {
      title: '快捷键',
      desc: '录音时按 Esc 取消。录入新快捷键后点“保存快捷键”才会生效。',
      pttLabel: '按住说话，松开输入',
      toggleLabel: '按一次开始，再按一次结束',
      showHudLabel: '显示语音输入悬浮提示',
      saveBtn: '保存快捷键',
      saving: '正在保存...',
      savedTip: '已保存',
      savedInactiveTip: '已保存，但全局快捷键尚未生效（可能缺少输入监控权限）',
      conflictPrefix: ''
    },
    trial: {
      title: '页内试用',
      desc: '先按“开始试用”再说话，结果只显示在这里，不会输入到其他应用。',
      start: '开始试用',
      stop: '停止试用',
      cancel: '取消试用',
      retry: '重试',
      recording: '正在聆听…',
      finalizing: '正在整理结果…',
      empty: '试用结果会显示在这里。',
      busy: '已有语音输入正在运行，请先结束它再试用。',
      microphone: '没有麦克风权限，请先授权后再试用。',
      model: '缺少语音识别模型，请先安装后重试。',
      failed: '试用失败'
    },
    modeSection: {
      title: '文字处理模式（全局默认）',
      desc: '快速纠错在本地完成；智能模式只在你明确选择后，于识别完成后处理。'
    },
    permissionSection: {
      title: '权限',
      desc: '麦克风用于录音；辅助功能与输入监控用于把文字输入到其他应用。',
      mic: '麦克风权限',
      accessibility: '辅助功能',
      inputMonitoring: '输入监控',
      granted: '已授权',
      denied: '未授权',
      openSettings: '前往系统设置',
      allGranted: '权限已齐',
      expand: '展开查看',
      collapse: '收起',
      inputDevice: '当前输入设备',
      defaultDevice: '系统默认麦克风'
    },
    hudPreview: {
      title: '悬浮窗样式',
      styles: { capsule: '极简胶囊', ink: '墨黑浮层', frost: '浅色磨砂', blue: '品牌蓝' },
      failed: '样式未保存，请重试。',
      desc: '选择后自动保存并预览，不会开启麦克风。',
      previewBtn: '预览悬浮窗',
      startManual: '手动开始录音',
      stopManual: '停止并上屏',
      cancelManual: '取消会话',
      hidePreview: '收起预览'
    },
    hud: {
      states: {
        idle: '待机中',
        preparing: '正在准备麦克风与目标...',
        recording: '正在聆听...',
        finalizing: '正在收尾识别...',
        rewriting: '正在智能处理...',
        delivering: '正在安全上屏...',
        completed: '已安全上屏',
        failed: '投递受阻或失败',
        cancelled: '已取消本次输入'
      },
      copyResult: '复制结果',
      copied: '已复制',
      cancelBtn: '取消 (Esc)',
      closeBtn: '关闭',
      retainedTip: '为保护隐私或防止误投递，文本已保留在本地，请手动复制：'
    }
  },
  en: {
    title: 'System Dictation',
    subtitle: 'Hold a shortcut and speak; text goes to the cursor. Press Esc to cancel while recording.',
    tabs: {
      general: 'General',
      dictionary: 'Dictionary',
      history: 'History',
      profiles: 'App Profiles',
      learning: 'Learning & Context'
    },
    options: { mode: 'Text processing', hud: 'Overlay', unknown: 'Not checked', refresh: 'Check again' },
    hotkeySection: {
      title: 'Shortcuts',
      desc: 'Press Esc to cancel while recording. Press Save after recording a new shortcut.',
      pttLabel: 'Hold to talk, release to input',
      toggleLabel: 'Press once to start, again to stop',
      showHudLabel: 'Show voice input overlay',
      saveBtn: 'Save Shortcuts',
      saving: 'Saving...',
      savedTip: 'Saved',
      savedInactiveTip: 'Saved, but the global shortcut is not active yet (Input Monitoring may be missing)',
      conflictPrefix: ''
    },
    trial: {
      title: 'Try it here',
      desc: 'Press Start, then speak. The result stays on this page and is never sent to another app.',
      start: 'Start trial',
      stop: 'Stop trial',
      cancel: 'Cancel trial',
      retry: 'Retry',
      recording: 'Listening…',
      finalizing: 'Finishing…',
      empty: 'Your trial result will appear here.',
      busy: 'Voice input is already running. Stop it before a trial.',
      microphone: 'Microphone permission is missing. Grant it, then try again.',
      model: 'The speech model is missing. Install it, then retry.',
      failed: 'Trial failed'
    },
    modeSection: {
      title: 'Text mode (global default)',
      desc: 'Fast correction runs locally; smart modes run only when you select them, after recognition finishes.'
    },
    permissionSection: {
      title: 'Permissions',
      desc: 'Microphone for recording; Accessibility and Input Monitoring for typing into other apps.',
      mic: 'Microphone',
      accessibility: 'Accessibility',
      inputMonitoring: 'Input Monitoring',
      granted: 'Granted',
      denied: 'Not Granted',
      openSettings: 'Open Settings',
      allGranted: 'All permissions granted',
      expand: 'Show details',
      collapse: 'Hide',
      inputDevice: 'Current Input Device',
      defaultDevice: 'System Default Microphone'
    },
    hudPreview: {
      title: 'Overlay style',
      styles: { capsule: 'Minimal pill', ink: 'Ink', frost: 'Frost', blue: 'Voxkite blue' },
      failed: 'Style not saved. Try again.',
      desc: 'Select to save and preview without using the microphone.',
      previewBtn: 'Preview overlay',
      startManual: 'Start Manual',
      stopManual: 'Stop & Deliver',
      cancelManual: 'Cancel',
      hidePreview: 'Hide preview'
    },
    hud: {
      states: {
        idle: 'Idle',
        preparing: 'Preparing mic & target...',
        recording: 'Listening...',
        finalizing: 'Finalizing ASR...',
        rewriting: 'Rewriting...',
        delivering: 'Delivering safely...',
        completed: 'Delivered safely',
        failed: 'Delivery blocked or failed',
        cancelled: 'Cancelled'
      },
      copyResult: 'Copy Result',
      copied: 'Copied',
      cancelBtn: 'Cancel (Esc)',
      closeBtn: 'Close',
      retainedTip: 'Text retained safely for manual copy to prevent misdelivery:'
    }
  }
} as const
