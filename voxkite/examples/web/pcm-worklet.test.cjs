const { test } = require('node:test');
const assert = require('node:assert/strict');
const { pathToFileURL } = require('node:url');
const fs = require('node:fs');
const path = require('node:path');

let sequence = 0;
async function setup(rate = 16000) {
  let Processor;
  const messages = [];
  globalThis.AudioWorkletProcessor = class {
    constructor() {
      this.port = { postMessage(message, transfer) { messages.push({ message, transfer }); } };
    }
  };
  globalThis.sampleRate = rate;
  globalThis.registerProcessor = (name, processor) => { assert.equal(name, 'voxkite-pcm16'); Processor = processor; };
  const source = fs.readFileSync(path.join(__dirname, 'pcm-worklet.js'), 'utf8')
    .replace("'./resample.mjs'", JSON.stringify(pathToFileURL(path.join(__dirname, 'resample.mjs')).href));
  await import(`data:text/javascript;base64,${Buffer.from(source + `\n// ${sequence++}`).toString('base64')}`);
  const processor = new Processor();
  return { processor, messages, send: data => processor.port.onmessage({ data }),
    input: (...channels) => processor.process([channels], [], {}) };
}
function types(s) { return s.messages.map(x => x.message.type); }
function samples(message) {
  const view = new DataView(message.buffer);
  return Array.from({ length: view.byteLength / 2 }, (_, i) => view.getInt16(i * 2, true));
}

test('frames preserve order, conversion, transfer and short flush', async () => {
  const s = await setup();
  const values = new Float32Array(325).fill(0.25);
  const expected = Array.from({ length: 320 }, (_, i) => i - 160);
  for (let i = 6; i < expected.length; i++) values[i] = expected[i] / 32768;
  values.set([-2, -1, -0.5 / 32768, 0.5 / 32768, 1, 2]);
  expected.splice(0, 6, -32768, -32768, -1, 1, 32767, 32767);
  s.input(values.subarray(0, 128));
  s.input(values.subarray(128, 256));
  s.input(values.subarray(256));
  assert.deepEqual(types(s), ['pcm']);
  assert.deepEqual(samples(s.messages[0].message), expected);
  assert.equal(s.messages[0].message.buffer.byteLength, 640);
  assert.equal(s.messages[0].transfer[0], s.messages[0].message.buffer);
  s.send({ type: 'stop' });
  assert.deepEqual(types(s), ['pcm', 'pcm', 'flushed']);
  assert.deepEqual(samples(s.messages[1].message), [8192, 8192, 8192, 8192, 8192]);
  assert.equal(s.messages[1].transfer[0], s.messages[1].message.buffer);
  s.send({ type: 'stop' }); s.send({ type: 'cancel' }); s.input(new Float32Array(320));
  assert.equal(s.messages.length, 3);
});

test('empty input, stop and cancel do not invent samples', async () => {
  const s = await setup(); s.input(); s.input(new Float32Array(0)); s.send({ type: 'stop' });
  assert.deepEqual(types(s), ['flushed']);
  const c = await setup(); c.input(new Float32Array([0.2])); c.send({ type: 'cancel' });
  c.send({ type: 'cancel' }); c.send({ type: 'stop' });
  assert.deepEqual(types(c), ['canceled']);
});

test('invalid sample rate, channels, and non-finite input fail once', async () => {
  const rate = await setup(32000); rate.input(new Float32Array(1));
  assert.equal(rate.messages[0].message.code, 'SAMPLE_RATE');
  const channels = await setup(); channels.input(new Float32Array(1), new Float32Array(1));
  assert.equal(channels.messages[0].message.code, 'CHANNELS');
  for (const value of [NaN, Infinity, -Infinity]) {
    const s = await setup(); s.input(new Float32Array([value])); s.send({ type: 'stop' });
    assert.deepEqual(types(s), ['error']); assert.equal(s.messages[0].message.code, 'NON_FINITE');
  }
});

test('ack permits another frame; excess complete frame fails without silent loss', async () => {
  const s = await setup(); s.send({ type: 'ack' });
  for (let i = 0; i < 8; i++) s.input(new Float32Array(320).fill(i / 16));
  s.send({ type: 'ack' }); s.input(new Float32Array(320).fill(0.75));
  assert.equal(s.messages.length, 9);
  s.input(new Float32Array(320)); s.send({ type: 'stop' });
  assert.deepEqual(types(s), [...Array(9).fill('pcm'), 'error']);
  assert.equal(s.messages[9].message.code, 'BACKPRESSURE');
});

test('a short tail at capacity reports backpressure instead of flushing', async () => {
  const s = await setup();
  for (let i = 0; i < 8; i++) s.input(new Float32Array(320));
  s.input(new Float32Array([0.5])); s.send({ type: 'stop' });
  assert.deepEqual(types(s), [...Array(8).fill('pcm'), 'error']);
  assert.equal(s.messages[8].message.code, 'BACKPRESSURE');
});

for (const rate of [44100, 48000]) {
  test(`${rate} Hz uses the real resampler and flushes its exact tail`, async () => {
    const { createResampler } = await import('./resample.mjs');
    const fixture = Float32Array.from({ length: rate / 10 + 17 }, (_, i) => Math.sin(i * 0.03) * 0.5);
    const reference = createResampler(rate);
    const expected = [...reference.process(fixture), ...reference.flush()].map(value => {
      const scaled = Math.max(-1, Math.min(1, value)) * 32768;
      return Math.max(-32768, Math.min(32767, scaled < 0 ? -Math.round(-scaled) : Math.round(scaled)));
    });
    const s = await setup(rate);
    for (let i = 0; i < fixture.length; i += 128) s.input(fixture.subarray(i, i + 128));
    s.send({ type: 'stop' });
    assert.equal(types(s).at(-1), 'flushed');
    assert.deepEqual(s.messages.filter(x => x.message.type === 'pcm').flatMap(x => samples(x.message)), expected);
    assert.equal(expected.length, Math.floor(fixture.length * 16000 / rate));
    assert.ok(s.messages.at(-2).message.buffer.byteLength < 640);
    const c = await setup(rate); c.input(fixture.subarray(0, 128)); c.send({ type: 'cancel' });
    assert.deepEqual(types(c), ['canceled']);
    const bad = await setup(rate); bad.input(new Float32Array([0, NaN])); bad.send({ type: 'stop' });
    assert.deepEqual(types(bad), ['error']); assert.equal(bad.messages[0].message.code, 'NON_FINITE');
  });
}

test('resampler flush at capacity reports backpressure without flushed', async () => {
  for (const rate of [44100, 48000]) {
    const s = await setup(rate);
    const input = new Float32Array(Math.ceil(rate * 0.16) + 64);
    for (let i = 0; i < input.length; i += 128) s.input(input.subarray(i, i + 128));
    s.send({ type: 'stop' });
    assert.deepEqual(types(s), [...Array(8).fill('pcm'), 'error']);
    assert.equal(s.messages.at(-1).message.code, 'BACKPRESSURE');
  }
});
