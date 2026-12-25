import assert from 'node:assert/strict';
import { readFile, stat } from 'node:fs/promises';
import { parseLatestRelease, releasesUrl } from '../lib/releases.ts';

const stable = {
  tag_name: 'v2.0.0', draft: false, prerelease: false, published_at: '2026-12-25T00:00:00Z',
  html_url: 'https://example.invalid/forged',
  assets: [
    { name: 'SHA256SUMS', browser_download_url: releasesUrl + '/download/v2.0.0/SHA256SUMS' },
    { name: 'unsafe.zip', browser_download_url: 'javascript:alert(1)' },
    { name: 'other-version.zip', browser_download_url: releasesUrl + '/download/v0.0.1/other-version.zip' },
    { name: '../bad', browser_download_url: releasesUrl + '/download/v2.0.0/../bad' },
  ],
};
for (const lang of ['zh', 'en']) {
  const release = parseLatestRelease(stable, lang);
  assert.equal(release?.tag, 'v2.0.0');
  assert.equal(release?.url, releasesUrl + '/tag/v2.0.0');
  assert.deepEqual(release?.assets.map(({ name }) => name), ['SHA256SUMS']);
  assert.equal(parseLatestRelease({ ...stable, draft: true }, lang), null);
  assert.equal(parseLatestRelease({ ...stable, prerelease: true }, lang), null);
  assert.equal(parseLatestRelease({ ...stable, tag_name: 'v2.0.0-rc.1' }, lang), null);
  assert.equal(parseLatestRelease(null, lang), null);
}

const slugs = ['', 'getting-started', 'dictation', 'transcription', 'read-aloud', 'models', 'developer', 'troubleshooting'];
for (const lang of ['zh', 'en']) {
  const htmlLang = lang === 'zh' ? 'zh-CN' : 'en';
  for (const route of ['','download', ...slugs.map((s) => 'docs' + (s ? '/' + s : ''))]) {
    const page = 'out/' + lang + (route ? '/' + route : '') + '.html';
    const html = await readFile(page, 'utf8');
    assert.match(html, new RegExp('<html lang="' + htmlLang + '"'), page);
    assert.match(html, /<title>[^<]*VoxKite/, page);
    if (!route || route === 'docs') assert.match(html, /voxkite-home\.webp/, page);
    if (route === 'docs/transcription') assert.match(html, /live-caption-capsule\.png/, page);
    if (route === 'docs/dictation') assert.match(html, /dictation-copy-capsule\.png/, page);
    if (route === 'download') {
      assert.ok(html.includes(releasesUrl));
      assert.ok(html.includes(lang === 'zh' ? '最新正式版' : 'Latest stable release'));
    }
    if (route === 'docs/getting-started') assert.ok(html.includes('/' + lang + '/download'));
    assert.ok(!/fleetkite/i.test(html), page + ' retains reference-site content');
  }
}
const index = JSON.parse(await readFile('out/api/search', 'utf8'));
for (const lang of ['zh', 'en']) {
  assert.ok(Object.values(index.docs.docs).some((locale) => locale.locale === lang), 'missing search locale: ' + lang);
}
assert.ok((await stat('out/screenshots/voxkite-home.webp')).size > 1000);
assert.match(await readFile('out/_redirects', 'utf8'), /^\/ \/zh 301/m);
console.log('VoxKite static export validated (both locales, pages, search index, screenshot, redirect)');
