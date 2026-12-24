import assert from 'node:assert/strict';
import { readFile, stat } from 'node:fs/promises';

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
