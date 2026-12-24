export const landing = {
  zh: {
    label: 'MAC 桌面 · 本地语音',
    title: `说出来，
在本机转文字。`,
    subtitle: '在当前应用里听写、批量转写音视频、查看实时字幕，或者把文字读出来。安装模型后，本地推理无需上传内容。',
    guide: '打开用户手册', setup: '安装与验证', shot: 'VoxKite 2.0 桌面首页，中文界面',
    section: '四条语音工作流',
    cards: [
      { title: '系统听写', detail: '用快捷键录音，让文字落到经确认的输入目标。', slug: 'dictation' },
      { title: '文件转写与实时字幕', detail: '把音视频变成文本；有时间戳时可导出 SRT 或 WebVTT。', slug: 'transcription' },
      { title: '本机朗读', detail: '粘贴文字、选择音色和语速，直接试听或导出 WAV。', slug: 'read-aloud' },
      { title: '按需管理模型', detail: '依用途安装模型。下载文件与内存加载分开管理。', slug: 'models' },
    ],
    faq: [
      { q: '可以离线使用吗？', a: '模型首次下载需要网络。安装并校验后，本地听写、转写和朗读可离线执行。不要把可选的远程配置当作离线模式。' },
      { q: '没有桌面安装包怎么办？', a: '本网站暂不提供公开安装包。已有内部安装包的用户请按随包说明验证；未验证的平台不作为支持承诺。' },
    ],
  },
  en: {
    label: 'MAC DESKTOP · LOCAL SPEECH',
    title: `Speak here.
Keep it on your Mac.`,
    subtitle: 'Dictate into the app you are using, batch-transcribe media, follow live captions, and read text aloud. With models installed, local inference does not need to upload your content.',
    guide: 'Read the user guide', setup: 'Install and verify', shot: 'VoxKite 2.0 desktop home screen (Chinese interface)',
    section: 'Four everyday voice workflows',
    cards: [
      { title: 'System dictation', detail: 'Record with a shortcut and deliver text only to a verified target.', slug: 'dictation' },
      { title: 'Transcription and captions', detail: 'Turn media into text and export SRT or WebVTT when timestamps are available.', slug: 'transcription' },
      { title: 'On-device read aloud', detail: 'Paste text, choose a voice and speed, then listen or export WAV.', slug: 'read-aloud' },
      { title: 'Models on demand', detail: 'Install by capability, and manage disk files separately from models in memory.', slug: 'models' },
    ],
    faq: [
      { q: 'Can I use it offline?', a: 'Initial model downloads need a connection. Once installed and verified, local dictation, transcription, and read aloud can run offline. Optional remote configurations are not offline mode.' },
      { q: 'What if there is no matching desktop package?', a: 'A public installer is not currently listed on this website. If you already received a package, follow its install notes. Unverified platforms are not a support promise.' },
    ],
  },
} as const;
