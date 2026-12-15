import { expect, it } from 'vitest'
import cn from '@/locales/zh-CN'
import en from '@/locales/en'
import tokens from '@/styles/tokens.css?raw'
import { asrMessages } from '@/locales/asr'
import { dictationMessages } from '@/locales/dictation'
import { settingsMessages } from '@/locales/settings'
import { modelsMessages } from '@/locales/models'
import { ttsMessages } from '@/locales/tts'
import { onboardingMessages } from '@/locales/onboarding'

function keys(obj: object, prefix = ''): string[] {
  return Object.entries(obj).flatMap(([k,v]) => typeof v === 'object' && !Array.isArray(v)
    ? keys(v,prefix+k+'.') : [prefix+k+':'+String(v).match(/{[a-zA-Z]+}/g)?.sort().join(',')]).sort()
}

it('keeps localized labels and runtime substitutions in sync', () => {
  expect(keys(cn)).toEqual(keys(en))
  for (const m of [asrMessages,dictationMessages,settingsMessages,modelsMessages,ttsMessages,onboardingMessages]) {
    expect(keys(m['zh-CN'])).toEqual(keys(m.en))
  }
})
it('uses one plane and a separate accent for selected navigation in both themes', () => {
  expect(tokens).toMatch(/--side:\s*var\(--bg\)/)
  expect(tokens).not.toMatch(/--side:\s*#/)
  expect(tokens.match(/--trial-bg:/g)).toHaveLength(2)
  expect(tokens).toContain('#2458D6')
  expect(cn.nav.asr).toBe('语音转写')
  expect(cn.nav.tts).toBe('语音朗读')
  expect(en.nav.dictation).toBe('Dictation')
  expect(en.nav.tts).toBe('Read Aloud')
  expect(cn.home.heroTitle).toBe('开口即是文字')
  expect(cn.home.heroDesc).toBe('在任何应用中，自然地说出你的想法。')
})
