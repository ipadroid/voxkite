import { expect, it } from 'vitest'

const views = import.meta.glob('../src/{components,pages}/**/*.vue', {
  eager: true, query: '?raw', import: 'default'
}) as Record<string, string>

it('scales every desktop view from the root size without page-specific font resets', () => {
  expect(Object.keys(views).length).toBeGreaterThan(8)
  expect(Object.entries(views).filter(([, source]) =>
    /text-\[\d+(?:\.\d+)?px\]|font-size:\s*\d+px|font:\s*inherit/.test(source)
  ).map(([path]) => path)).toEqual([])
})
