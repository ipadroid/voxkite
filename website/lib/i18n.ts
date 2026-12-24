import { defineI18n } from 'fumadocs-core/i18n';
import { uiTranslations } from 'fumadocs-ui/i18n';
import { zhCN } from '@fumadocs/language/zh-cn';

/**
 * The site's languages and the file convention that goes with them.
 *
 * `defaultLanguage` follows the file convention, not the site's entry point:
 * fumadocs reads `page.mdx` as the default language and `page.<lang>.mdx` as
 * a translation, so the unsuffixed files are the default language. Chinese is
 * the default because every source document in this repository is written in
 * Chinese; English lives in `*.en.mdx`.
 *
 * The site is Chinese first: `/` answers 301 to /zh in public/_redirects.
 */
export const i18n = defineI18n({
  defaultLanguage: 'zh',
  languages: ['zh', 'en'],
});

/**
 * The UI strings fumadocs itself renders (the sidebar, the search dialog, the
 * table of contents). The Chinese pack comes from `@fumadocs/language`; the
 * display names are the site's own, because the library has no opinion on how
 * a product names its languages.
 */
export const translations = i18n
  .translations()
  .extend(uiTranslations())
  .add({ en: { displayName: 'English' } })
  .preset('zh', zhCN())
  .add({ zh: { displayName: '简体中文' } });

export type Lang = (typeof i18n.languages)[number];

export function resolveLang(lang: string): Lang {
  return (i18n.languages as readonly string[]).includes(lang) ? (lang as Lang) : i18n.defaultLanguage;
}
