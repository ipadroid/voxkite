import { test } from 'node:test';
import assert from 'node:assert/strict';
import { prepareMicrophone } from './microphone.mjs';

class FakeNode {
  constructor(kind) { this.kind = kind; this.connections = []; this.disconnects = 0; }
  connect(other) { this.connections.push(other); }
  disconnect() { this.disconnects++; }
}
class FakeTrack extends EventTarget {
  stopped = 0;
  readyState = 'live';
  stop() { this.stopped++; this.readyState = 'ended'; }
  end() { this.readyState = 'ended'; this.dispatchEvent(new Event('ended')); }
}
class FakeStream {
  constructor(tracks) { this.tracks = tracks; }
  getTracks() { return this.tracks; }
}
class FakeGain extends FakeNode {
  constructor() { super('gain'); this.gain = { value: 1 }; }
}
class FakeSource extends FakeNode {
  constructor(stream) { super('source'); this.stream = stream; }
}
class FakeDestination extends FakeNode {
  constructor() { super('destination'); }
}
class FakeWorkletNode extends FakeNode {
  constructor(context, name, options) {
    super('worklet');
    this.context = context;
    this.name = name;
    this.options = options;
    this.port = { id: 'worklet-port' };
  }
}
class FakeAudioContext {
  constructor(options = {}) {
    this.options = options;
    this.sampleRate = options.sampleRate ?? 48000;
    this.closed = 0;
    this.resumes = 0;
    this.modules = [];
    this.moduleError = null;
    this.moduleGate = null;
    this.resumeGate = null;
    this.moduleStarted = deferred();
    this.resumeStarted = deferred();
    this.destination = new FakeDestination();
    this.audioWorklet = {
      addModule: async url => {
        this.modules.push(url);
        this.moduleStarted.resolve();
        if (this.moduleGate) await this.moduleGate.promise;
        if (this.moduleError) throw this.moduleError;
      },
    };
  }
  createMediaStreamSource(stream) { this.source = new FakeSource(stream); return this.source; }
  createGain() { this.gain = new FakeGain(); return this.gain; }
  async resume() {
    this.resumes++;
    this.resumeStarted.resolve();
    if (this.resumeGate) await this.resumeGate.promise;
  }
  async close() { this.closed++; }
}

function deferred() {
  let resolve, reject;
  const promise = new Promise((res, rej) => { resolve = res; reject = rej; });
  return { promise, resolve, reject };
}

async function withEnv(env, fn) {
  const saved = {
    navigator: Object.getOwnPropertyDescriptor(globalThis, 'navigator'),
    AudioContext: Object.getOwnPropertyDescriptor(globalThis, 'AudioContext'),
    webkitAudioContext: Object.getOwnPropertyDescriptor(globalThis, 'webkitAudioContext'),
    AudioWorkletNode: Object.getOwnPropertyDescriptor(globalThis, 'AudioWorkletNode'),
  };
  const define = (name, value) => Object.defineProperty(globalThis, name, { value, configurable: true, writable: true });
  define('navigator', { mediaDevices: env.mediaDevices });
  define('AudioContext', env.AudioContext);
  define('webkitAudioContext', undefined);
  define('AudioWorkletNode', env.AudioWorkletNode);
  try {
    return await fn();
  } finally {
    for (const [name, descriptor] of Object.entries(saved)) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else delete globalThis[name];
    }
  }
}

function setup({ sampleRate = 16000, tracks = [new FakeTrack()], moduleError = null, moduleGate = null, resumeGate = null, getUserMedia } = {}) {
  const state = { requests: [], contexts: [], tracks };
  const mediaDevices = {
    getUserMedia: async constraints => {
      state.requests.push(constraints);
      if (getUserMedia) return getUserMedia();
      return new FakeStream(state.tracks);
    },
  };
  class Context extends FakeAudioContext {
    constructor(options) {
      super(options);
      this.sampleRate = sampleRate;
      this.moduleError = moduleError;
      this.moduleGate = moduleGate;
      this.resumeGate = resumeGate;
      state.contexts.push(this);
    }
  }
  const env = { mediaDevices, AudioContext: Context, AudioWorkletNode: FakeWorkletNode };
  return { state, env };
}

test('preparation requests mono audio, keeps the source disconnected and sets an explicit 16 kHz mono worklet', async () => {
  const { state, env } = setup();
  await withEnv(env, async () => {
    const mic = await prepareMicrophone();
    assert.deepEqual(state.requests, [{ audio: { channelCount: 1 }, video: false }]);
    const context = state.contexts[0];
    assert.deepEqual(context.options, { sampleRate: 16000 });
    assert.equal(context.sampleRate, 16000);
    assert.equal(context.resumes, 1);
    assert.equal(context.modules.length, 1);
    assert.equal(context.modules[0].href, new URL('./pcm-worklet.js', import.meta.url).href);
    const source = context.source;
    assert.equal(source.connections.length, 0, 'source must stay disconnected during preparation');
    assert.equal(context.gain.connections.length, 0, 'gain must stay disconnected during preparation');
    assert.equal(context.destination.connections.length, 0, 'destination must stay disconnected during preparation');
    assert.equal(mic.port.id, 'worklet-port');
    await mic.close();
  });
});

test('start connects source, worklet and a zero gain node to the destination', async () => {
  const { state, env } = setup();
  await withEnv(env, async () => {
    const mic = await prepareMicrophone();
    const context = state.contexts[0];
    assert.equal(mic.start(), true);
    assert.equal(context.source.connections.length, 1);
    const worklet = context.source.connections[0];
    assert.equal(worklet.name, 'voxkite-pcm16');
    assert.deepEqual(worklet.options, {
      numberOfInputs: 1, numberOfOutputs: 1, outputChannelCount: [1], channelCount: 1, channelCountMode: 'explicit',
    });
    assert.deepEqual(context.gain.connections, [context.destination]);
    assert.equal(context.gain.gain.value, 0, 'microphone audio must stay muted');
    await mic.close();
  });
});

test('start is synchronous and idempotent, close is idempotent and releases every resource', async () => {
  const { state, env } = setup();
  await withEnv(env, async () => {
    const mic = await prepareMicrophone();
    const context = state.contexts[0];
    const result = mic.start();
    assert.equal(result, true);
    assert.equal(mic.start(), false);
    assert.equal(context.source.connections.length, 1);
    assert.equal(context.gain.connections.length, 1);
    const first = mic.close();
    const second = mic.close();
    assert.equal(first, second);
    await first;
    assert.equal(context.closed, 1);
    assert.equal(state.tracks[0].stopped, 1);
    assert.ok(context.source.disconnects >= 1);
    assert.ok(context.gain.disconnects >= 1);
    assert.equal(mic.start(), false, 'start after close must not reconnect');
    await mic.close();
    assert.equal(context.closed, 1);
  });
});

test('a missing browser interface fails before the device is requested', async () => {
  const { state, env } = setup();
  await withEnv({ ...env, mediaDevices: undefined }, async () => {
    await assert.rejects(prepareMicrophone(), /Microphone capture is unavailable/);
  });
  assert.equal(state.requests.length, 0);
  const { state: second } = setup();
  await withEnv({ mediaDevices: second.mediaDevices, AudioContext: undefined, AudioWorkletNode: FakeWorkletNode }, async () => {
    await assert.rejects(prepareMicrophone(), /Microphone capture is unavailable/);
  });
  assert.equal(second.requests.length, 0);
});

test('a context sample rate mismatch releases the stream and the context', async () => {
  const { state, env } = setup({ sampleRate: 32000 });
  await withEnv(env, async () => {
    await assert.rejects(prepareMicrophone(), /Microphone sample rate mismatch/);
  });
  assert.equal(state.contexts[0].closed, 1);
  assert.equal(state.tracks[0].stopped, 1);
});

test('a worklet load failure releases the stream and the context without leaking the raw error', async () => {
  const { state, env } = setup({ moduleError: new Error('secret internal detail') });
  await withEnv(env, async () => {
    await assert.rejects(prepareMicrophone(), error => {
      assert.equal(error.message, 'Microphone capture failed');
      assert.ok(!error.message.includes('secret internal detail'));
      return true;
    });
  });
  assert.equal(state.contexts[0].closed, 1);
  assert.equal(state.tracks[0].stopped, 1);
});

test('an already cancelled signal never requests the device', async () => {
  const { state, env } = setup();
  await withEnv(env, async () => {
    const controller = new AbortController();
    controller.abort();
    await assert.rejects(prepareMicrophone({ signal: controller.signal }), /Microphone capture was canceled/);
  });
  assert.equal(state.requests.length, 0);
});

test('cancelling during preparation releases the context and stops the late stream', async () => {
  const gate = deferred();
  const late = new FakeTrack();
  const { state, env } = setup({ getUserMedia: () => gate.promise });
  await withEnv(env, async () => {
    const controller = new AbortController();
    const pending = prepareMicrophone({ signal: controller.signal });
    controller.abort();
    const outcome = await Promise.race([
      pending.catch(error => error.message),
      new Promise(resolve => setImmediate(() => resolve('still pending'))),
    ]);
    gate.resolve(new FakeStream([late]));
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(outcome, 'Microphone capture was canceled');
  });
  assert.equal(state.contexts.length, 0, 'no context may be created after cancellation');
  assert.equal(late.stopped, 1, 'a late permission stream must be stopped');
});

test('cancelling after the device arrives releases the context and stops the tracks', async () => {
  const { state, env } = setup();
  await withEnv(env, async () => {
    const controller = new AbortController();
    const pending = prepareMicrophone({ signal: controller.signal });
    controller.abort();
    await assert.rejects(pending, /Microphone capture was canceled/);
  });
  assert.equal(state.contexts.length, 0);
  assert.equal(state.tracks[0].stopped, 1);
});

test('cancelling while the worklet loads closes the context and stops the tracks', async () => {
  const gate = deferred();
  const { state, env } = setup({ moduleGate: gate });
  await withEnv(env, async () => {
    const controller = new AbortController();
    const pending = prepareMicrophone({ signal: controller.signal });
    while (state.contexts.length === 0) await new Promise(resolve => setTimeout(resolve, 0));
    await state.contexts[0].moduleStarted.promise;
    controller.abort();
    gate.resolve();
    await assert.rejects(pending, /Microphone capture was canceled/);
  });
  assert.equal(state.contexts[0].closed, 1);
  assert.equal(state.tracks[0].stopped, 1);
  assert.equal(state.contexts[0].resumes, 0, 'the context must not resume after cancellation');
});

test('cancelling while the context resumes closes the context and stops the tracks', async () => {
  const gate = deferred();
  const { state, env } = setup({ resumeGate: gate });
  await withEnv(env, async () => {
    const controller = new AbortController();
    const pending = prepareMicrophone({ signal: controller.signal });
    while (state.contexts.length === 0) await new Promise(resolve => setTimeout(resolve, 0));
    await state.contexts[0].resumeStarted.promise;
    controller.abort();
    const outcome = await Promise.race([
      pending.catch(error => error.message),
      new Promise(resolve => setImmediate(() => resolve('still pending'))),
    ]);
    assert.equal(state.tracks[0].stopped, 1, 'tracks must stop while resume is pending');
    gate.resolve();
    assert.equal(outcome, 'Microphone capture was canceled');
  });
  assert.equal(state.contexts[0].closed, 1);
  assert.equal(state.tracks[0].stopped, 1);
});

test('a connection failure stops capture and closes the graph', async () => {
  const { state, env } = setup();
  await withEnv(env, async () => {
    const mic = await prepareMicrophone();
    const context = state.contexts[0];
    context.gain.connect = () => { throw new Error('secret connection detail'); };
    assert.throws(() => mic.start(), { message: 'Microphone capture failed' });
    assert.equal(state.tracks[0].stopped, 1);
    assert.equal(mic.start(), false);
    await mic.close();
    assert.equal(context.closed, 1);
  });
});

test('a cancelled preparation never returns a usable microphone', async () => {
  const { state, env } = setup();
  await withEnv(env, async () => {
    const controller = new AbortController();
    controller.abort();
    const mic = await prepareMicrophone({ signal: controller.signal }).then(() => null, () => null);
    assert.equal(mic, null);
  });
  assert.equal(state.requests.length, 0);
});

test('permission times out after 15 seconds and releases every late track', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const gate = deferred();
  const tracks = [new FakeTrack(), new FakeTrack()];
  const { state, env } = setup({ getUserMedia: () => gate.promise });
  await withEnv(env, async () => {
    const pending = prepareMicrophone();
    let settled = false;
    pending.catch(() => { settled = true; });
    t.mock.timers.tick(14999);
    await Promise.resolve();
    assert.equal(settled, false);
    t.mock.timers.tick(1);
    await assert.rejects(pending, { message: 'Microphone permission timed out' });
    gate.resolve(new FakeStream(tracks));
    await new Promise(resolve => setImmediate(resolve));
    assert.deepEqual(tracks.map(track => track.stopped), [1, 1]);
    assert.equal(state.contexts.length, 0);
  });
});

test('late permission rejection after timeout or cancellation is handled', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  for (const cancel of [false, true]) {
    const gate = deferred();
    const { env } = setup({ getUserMedia: () => gate.promise });
    await withEnv(env, async () => {
      const controller = new AbortController();
      const pending = prepareMicrophone({ signal: controller.signal });
      if (cancel) controller.abort();
      else t.mock.timers.tick(15000);
      await assert.rejects(pending, { message: cancel ? 'Microphone capture was canceled' : 'Microphone permission timed out' });
      gate.reject(new Error('private browser detail'));
      await new Promise(resolve => setImmediate(resolve));
    });
  }
});

test('permission success clears its timer while later preparation continues', async t => {
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const gate = deferred();
  const { state, env } = setup({ moduleGate: gate });
  await withEnv(env, async () => {
    const pending = prepareMicrophone();
    while (state.contexts.length === 0) await Promise.resolve();
    await state.contexts[0].moduleStarted.promise;
    t.mock.timers.tick(15000);
    gate.resolve();
    const mic = await pending;
    assert.equal(mic.port.id, 'worklet-port');
    assert.equal(mic.start(), true);
    await mic.close();
    assert.equal(state.tracks[0].stopped, 1);
  });
});

test('unsupported preferred rate falls back only for NotSupportedError and releases resources', async () => {
  for (const rate of [16000, 44100, 48000, 32000]) {
    const { state, env } = setup({ sampleRate: rate });
    const Original = env.AudioContext;
    const attempts = [];
    env.AudioContext = class extends Original {
      constructor(options) {
        attempts.push(options);
        if (options) throw Object.assign(new Error('unsupported'), { name: 'NotSupportedError' });
        super(options);
      }
    };
    await withEnv(env, async () => {
      if (rate === 32000) await assert.rejects(prepareMicrophone(), /sample rate mismatch/);
      else { const mic = await prepareMicrophone(); await mic.close(); }
    });
    assert.deepEqual(attempts, [{ sampleRate: 16000 }, undefined]);
    assert.equal(state.tracks[0].stopped, 1);
    assert.equal(state.contexts[0].closed, 1);
  }
  const { state, env } = setup();
  let attempts = 0;
  env.AudioContext = class { constructor() { attempts++; throw new Error('private'); } };
  await withEnv(env, () => assert.rejects(prepareMicrophone(), /capture failed/));
  assert.equal(attempts, 1); assert.equal(state.tracks[0].stopped, 1);
});

test('accepted actual 44100 and 48000 Hz contexts remain usable', async () => {
  for (const sampleRate of [44100, 48000]) {
    const { state, env } = setup({ sampleRate });
    await withEnv(env, async () => {
      const mic = await prepareMicrophone();
      assert.equal(mic.start(), true);
      await mic.close();
    });
    assert.equal(state.contexts[0].closed, 1);
    assert.equal(state.tracks[0].stopped, 1);
  }
});


test('device loss during worklet setup aborts preparation and releases capture', async () => {
  const { state, env } = setup({ moduleGate: deferred() });
  await withEnv(env, async () => {
    const pending = prepareMicrophone();
    await Promise.resolve();
    // Let getUserMedia's continuation enter addModule.
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(state.contexts[0].modules.length, 1);
    state.tracks[0].end();
    const outcome = await Promise.race([
      pending.catch(error => error.message),
      new Promise(resolve => setImmediate(() => resolve('still pending'))),
    ]);
    assert.equal(outcome, 'Microphone disconnected');
    assert.equal(state.contexts[0].closed, 1);
  });
});

test('a track that ended before setup fails without creating a context', async () => {
  const track = new FakeTrack();
  track.end();
  const { state, env } = setup({ tracks: [track] });
  await withEnv(env, async () => {
    await assert.rejects(prepareMicrophone(), { message: 'Microphone disconnected' });
    assert.equal(state.contexts.length, 0);
  });
});

test('device loss releases a running graph once and explicit close never reports a loss', async () => {
  const { state, env } = setup();
  await withEnv(env, async () => {
    let losses = 0;
    const mic = await prepareMicrophone({ onEnded: () => losses++ });
    assert.equal(mic.start(), true);
    state.tracks[0].end();
    assert.equal(losses, 1);
    assert.equal(state.contexts[0].closed, 1);
    await mic.close();
    state.tracks[0].end();
    assert.equal(losses, 1);
    assert.equal(state.contexts[0].closed, 1);
  });
});
