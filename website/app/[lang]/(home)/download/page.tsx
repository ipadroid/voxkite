import Link from 'next/link';
import { LatestRelease } from '@/components/latest-release';
import { alternates } from '@/lib/seo';
import { resolveLang } from '@/lib/i18n';

export async function generateMetadata({ params }: PageProps<'/[lang]/download'>) {
  const lang = resolveLang((await params).lang);
  return { title: lang === 'zh' ? '下载与版本' : 'Downloads & releases', alternates: alternates(lang, '/download') };
}

export default async function Page({ params }: PageProps<'/[lang]/download'>) {
  const lang = resolveLang((await params).lang);
  const zh = lang === 'zh';
  return (
    <div className="vox vox-download">
      <p className="vox-eyebrow">VOXKITE · RELEASES</p>
      <h1>{zh ? '下载与版本' : 'Downloads & releases'}</h1>
      <p className="vox-lede">{zh ? '这里显示 GitHub 的最新正式版本，不展示草稿或预览版。下载前请查看系统版本和芯片类型；只有正式版本实际提供的安装包才会列出。' : 'This page shows the latest stable GitHub release, not drafts or pre-releases. Check your system version and chip type. Only packages attached to the published release are listed.'}</p>
      <div className="vox-actions">
        <Link className="vox-primary" href={`/${lang}/docs/getting-started`}>{zh ? '查看安装步骤' : 'View install steps'}</Link>
      </div>
      <LatestRelease lang={lang} />
      <div className="vox-section vox-faq">
        <h2>{zh ? '第一次使用' : 'First launch'}</h2>
        <p>{zh ? '先安装语音模型、允许麦克风，再在首页试一段听写。需要往其它应用输入时，再按提示配置辅助功能与输入监控。' : 'Install a speech model, allow the microphone, and try dictation on Home. Enable Accessibility and Input Monitoring only when needed for dictation into other apps.'}</p>
      </div>
    </div>
  );
}
