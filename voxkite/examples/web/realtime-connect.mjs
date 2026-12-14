const sessionIDPattern = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

// Establish one authenticated realtime session and transfer ownership on success.
export function connectRealtime({ token, model, signal, streaming, timeoutMs = 5000 }) {
  return new Promise((resolve, reject) => {
    let socket;
    let settled = false;
    let opened = false;
    let timer;
    const controller = new AbortController();
    const listeners = [];
    const cleanup = () => {
      clearTimeout(timer);
      signal?.removeEventListener('abort', onAbort);
      for (const [type, listener] of listeners) socket.removeEventListener(type, listener);
    };
    const fail = () => {
      if (settled) return;
      settled = true;
      cleanup();
      controller.abort();
      if (socket) {
        try { socket.close(); } catch { /* The connection is already unavailable. */ }
      }
      reject(new Error('Realtime connection failed'));
    };
    const onAbort = () => fail();
    const listen = (type, listener) => {
      listeners.push([type, listener]);
      socket.addEventListener(type, listener);
    };
    try {
      if (signal?.aborted) { fail(); return; }
      signal?.addEventListener('abort', onAbort, { once: true });
      timer = setTimeout(fail, timeoutMs);
      const origin = new URL(location.origin);
      if (origin.protocol !== 'http:' && origin.protocol !== 'https:') { fail(); return; }
      const ticketURL = new URL('/v1/realtime/tickets', origin).href;
      const wsURL = new URL('/v1/realtime', origin);
      wsURL.protocol = origin.protocol === 'https:' ? 'wss:' : 'ws:';
      (async () => {
        try {
          const response = await fetch(ticketURL, {
            method: 'POST',
            headers: { Authorization: `Bearer ${token}` },
            redirect: 'error',
            signal: controller.signal,
          });
          if (settled) return;
          if (!response.ok) { fail(); return; }
          const body = await response.json();
          if (settled) return;
          if (typeof body?.ticket !== 'string' || !/^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/.test(body.ticket)) { fail(); return; }
          socket = new WebSocket(wsURL.href, ['voxkite.v1', `ticket.${body.ticket}`]);
          listen('open', () => {
            try {
              if (socket.protocol !== 'voxkite.v1') { fail(); return; }
              opened = true;
              socket.send(JSON.stringify({
                v: 1,
                type: 'session.create',
                request_id: 'create',
                payload: {
                  model,
                  ...(streaming ? { streaming, preview: true } : {}),
                  language: 'auto',
                  mode: 'raw',
                  purpose: 'general',
                  audio: { encoding: 'pcm_s16le', sample_rate: 16000, channels: 1 },
                },
              }));
            } catch { fail(); }
          });
          listen('message', event => {
            try {
              if (!opened || typeof event.data !== 'string') { fail(); return; }
              const created = JSON.parse(event.data);
              if (created?.v !== 1 ||
                  created.type !== 'session.created' ||
                  created.request_id !== 'create' ||
                  typeof created.session_id !== 'string' ||
                  !sessionIDPattern.test(created.session_id) ||
                  created.payload?.sample_rate !== 16000 ||
                  (streaming && created.payload.streaming !== streaming)) {
                fail();
                return;
              }
              settled = true;
              cleanup();
              resolve({ socket, created });
            } catch { fail(); }
          });
          listen('error', fail);
          listen('close', fail);
        } catch { fail(); }
      })();
    } catch { fail(); }
  });
}
