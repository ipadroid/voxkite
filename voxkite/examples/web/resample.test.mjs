import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createResampler } from './resample.mjs';

function run(rate, input, chunks) {
  const resampler = createResampler(rate);
  const parts = [];
  let pos = 0;
  for (const size of chunks) {
    parts.push(resampler.process(input.subarray(pos, pos + size)));
    pos += size;
  }
  parts.push(resampler.process(input.subarray(pos)), resampler.flush());
  return Float32Array.from(parts.flatMap(part => Array.from(part)));
}
function rms(samples) {
  return Math.sqrt(samples.reduce((sum, x) => sum + x * x, 0) / samples.length);
}
for (const rate of [44100, 48000]) {
  test(`${rate}: chunk boundaries, length and flush lifecycle`, () => {
    const input = Float32Array.from({ length: 10003 }, (_, i) => Math.sin(i * 0.17));
    const whole = run(rate, input, []);
    const chunked = run(rate, input, [1, 2, 31, 128, 7, 2048, 1]);
    assert.equal(whole.length, Math.floor(input.length * 16000 / rate));
    assert.deepEqual(chunked, whole);
    const r = createResampler(rate);
    assert.equal(r.flush().length, 0);
    assert.equal(r.flush().length, 0);
    assert.equal(r.process(input).length, 0);
    const short = createResampler(rate);
    assert.equal(short.process(new Float32Array([1])).length, 0);
    assert.equal(short.flush().length, Math.floor(16000 / rate));
    assert.equal(short.flush().length, 0);
  });
  test(`${rate}: passband and stopband`, () => {
    for (const [frequency, min, max] of [[1000, 0.95, 1.05], [12000, 0, 0.032]]) {
      const input = Float32Array.from({ length: rate }, (_, i) => Math.sin(2 * Math.PI * frequency * i / rate));
      const output = run(rate, input, [13, 4096, 3]);
      const gain = rms(output.subarray(200, output.length - 200)) / rms(input.subarray(200, input.length - 200));
      assert.ok(gain >= min && gain <= max, `${frequency} Hz gain ${gain}`);
    }
  });
}
test('rejects unsupported rates and non-Float32 input', () => {
  for (const rate of [16000, 32000, 0, NaN, 44100.5]) assert.throws(() => createResampler(rate));
  assert.throws(() => createResampler(48000).process([1, 2]));
});
