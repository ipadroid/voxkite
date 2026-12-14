// Own the post-handshake transport until its single terminal result.
export function createRealtimeSession({ socket, created, port, onTranscript, timeoutMs = 5000, maxBufferedBytes = 16384 }) {
  let resolveResult, rejectResult;
  const result = new Promise((resolve, reject) => { resolveResult = resolve; rejectResult = reject; });
  let settled = false, finishing = false, finishSent = false, cancelSent = false, workletCanceled = false, timer;
  let shortFrameSent = false;
  const listeners = [];
  const listen = (target, type, handler) => {
    target.addEventListener(type, handler);
    listeners.push([target, type, handler]);
  };
  const cancelWorklet = () => {
    if (workletCanceled) return;
    workletCanceled = true;
    try { port.postMessage({ type: 'cancel' }); } catch { /* Endpoint is unavailable. */ }
  };
  const settle = (value, failed = false) => {
    if (settled) return;
    settled = true;
    if (failed) cancelWorklet();
    clearTimeout(timer);
    for (const [target, type, handler] of listeners) target.removeEventListener(type, handler);
    try { socket.close(); } catch { /* Endpoint is unavailable. */ }
    if (failed) rejectResult(new Error('Realtime session failed'));
    else resolveResult(value);
  };
  const fail = () => settle(undefined, true);
  const startTimer = () => { if (timer === undefined) timer = setTimeout(fail, timeoutMs); };
  const sendCommand = type => {
    if (socket.readyState !== 1) throw new Error('socket unavailable');
    socket.send(JSON.stringify({ v: 1, type: `session.${type}`, request_id: type, session_id: created.session_id, payload: {} }));
  };
  const finish = () => {
    if (settled || finishing || cancelSent) return result;
    finishing = true;
    startTimer();
    try { port.postMessage({ type: 'stop' }); } catch { fail(); }
    return result;
  };
  const cancel = () => {
    if (settled || cancelSent) return result;
    cancelSent = true;
    startTimer();
    try {
      port.postMessage({ type: 'cancel' });
      workletCanceled = true;
      sendCommand('cancel');
    } catch { fail(); }
    return result;
  };
  const onPortMessage = event => {
    if (settled || cancelSent) return;
    const message = event.data;
    if (!message || typeof message !== 'object') { fail(); return; }
    if (message.type === 'pcm') {
      const buffer = message.buffer;
      if (!(buffer instanceof ArrayBuffer) ||
          buffer.byteLength < 2 || buffer.byteLength > 640 || buffer.byteLength % 2 !== 0 ||
          (!finishing && buffer.byteLength !== 640) || shortFrameSent || finishSent) {
        fail();
        return;
      }
      try {
        if (socket.readyState !== 1 || socket.bufferedAmount + buffer.byteLength > maxBufferedBytes) { fail(); return; }
        socket.send(buffer);
        shortFrameSent = buffer.byteLength < 640;
        port.postMessage({ type: 'ack' });
      } catch { fail(); }
    } else if (message.type === 'flushed') {
      if (!finishing) { fail(); return; }
      if (!finishSent) {
        finishSent = true;
        try { sendCommand('finish'); } catch { fail(); }
      }
    } else if (message.type === 'error') fail();
    else fail();
  };
  const onSocketMessage = event => {
    try {
      if (typeof event.data !== 'string') { fail(); return; }
      const message = JSON.parse(event.data);
      if (!message || typeof message !== 'object' || Array.isArray(message) || message.v !== 1 || typeof message.type !== 'string' || typeof message.session_id !== 'string' || !message.payload || typeof message.payload !== 'object' || Array.isArray(message.payload)) { fail(); return; }
      if (message.session_id !== created.session_id) return;
      if (message.type === 'session.completed') {
        if (typeof message.payload.raw_text !== 'string') { fail(); return; }
        settle(message);
      } else if (message.type === 'session.canceled') settle(message);
      else if (message.type === 'transcript.partial' || message.type === 'transcript.final') {
        if (typeof message.payload.text === 'string') onTranscript?.(message.type, message.payload.text);
      } else if (message.type === 'error') {
        if (typeof message.payload.terminal !== 'boolean') { fail(); return; }
        if (message.payload.terminal) fail();
      }
    } catch { fail(); }
  };
  try {
    listen(port, 'message', onPortMessage);
    listen(port, 'messageerror', fail);
    listen(socket, 'message', onSocketMessage);
    listen(socket, 'error', fail);
    listen(socket, 'close', fail);
    port.start();
  } catch { fail(); }
  return { finish, cancel, result };
}
