import Link from 'next/link';
import { alternates } from '@/lib/seo';
import { resolveLang } from '@/lib/i18n';

export async function generateMetadata({ params }: PageProps<'/[lang]/download'>) {
  const lang = resolveLang((await params).lang);
  return { title: lang === 'zh' ? '安装与下载' : 'Install & download', alternates: alternates(lang, '/download') };
}

export default async function Page({ params }: PageProps<'/[lang]/download'>) {
  const lang = resolveLang((await params).lang);
  const zh = lang === 'zh';
  return (
    <div className="vox vox-download">
      <p className="vox-eyebrow">VOXKITE · MAC</p>
      <h1>{zh ? '安装 VoxKite' : 'Install VoxKite'}</h1>
      <p className="vox-lede">{zh ? '当前手册以 Intel Mac 为准。本网站暂不提供公开安装包。已有 VoxKite 安装包时，请先核对随包说明中的 macOS 版本与芯片要求。' : 'This guide covers Intel Macs. No public installer is listed here. If you already have a VoxKite package, check its macOS and architecture requirements before installing.'}</p>
      <div className="vox-actions">
        <Link className="vox-primary" href={`/${lang}/docs/getting-started`}>{zh ? '查看安装步骤' : 'View install steps'}</Link>
      </div>
      <div className="vox-section vox-faq">
        <h2>{zh ? '第一次使用' : 'First launch'}</h2>
        <p>{zh ? '先安装语音模型、允许麦克风，再在首页试一段听写。需要往其它应用输入时，再按提示配置辅助功能与输入监控。' : 'Install a speech model, allow the microphone, and try dictation on Home. Enable Accessibility and Input Monitoring only when needed for dictation into other apps.'}</p>
      </div>
    </div>
  );
}
