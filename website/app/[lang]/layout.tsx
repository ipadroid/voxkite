import '../global.css';
import type { Metadata, Viewport } from 'next';
import { JsonLd } from '@/components/json-ld';
import { Provider } from '@/components/provider';
import { i18n, resolveLang } from '@/lib/i18n';
import { copy, robots, site } from '@/lib/seo';

export async function generateMetadata({ params }: LayoutProps<'/[lang]'>): Promise<Metadata> {
  const { lang: raw } = await params;
  const lang = resolveLang(raw);
  const text = copy[lang];

  return {
    metadataBase: new URL(site.url),
    title: { default: text.title, template: `%s | ${site.name}` },
    description: text.description,
    keywords: text.keywords,
    applicationName: site.name,
    authors: [{ name: site.name, url: site.url }],
    creator: site.name,
    publisher: site.name,
    category: 'DeveloperApplication',
    robots,
    icons: { icon: '/voxkite.svg' },
    // Canonical and the hreflang set belong to each page: a doc page under /en
    // must not advertise the home page as its canonical.
  };
}

export const viewport: Viewport = {
  themeColor: [
    { media: '(prefers-color-scheme: light)', color: '#ffffff' },
    { media: '(prefers-color-scheme: dark)', color: '#0a0a0a' },
  ],
};

export function generateStaticParams() {
  return i18n.languages.map((lang) => ({ lang }));
}

export const dynamicParams = false;

export default async function Layout({ params, children }: LayoutProps<'/[lang]'>) {
  const { lang: raw } = await params;
  const lang = resolveLang(raw);
  return (
    <html lang={lang === 'zh' ? 'zh-CN' : lang} suppressHydrationWarning>
      <body className="flex min-h-screen flex-col">
        <JsonLd data={organization()} />
        <Provider lang={lang}>{children}</Provider>
      </body>
    </html>
  );
}

/** The organization and the software it publishes, once per document. */
function organization() {
  return {
    '@context': 'https://schema.org',
    '@type': 'Organization',
    '@id': `${site.url}/#organization`,
    name: site.name,
    url: site.url,
    logo: `${site.url}/voxkite.svg`,
  };
}
