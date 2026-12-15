export const dictationMessages = {
  'zh-CN': {
    title: '语音输入',
    subtitle: '在其他应用里按快捷键说话，文字会出现在光标处。按 Esc 可取消。',
    tabs: {
      general: '常规',
      dictionary: '个人词典',
      history: '输入历史',
      profiles: '应用配置',
      learning: '词汇学习'
    },
    options: { mode: '文字处理', hud: '悬浮窗', unknown: '待确认', refresh: '重新检查' },
    hotkeySection: {
      title: '快捷键',
      desc: '录音时按 Esc 取消。保存后，新快捷键才会生效。',
      pttLabel: '按住说话，松开输入',
      toggleLabel: '按一次开始，再按一次结束',
      showHudLabel: '录音时显示悬浮窗',
      saveBtn: '保存快捷键',
      saving: '正在保存...',
      savedTip: '已保存',
      savedInactiveTip: '快捷键已保存。开启输入监控后即可使用。',
      conflictPrefix: ''
    },
    trial: {
      title: '试说一句',
      desc: '这里只显示试说结果，不会输入到其他应用。',
      start: '开始试说',
      stop: '停止试说',
      cancel: '取消',
      retry: '再试一次',
      recording: '正在听…',
      finalizing: '正在转成文字…',
      empty: '试试说「明天下午三点开会」。',
      busy: '语音输入正在使用。结束当前输入后再试。',
      microphone: '没有麦克风权限，暂时不能录音。',
      model: '安装语音模型后即可试说。',
      failed: '没能完成试说'
    },
    modeSection: {
      title: '默认处理方式',
      desc: '智能纠错和润色会在录音结束后使用本地文本模型。按应用设置的模式优先。'
    },
    permissionSection: {
      title: '权限',
      desc: '麦克风用于录音；辅助功能与输入监控用于把文字输入到其他应用。',
      mic: '麦克风',
      accessibility: '辅助功能',
      inputMonitoring: '输入监控',
      granted: '已允许',
      denied: '未允许',
      openSettings: '前往系统设置',
      allGranted: '权限均已允许',
      expand: '展开查看',
      collapse: '收起',
      inputDevice: '当前输入设备',
      defaultDevice: '系统默认麦克风'
    },
    hudPreview: {
      title: '录音悬浮窗',
      styles: { capsule: '极简胶囊', ink: '墨黑', frost: '浅色磨砂', blue: '品牌蓝' },
      failed: '样式未保存，请重试。',
      desc: '选中即保存。预览不会打开麦克风。',
      previewBtn: '预览悬浮窗',
      startManual: '开始语音输入',
      stopManual: '停止并输入',
      cancelManual: '取消会话',
      hidePreview: '关闭预览'
    },
    hud: {
      states: {
        idle: '待机中',
        preparing: '准备麦克风…',
        recording: '正在听…',
        finalizing: '正在转成文字…',
        rewriting: '正在润色…',
        delivering: '正在输入…',
        completed: '已输入',
        failed: '没有输入到目标应用',
        cancelled: '已取消'
      },
      copyResult: '复制文字',
      copied: '已复制',
      cancelBtn: '取消 (Esc)',
      closeBtn: '关闭',
      retainedTip: '文字已保留，请手动复制：'
    }
  },
  en: {
    title: 'Dictation',
    subtitle: 'Hold a shortcut and speak; text goes to the cursor. Press Esc to cancel while recording.',
    tabs: {
      general: 'General',
      dictionary: 'Dictionary',
      history: 'History',
      profiles: 'App Profiles',
      learning: 'Vocabulary'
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
      savedInactiveTip: 'Shortcut saved. Turn on Input Monitoring to use it.',
      conflictPrefix: ''
    },
    trial: {
      title: 'Try it here',
      desc: 'The result stays here and is not sent to other apps.',
      start: 'Start test',
      stop: 'Stop test',
      cancel: 'Cancel',
      retry: 'Retry',
      recording: 'Listening…',
      finalizing: 'Finishing…',
      empty: 'Try saying “Let’s meet at three tomorrow.”',
      busy: 'Voice input is already running. Stop it before a trial.',
      microphone: 'Microphone permission is missing. Grant it, then try again.',
      model: 'The speech model is missing. Install it, then retry.',
      failed: 'Could not complete the test'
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
        preparing: 'Preparing microphone…',
        recording: 'Listening...',
        finalizing: 'Transcribing…',
        rewriting: 'Rewriting...',
        delivering: 'Inserting text…',
        completed: 'Text inserted',
        failed: 'Text not inserted',
        cancelled: 'Cancelled'
      },
      copyResult: 'Copy text',
      copied: 'Copied',
      cancelBtn: 'Cancel (Esc)',
      closeBtn: 'Close',
      retainedTip: 'Copy the saved text:'
    }
  }
} as const
