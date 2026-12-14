import test from 'node:test';
import assert from 'node:assert/strict';
import { startRecording } from './recording.mjs';

function deferred() {
  let resolve, reject;
  const promise = new Promise((a, b) => { resolve = a; reject = b; });
  return { promise, resolve, reject };
}
function fixture() {
  const events = [], terminal = deferred();
  const mic = { port: {}, start() { events.push('start'); return true; }, close() { events.push('mic.close'); } };
  const socket = { close() { events.push('socket.close'); } };
  const created = {};
  const session = {
    result: terminal.promise,
    finish() { events.push('finish'); return terminal.promise; },
    cancel() { events.push('cancel'); return terminal.promise; },
  };
  const deps = {
    async prepareMicrophone(arg) { events.push(['prepare', arg]); return mic; },
    async connectRealtime(arg) { events.push(['connect', arg]); return { socket, created }; },
    createRealtimeSession(arg) { events.push(['session', arg]); return session; },
  };
  return { events, terminal, mic, socket, created, session, deps };
}
const completed = { v: 1, type: 'session.completed', payload: { raw_text: ' tail \n' } };
const canceled = { v: 1, type: 'session.canceled', payload: {} };

test('orders setup, flushes before close, and preserves terminal envelope', async () => {
  const f = fixture(), signal = new AbortController().signal;
  const recording = await startRecording({ token: 'secret', model: 'm', signal }, f.deps);
  const [prepare, connect, ...rest] = f.events;
  assert.equal(prepare[0], 'prepare');
  assert.equal(typeof prepare[1].onEnded, 'function');
  assert.deepEqual(connect, ['connect', { token: 'secret', model: 'm', signal: prepare[1].signal }]);
  assert.deepEqual(rest, [['session', { socket: f.socket, created: f.created, port: f.mic.port }], 'start']);
  const finishing = recording.finish();
  recording.finish();
  assert.deepEqual(f.events.slice(-1), ['finish']);
  f.terminal.resolve(completed);
  assert.equal(await finishing, completed);
  assert.equal(await recording.result, completed);
  assert.equal((await recording.result).payload.raw_text, ' tail \n');
  assert.equal(f.events.filter(e => e === 'mic.close').length, 1);
});

test('cancel notifies session before closing microphone and is idempotent', async () => {
  const f = fixture(), recording = await startRecording({}, f.deps);
  const pending = recording.cancel();
  recording.cancel();
  assert.deepEqual(f.events.slice(-2), ['cancel', 'mic.close']);
  f.terminal.resolve(canceled);
  assert.equal(await pending, canceled);
  assert.equal(await recording.result, canceled);
  assert.equal(f.events.filter(e => e === 'mic.close').length, 1);
});

test('remote terminal and failure close microphone once', async () => {
  for (const failure of [false, true]) {
    const f = fixture(), recording = await startRecording({}, f.deps);
    if (failure) f.terminal.reject(new Error('private browser detail'));
    else f.terminal.resolve(completed);
    if (failure) await assert.rejects(recording.result, { message: 'Recording failed' });
    else assert.equal(await recording.result, completed);
    await recording.cancel().catch(() => {});
    assert.equal(f.events.filter(e => e === 'mic.close').length, 1);
  }
});

test('abort after preparation or handshake releases acquired resources', async () => {
  for (const stage of ['prepare', 'connect']) {
    const f = fixture(), controller = new AbortController();
    const original = f.deps[stage === 'prepare' ? 'prepareMicrophone' : 'connectRealtime'];
    f.deps[stage === 'prepare' ? 'prepareMicrophone' : 'connectRealtime'] = async arg => {
      const value = await original(arg); controller.abort(); return value;
    };
    await assert.rejects(startRecording({ signal: controller.signal }, f.deps), { message: 'Recording canceled' });
    assert.equal(f.events.filter(e => e === 'mic.close').length, 1);
    assert.equal(f.events.filter(e => e === 'socket.close').length, stage === 'connect' ? 1 : 0);
    assert.ok(!f.events.includes('start'));
  }
});

test('handshake and session creation failure release owned resources without leaking errors', async () => {
  for (const stage of ['connectRealtime', 'createRealtimeSession']) {
    const f = fixture();
    f.deps[stage] = () => { throw new Error('secret low-level error'); };
    await assert.rejects(startRecording({ token: 'secret' }, f.deps), { message: 'Recording failed' });
    assert.equal(f.events.filter(e => e === 'mic.close').length, 1);
    assert.equal(f.events.filter(e => e === 'socket.close').length, stage === 'createRealtimeSession' ? 1 : 0);
    assert.ok(!f.events.includes('start'));
  }
});

test('failed microphone start closes socket and consumes session rejection', async () => {
  for (const mode of ['false', 'throw']) {
    const f = fixture();
    f.mic.start = () => { f.events.push('start'); if (mode === 'throw') throw new Error('secret'); return false; };
    await assert.rejects(startRecording({}, f.deps), { message: 'Recording failed' });
    f.terminal.reject(new Error('socket closed'));
    await new Promise(resolve => setImmediate(resolve));
    assert.equal(f.events.filter(e => e === 'mic.close').length, 1);
    assert.equal(f.events.filter(e => e === 'socket.close').length, 1);
  }
});

test('a session that fails during initialization does not start the microphone', async () => {
  const f = fixture();
  const create = f.deps.createRealtimeSession;
  f.deps.createRealtimeSession = arg => {
    const session = create(arg);
    f.terminal.reject(new Error('cannot start port'));
    return session;
  };
  await assert.rejects(startRecording({}, f.deps), { message: 'Recording failed' });
  assert.ok(!f.events.includes('start'));
  assert.equal(f.events.filter(e => e === 'mic.close').length, 1);
});

test('a synchronous command failure settles even without a socket close event', async () => {
  for (const command of ['finish', 'cancel']) {
    const f = fixture();
    f.session[command] = () => { throw new Error('private command detail'); };
    const recording = await startRecording({}, f.deps);
    const outcome = await Promise.race([
      recording[command]().catch(error => error.message),
      new Promise(resolve => setImmediate(() => resolve('still pending'))),
    ]);
    assert.equal(outcome, 'Recording failed');
    assert.equal(f.events.filter(e => e === 'socket.close').length, 1);
    assert.equal(f.events.filter(e => e === 'mic.close').length, 1);
  }
});

test('real session forwards the short flush tail before microphone close', async () => {
  const { createRealtimeSession } = await import('./realtime-session.mjs');
  class Endpoint {
    listeners = new Map();
    addEventListener(type, fn) { if (!this.listeners.has(type)) this.listeners.set(type, new Set()); this.listeners.get(type).add(fn); }
    removeEventListener(type, fn) { this.listeners.get(type)?.delete(fn); }
    emit(type, data) { for (const fn of [...(this.listeners.get(type) ?? [])]) fn({ data }); }
  }
  const port = new Endpoint(), socket = new Endpoint(), sent = [];
  port.start = () => {}; port.postMessage = message => sent.push(message);
  socket.readyState = 1; socket.bufferedAmount = 0;
  socket.send = message => sent.push(message); socket.close = () => sent.push('socket.close');
  const mic = { port, start: () => true, close: () => sent.push('mic.close') };
  const recording = await startRecording({}, {
    prepareMicrophone: async () => mic,
    connectRealtime: async () => ({ socket, created: { session_id: 'id' } }),
    createRealtimeSession,
  });
  const pending = recording.finish();
  const tail = new Uint8Array([1, 2]).buffer;
  port.emit('message', { type: 'pcm', buffer: tail });
  port.emit('message', { type: 'flushed' });
  assert.ok(sent.includes(tail));
  assert.ok(!sent.includes('mic.close'));
  assert.equal(JSON.parse(sent.at(-1)).type, 'session.finish');
  const envelope = { v: 1, type: 'session.completed', session_id: 'id', payload: { raw_text: '  原文\n' } };
  socket.emit('message', JSON.stringify(envelope));
  assert.deepEqual(await pending, envelope);
  assert.equal(sent.filter(x => x === 'mic.close').length, 1);
  assert.equal(sent.filter(x => x === 'socket.close').length, 1);
});


test('device loss during handshake aborts the connection and releases the microphone', async () => {
  const f = fixture(), connecting = deferred();
  f.deps.connectRealtime = ({ signal }) => {
    connecting.resolve();
    return new Promise((_, reject) => {
      signal?.addEventListener('abort', () => reject(Error('connection aborted')), { once: true });
    });
  };
  const pending = startRecording({}, f.deps);
  await connecting.promise;
  f.events[0][1].onEnded?.();
  const outcome = await Promise.race([
    pending.catch(error => error.message),
    new Promise(resolve => setImmediate(() => resolve('still pending'))),
  ]);
  assert.equal(outcome, 'Recording failed');
  assert.equal(f.events.filter(e => e === 'mic.close').length, 1);
  assert.ok(!f.events.includes('start'));
});

test('device loss fails a running recording and closes socket and microphone', async () => {
  const f = fixture(), recording = await startRecording({}, f.deps);
  f.events[0][1].onEnded?.();
  const outcome = await Promise.race([
    recording.result.catch(error => error.message),
    new Promise(resolve => setImmediate(() => resolve('still pending'))),
  ]);
  assert.equal(outcome, 'Recording failed');
  assert.equal(f.events.filter(e => e === 'socket.close').length, 1);
  assert.equal(f.events.filter(e => e === 'mic.close').length, 1);
});
