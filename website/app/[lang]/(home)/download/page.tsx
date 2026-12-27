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
        <h2>{zh ? '校验单个安装包' : 'Verify one download'}</h2>
        <p>{zh ? '从同一个正式版本下载你需要的 ZIP 和 SHA256SUMS。在终端进入下载目录，把下面的 FILE.zip 换成下载的完整文件名：' : 'Download your ZIP and SHA256SUMS from the same published release. In Terminal, go to the download folder and replace FILE.zip with the exact ZIP filename:'}</p>
        <pre><code>shasum -a 256 "./FILE.zip"</code></pre>
        <p>{zh ? '将终端输出的 SHA-256 与 SHA256SUMS 中完整文件名完全相同的那一行对照。两者必须一致；缺少该行或摘要不同，就不要打开安装包。不需要下载另一种芯片的包。' : 'Compare the SHA-256 shown in Terminal with the row in SHA256SUMS for that exact filename. They must match. If the row is missing or the checksum differs, do not open the ZIP. You do not need the other chip’s package.'}</p>
      </div>
      <div className="vox-section vox-faq">
        <h2>{zh ? '第一次使用' : 'First launch'}</h2>
        <p>{zh ? '先安装语音模型、允许麦克风，再在首页试一段听写。需要往其它应用输入时，再按提示配置辅助功能与输入监控。' : 'Install a speech model, allow the microphone, and try dictation on Home. Enable Accessibility and Input Monitoring only when needed for dictation into other apps.'}</p>
      </div>
    </div>
  );
}
