import Link from 'next/link';
import { ArrowDownToLine, ArrowUpRight, Captions, Layers3, Mic, Volume2 } from 'lucide-react';
import { landing } from '@/lib/landing-content';
import type { Lang } from '@/lib/i18n';

const icons = [Mic, Captions, Volume2, Layers3];

export function Landing({ lang }: { lang: Lang }) {
  const t = landing[lang];
  return (
    <div className="vox">
      <section className="vox-hero">
        <div className="vox-hero-copy">
          <p className="vox-eyebrow"><span />{t.label}</p>
          <h1>{t.title}</h1>
          <p className="vox-lede">{t.subtitle}</p>
          <div className="vox-actions">
            <Link href={`/${lang}/docs`} className="vox-primary">{t.guide}<ArrowUpRight size={16} /></Link>
            <Link href={`/${lang}/download`} className="vox-secondary"><ArrowDownToLine size={16} />{t.setup}</Link>
          </div>
        </div>
        <figure className="vox-figure">
          <img src="/screenshots/voxkite-home.webp" alt={t.shot} fetchPriority="high" />
          <figcaption>{t.shot}</figcaption>
        </figure>
      </section>
      <section className="vox-section" aria-labelledby="vox-workflows">
        <h2 id="vox-workflows">{t.section}</h2>
        <div className="vox-cards">{t.cards.map((card, index) => {
          const Icon = icons[index];
          return <Link href={`/${lang}/docs/${card.slug}`} key={card.slug} className="vox-card">
            <Icon size={20} aria-hidden="true" />
            <h3>{card.title}</h3><p>{card.detail}</p>
          </Link>;
        })}</div>
      </section>
      <section className="vox-section" aria-labelledby="vox-tour">
        <h2 id="vox-tour">{lang === 'zh' ? '操作界面' : 'Product tour'}</h2>
        <p className="vox-tour-note">{lang === 'zh' ? '当前桌面界面，以示例数据展示。点击打开对应操作说明。' : 'Current desktop UI with demo data. Select a screen to open its guide.'}</p>
        <div className="vox-tour">
          {[t.cards[0], t.cards[1], t.cards[3]].map((card) => (
            <Link key={card.slug} href={`/${lang}/docs/${card.slug}`} className="vox-tour-item">
              <img src={`/screenshots/${card.slug}-${lang}.webp`} alt={card.title} width={1440} height={1040} loading="lazy" />
              <span>{card.title}<ArrowUpRight size={15} aria-hidden="true" /></span>
            </Link>
          ))}
        </div>
      </section>
      <section className="vox-section vox-faq" aria-labelledby="vox-faq">
        <h2 id="vox-faq">{lang === 'zh' ? '常见问题' : 'Common questions'}</h2>
        {t.faq.map(({ q, a }) => <details key={q}><summary>{q}</summary><p>{a}</p></details>)}
      </section>
      <footer className="vox-footer"><strong>VoxKite</strong><a href="https://nexdev.work">NexDev</a></footer>
    </div>
  );
}
