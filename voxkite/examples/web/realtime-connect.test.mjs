import test from 'node:test';
import assert from 'node:assert/strict';
import { connectRealtime } from './realtime-connect.mjs';

const secret = 'secret-token';
const ticket = 'ticket-secret';
const created = {
  v: 1,
  type: 'session.created',
  request_id: 'create',
  session_id: '3f79acbc-1d79-4d5b-9778-3f1e4f566e11',
  seq: 1,
  payload: { sample_rate: 16000 },
};
class FakeSocket extends EventTarget {
  static instances = [];
  constructor(url, protocols) { super(); this.url = url; this.protocols = protocols; this.protocol = 'voxkite.v1'; this.sent = []; this.closed = false; FakeSocket.instances.push(this); }
  send(data) { this.sent.push(data); }
  close() { this.closed = true; }
  emit(type, data) { const event = new Event(type); if (data !== undefined) event.data = data; this.dispatchEvent(event); }
}
function setup(response = { ok: true, json: async () => ({ ticket }) }) {
  FakeSocket.instances = [];
  globalThis.location = { origin: 'https://example.test:8443' };
  globalThis.WebSocket = FakeSocket;
  const calls = [];
  globalThis.fetch = async (...args) => { calls.push(args); return response; };
  return calls;
}
const tick = () => new Promise(resolve => setImmediate(resolve));
async function socketFor(promise) { await tick(); assert.equal(FakeSocket.instances.length, 1); return FakeSocket.instances[0]; }
async function rejectsSafely(promise) { await assert.rejects(promise, e => { assert.equal(e instanceof Error, true); assert.equal(e.message.includes(secret), false); assert.equal(e.message.includes(ticket), false); assert.equal(e.cause, undefined); return true; }); }

test('same-origin ticket and websocket handshake, then ownership transfers', async () => {
  const calls = setup(); const controller = new AbortController();
  const promise = connectRealtime({ token: secret, model: 'model-a', signal: controller.signal });
  const socket = await socketFor(promise);
  assert.equal(calls[0][0], 'https://example.test:8443/v1/realtime/tickets');
  assert.equal(calls[0][1].method, 'POST'); assert.equal(calls[0][1].headers.Authorization, `Bearer ${secret}`); assert.equal(calls[0][1].redirect, 'error');
  assert.equal(socket.url, 'wss://example.test:8443/v1/realtime'); assert.deepEqual(socket.protocols, ['voxkite.v1', `ticket.${ticket}`]);
  socket.emit('open'); assert.deepEqual(JSON.parse(socket.sent[0]), { v: 1, type: 'session.create', request_id: 'create', payload: { model: 'model-a', language: 'auto', mode: 'raw', purpose: 'general', audio: { encoding: 'pcm_s16le', sample_rate: 16000, channels: 1 } } });
  let settled = false; promise.then(() => { settled = true; }); await tick(); assert.equal(settled, false);
  socket.emit('message', JSON.stringify(created)); const result = await promise; assert.equal(result.socket, socket); assert.deepEqual(result.created, created);
  controller.abort(); assert.equal(socket.closed, false);
});

test('ticket failures and invalid origins reject without exposing secrets', async () => {
  for (const response of [{ ok: false }, { ok: true, json: async () => ({}) }, { ok: true, json: async () => ({ ticket: 'bad ticket' }) }, { ok: true, json: async () => { throw Error(secret); } }]) {
    setup(response); await rejectsSafely(connectRealtime({ token: secret, model: 'm' })); assert.equal(FakeSocket.instances.length, 0);
  }
  setup(); globalThis.location.origin = 'file://'; await rejectsSafely(connectRealtime({ token: secret, model: 'm' }));
  setup(); globalThis.fetch = async () => { throw Error(secret); }; await rejectsSafely(connectRealtime({ token: secret, model: 'm' }));
});

test('invalid websocket events close the untransferred socket', async () => {
  const cases = [
    s => s.emit('message', JSON.stringify(created)),
    s => { s.protocol = 'wrong'; s.emit('open'); },
    s => { s.emit('open'); s.emit('message', '{'); },
    s => { s.emit('open'); s.emit('message', new Uint8Array([1])); },
    s => { s.emit('open'); s.emit('message', JSON.stringify({ ...created, request_id: 'other' })); },
    s => { s.emit('open'); s.emit('message', JSON.stringify({ ...created, v: 2 })); },
    s => { s.emit('open'); s.emit('message', JSON.stringify({ ...created, session_id: 'session-1' })); },
    s => { s.emit('open'); s.emit('message', JSON.stringify({ ...created, payload: { sample_rate: 8000 } })); },
    s => { s.emit('open'); s.emit('message', JSON.stringify({ type: 'error', error: secret })); },
    s => s.emit('close'), s => s.emit('error'),
  ];
  for (const action of cases) { setup(); const promise = connectRealtime({ token: secret, model: 'm' }); const socket = await socketFor(promise); action(socket); await rejectsSafely(promise); assert.equal(socket.closed, true); }
});

test('timeout and abort cover fetch and websocket phases', async () => {
  setup(); globalThis.fetch = () => new Promise(() => {}); await rejectsSafely(connectRealtime({ token: secret, model: 'm', timeoutMs: 10 }));
  setup(); globalThis.fetch = () => new Promise(() => {}); const controller = new AbortController(); const pending = connectRealtime({ token: secret, model: 'm', signal: controller.signal }); controller.abort(secret); await rejectsSafely(pending);
  setup(); const controller2 = new AbortController(); const pending2 = connectRealtime({ token: secret, model: 'm', signal: controller2.signal }); const socket = await socketFor(pending2); controller2.abort(); await rejectsSafely(pending2); assert.equal(socket.closed, true);
  setup(); const pending3 = connectRealtime({ token: secret, model: 'm', timeoutMs: 10 }); const socket3 = await socketFor(pending3); await rejectsSafely(pending3); assert.equal(socket3.closed, true);
});

test('requires true streaming to be selected when requested', async () => {
  for (const streaming of ['simulated_streaming', 'true_streaming']) {
    setup();
    const pending = connectRealtime({ token: secret, model: 'zipformer', streaming: 'true_streaming' });
    const socket = await socketFor(pending);
    socket.emit('open');
    assert.equal(JSON.parse(socket.sent[0]).payload.streaming, 'true_streaming');
    assert.equal(JSON.parse(socket.sent[0]).payload.preview, true);
    socket.emit('message', JSON.stringify({ ...created, payload: { ...created.payload, streaming } }));
    if (streaming === 'true_streaming') assert.equal((await pending).created.payload.streaming, streaming);
    else await rejectsSafely(pending);
  }
});
