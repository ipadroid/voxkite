'use client';
import Link from 'fumadocs-core/link';
import { useI18n } from 'fumadocs-ui/contexts/i18n';
import type { ComponentProps } from 'react';

export function LocaleLink({ href, ...props }: ComponentProps<typeof Link>) {
  const { locale } = useI18n();
  const isLocalPage = href && /^\/(docs|download)(?:[/?#]|$)/.test(href);
  return <Link href={locale && isLocalPage ? `/${locale}${href}` : href} {...props} />;
}
