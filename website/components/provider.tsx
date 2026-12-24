'use client';
import { RootProvider } from 'fumadocs-ui/provider/next';
import { i18nProvider } from 'fumadocs-ui/i18n';
import type { ReactNode } from 'react';
import SearchDialog from '@/components/search';
import { translations } from '@/lib/i18n';

export function Provider({ lang, children }: { lang: string; children: ReactNode }) {
  return (
    <RootProvider
      theme={{ defaultTheme: 'light' }}
      i18n={i18nProvider(translations, lang)}
      search={{ SearchDialog }}
    >
      {children}
    </RootProvider>
  );
}
