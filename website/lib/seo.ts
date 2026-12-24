import type { Metadata } from 'next';
import { i18n } from '@/lib/i18n';

/**
 * Everything that describes the site to a crawler lives here: the canonical
 * host, the copy that goes into titles and descriptions, and the JSON-LD the
 * pages embed. Pages only decide *which* path they are; this file decides how
 * that path is described, so a domain rename is a one-line change.
 */
export type Locale = 'zh' | 'en';

export const locales = i18n.languages as readonly Locale[];

export const site = {
  url: 'https://voxkite.pages.dev',
  name: 'VoxKite',
} as const;

/** hreflang values. Chinese pages are Simplified Chinese, hence zh-CN. */
export const hreflang: Record<Locale, string> = { en: 'en', zh: 'zh-CN' };

export const copy: Record<Locale, { title: string; description: string; keywords: string[] }> = {
  zh: {
    title: 'VoxKite · 语音到文字，留在本机',
    description: '在 Mac 上用语音输入、转写音视频、看实时字幕或朗读文字。安装模型后，本地语音推理不用把内容上传。',
    keywords: ['VoxKite', '本地语音输入', '离线转写', '实时字幕', '本地语音合成'],
  },
  en: {
    title: 'VoxKite · Local voice tools for Mac',
    description: 'Dictate into your Mac, transcribe audio and video, follow live captions, and turn text into speech with local models.',
    keywords: ['VoxKite', 'local dictation', 'offline transcription', 'live captions', 'text to speech'],
  },
};

export function absolute(path: string): string {
  return new URL(path, site.url).toString();
}

/** `/zh` for the home page, `/en/docs/terminal` for a doc page. */
export function localePath(lang: Locale, path = ''): string {
  return `/${lang}${path === '/' ? '' : path}`;
}

/**
 * Canonical plus hreflang. `path` is the locale-independent part (`''` for the
 * home page, `/docs/x` for a doc page). Only pass locales whose page exists:
 * a hreflang pointing at a 404 is worse than no hreflang.
 */
export function alternates(
  lang: Locale,
  path = '',
  available: readonly Locale[] = locales,
): NonNullable<Metadata['alternates']> {
  const languages: Record<string, string> = {};
  for (const l of available) languages[hreflang[l]] = absolute(localePath(l, path));
  languages['x-default'] = absolute(localePath('zh', path));
  return { canonical: absolute(localePath(lang, path)), languages };
}

/** Image alt text: the brand once, not "VoxKite — VoxKite — ...". */
function ogAlt(title: string): string {
  return title.startsWith(site.name) ? title : `${site.name} — ${title}`;
}

export function openGraph(
  lang: Locale,
  path: string,
  title: string,
  description: string,
  type: 'website' | 'article' = 'website',
): NonNullable<Metadata['openGraph']> {
  const shared = {
    url: absolute(localePath(lang, path)),
    siteName: site.name,
    locale: lang === 'zh' ? 'zh_CN' : 'en_US',
    alternateLocale: [lang === 'zh' ? 'en_US' : 'zh_CN'],
    title,
    description,
    images: [
      {
        url: '/screenshots/voxkite-home.webp',
        alt: ogAlt(title),
      },
    ],
  };

  return type === 'article'
    ? { ...shared, type: 'article' }
    : { ...shared, type: 'website' };
}

export function twitter(title: string, description: string): NonNullable<Metadata['twitter']> {
  return {
    card: 'summary_large_image',
    title,
    description,
    images: ['/screenshots/voxkite-home.webp'],
  };
}

export const robots: NonNullable<Metadata['robots']> = {
  index: true,
  follow: true,
  googleBot: {
    index: true,
    follow: true,
    'max-image-preview': 'large',
    'max-snippet': -1,
  },
};
