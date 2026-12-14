import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createRealtimeSession } from './realtime-session.mjs';

class Endpoint {
  listeners = new Map();
  addEventListener(type, fn) { if (!this.listeners.has(type)) this.listeners.set(type, new Set()); this.listeners.get(type).add(fn); }
  removeEventListener(type, fn) { this.listeners.get(type)?.delete(fn); }
  emit(type, data) { for (const fn of [...(this.listeners.get(type) || [])]) fn({ data }); }
  count() { return [...this.listeners.values()].reduce((n, set) => n + set.size, 0); }
}
class Socket extends Endpoint {
  readyState = 1; bufferedAmount = 0; sent = []; closed = 0;
  send(data) { if (this.failSend) throw Error('secret'); this.sent.push(data); }
  close() { assert.equal(this.count(), 0); this.closed++; }
}
class Port extends Endpoint {
  sent = []; started = 0;
  postMessage(data) { this.sent.push(data); }
  start() { this.started++; }
}
const id = '3f79acbc-1d79-4d5b-9778-3f1e4f566e11';
function setup(options = {}) {
  const socket = new Socket(), port = new Port();
  const session = createRealtimeSession({ socket, port, created: { session_id: id }, ...options });
  return { socket, port, ...session };
}
function event(socket, type, payload = {}) { socket.emit('message', JSON.stringify({ v: 1, type, session_id: id, payload })); }
function cleaned(socket, port) { assert.equal(socket.closed, 1); assert.equal(socket.count(), 0); assert.equal(port.count(), 0); }

test('preserves PCM and raw text, acknowledges and flushes before finish', async () => {
  const s = setup(); assert.equal(s.port.started, 1);
  const frame = Uint8Array.from({ length: 640 }, (_, i) => i % 256).buffer;
  s.port.emit('message', { type: 'pcm', buffer: frame });
  assert.equal(s.socket.sent[0], frame); assert.deepEqual(s.port.sent, [{ type: 'ack' }]);
  assert.equal(s.finish(), s.result); assert.equal(s.finish(), s.result);
  const tail = new Uint8Array([2, 3]).buffer;
  s.port.emit('message', { type: 'pcm', buffer: tail });
  s.port.emit('message', { type: 'flushed' }); s.port.emit('message', { type: 'flushed' });
  assert.equal(s.socket.sent[1], tail);
  assert.deepEqual(JSON.parse(s.socket.sent[2]), { v: 1, type: 'session.finish', request_id: 'finish', session_id: id, payload: {} });
  assert.equal(s.socket.sent.length, 3);
  event(s.socket, 'transcript.partial'); event(s.socket, 'error', { terminal: false });
  const raw = '  原文\n'; event(s.socket, 'session.completed', { raw_text: raw });
  assert.equal((await s.result).payload.raw_text, raw); cleaned(s.socket, s.port);
});

test('cancel preempts flush, ignores queued audio and is idempotent', async () => {
  const s = setup(); s.finish(); assert.equal(s.cancel(), s.result); s.cancel(); s.finish();
  s.port.emit('message', { type: 'pcm', buffer: new ArrayBuffer(640) }); s.port.emit('message', { type: 'flushed' });
  assert.deepEqual(s.port.sent, [{ type: 'stop' }, { type: 'cancel' }]);
  assert.equal(s.socket.sent.length, 1); assert.equal(JSON.parse(s.socket.sent[0]).type, 'session.cancel');
  event(s.socket, 'session.canceled'); assert.equal((await s.result).type, 'session.canceled'); s.cancel(); cleaned(s.socket, s.port);
});

test('completion can win after finish and cancel', async () => {
  const s = setup(); s.finish(); s.port.emit('message', { type: 'flushed' }); s.cancel();
  event(s.socket, 'session.completed', { raw_text: 'ok' }); assert.equal((await s.result).type, 'session.completed'); cleaned(s.socket, s.port);
});

test('capacity and send failures do not acknowledge', async () => {
  for (const mode of ['capacity', 'send']) {
    const s = setup(); if (mode === 'capacity') s.socket.bufferedAmount = 16384; else s.socket.failSend = true;
    s.port.emit('message', { type: 'pcm', buffer: new ArrayBuffer(640) });
    await assert.rejects(s.result, /Realtime session failed/); assert.deepEqual(s.port.sent, [{ type: 'cancel' }]); cleaned(s.socket, s.port);
  }
});

test('a short frame must be the last PCM sent during flush', async () => {
  for (const nextFrameSize of [2, 640]) {
    const s = setup();
    s.finish();
    const tail = new ArrayBuffer(2);
    s.port.emit('message', { type: 'pcm', buffer: tail });
    s.port.emit('message', { type: 'pcm', buffer: new ArrayBuffer(nextFrameSize) });
    s.port.emit('message', { type: 'flushed' });
    event(s.socket, 'session.completed', { raw_text: 'ignored' });
    await assert.rejects(s.result, /Realtime session failed/);
    assert.deepEqual(s.socket.sent, [tail]);
    assert.deepEqual(s.port.sent, [{ type: 'stop' }, { type: 'ack' }, { type: 'cancel' }]);
    cleaned(s.socket, s.port);
  }
});

test('invalid audio, messages, endpoint errors and timeout fail safely', async () => {
  const cases = [s => s.port.emit('message', { type: 'pcm', buffer: new ArrayBuffer(2) }), s => s.port.emit('message', { type: 'error', code: 'secret' }), s => s.socket.emit('message', '{'), s => event(s.socket, 'session.completed', { raw_text: 3 }), s => event(s.socket, 'error', { terminal: true, error: { message: 'secret' } }), s => s.socket.emit('close'), s => s.socket.emit('error'), s => { s.finish(); }];
  for (const trigger of cases) {
    const s = setup({ timeoutMs: 5 }); trigger(s);
    await assert.rejects(s.result, e => e.message === 'Realtime session failed'); cleaned(s.socket, s.port);
    assert.equal(s.port.sent.filter(x => x.type === 'cancel').length, 1);
  }
});

test('reports provisional and final segments before the terminal transcript', async () => {
  const updates = [];
  const s = setup({ onTranscript: (...args) => updates.push(args) });
  event(s.socket, 'transcript.partial', { text: '早上' });
  event(s.socket, 'transcript.final', { text: '早上好' });
  assert.deepEqual(updates, [
    ['transcript.partial', '早上'], ['transcript.final', '早上好'],
  ]);
  event(s.socket, 'session.completed', { raw_text: '早上好' });
  assert.equal((await s.result).payload.raw_text, '早上好');
});
