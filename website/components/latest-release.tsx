'use client';

import { useEffect, useState } from 'react';
import { ArrowDownToLine, ArrowUpRight } from 'lucide-react';
import { latestReleaseAPI, parseLatestRelease, releasesUrl, type Release } from '@/lib/releases';
import type { Locale } from '@/lib/seo';

type Load = { status: 'loading' | 'empty' | 'error' } | { status: 'ready'; release: Release };

const copy = {
  zh: {
    title: '最新正式版', loading: '正在读取 GitHub 的正式版本…',
    empty: '目前没有可显示的正式版本。', error: '暂时无法读取版本，请直接到 GitHub 查看发布记录。',
    noAssets: '这个版本没有单独上传下载文件，请在 GitHub 查看详情。',
    notes: '查看发布说明', releases: 'GitHub 发布记录',
  },
  en: {
    title: 'Latest stable release', loading: 'Checking GitHub for the latest stable release…',
    empty: 'No stable release is available to display yet.',
    error: 'Version information is temporarily unavailable. Check the releases on GitHub.',
    noAssets: 'No separate downloads were uploaded for this release. See GitHub for details.',
    notes: 'View release notes', releases: 'GitHub releases',
  },
} as const;

export function LatestRelease({ lang }: { lang: Locale }) {
  const [state, setState] = useState<Load>({ status: 'loading' });
  const t = copy[lang];
  useEffect(() => {
    const controller = new AbortController();
    let active = true;
    const timer = setTimeout(() => controller.abort(), 8000);
    void (async () => {
      try {
        const response = await fetch(latestReleaseAPI, {
          signal: controller.signal, credentials: 'omit', headers: { Accept: 'application/vnd.github+json' },
        });
        if (response.status === 404) {
          if (active) setState({ status: 'empty' });
          return;
        }
        if (!response.ok) throw new Error('GitHub Release request failed');
        const release = parseLatestRelease(await response.json(), lang);
        if (active) setState(release ? { status: 'ready', release } : { status: 'empty' });
      } catch {
        if (active) setState({ status: 'error' });
      } finally {
        clearTimeout(timer);
      }
    })();
    return () => { active = false; clearTimeout(timer); controller.abort(); };
  }, [lang]);
  return (
    <section className="vox-section vox-release" aria-labelledby="latest-release-title">
      <h2 id="latest-release-title">{t.title}</h2>
      <div aria-live="polite">
        {state.status === 'ready' ? <>
          <div className="vox-release-version"><strong>{state.release.tag}</strong>{state.release.date && <span>{state.release.date}</span>}</div>
          {state.release.assets.length > 0 ? <ul className="vox-release-assets">{state.release.assets.map(({ name, url }) =>
            <li key={name}><a href={url}><ArrowDownToLine size={17} aria-hidden />{name}</a></li>)}</ul>
            : <p>{t.noAssets}</p>}
          <a className="vox-release-notes" href={state.release.url}>{t.notes} <ArrowUpRight size={15} aria-hidden /></a>
        </> : <p>{t[state.status]}</p>}
      </div>
      <a className="vox-secondary" href={releasesUrl}>{t.releases} <ArrowUpRight size={15} aria-hidden /></a>
    </section>
  );
}
