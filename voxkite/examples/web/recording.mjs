import { prepareMicrophone } from './microphone.mjs';
import { connectRealtime } from './realtime-connect.mjs';
import { createRealtimeSession } from './realtime-session.mjs';

const defaults = { prepareMicrophone, connectRealtime, createRealtimeSession };
const failure = () => new Error('Recording failed');
const cancellation = () => new Error('Recording canceled');

// Called from a user gesture; the signal only controls preparation.
export async function startRecording({ token, model, signal, streaming, onTranscript }, deps = defaults) {
  let mic, socket, closePromise, onTrackEnded;
  const startup = new AbortController();
  const cancelStartup = () => startup.abort();
  let settled = false;
  const closeMic = () => {
    closePromise ??= (async () => {
      try {
        await mic?.close();
        return true;
      } catch {
        return false;
      }
    })();
    return closePromise;
  };
  const checkAbort = () => {
    if (signal?.aborted) throw cancellation();
    if (startup.signal.aborted) throw failure();
  };
  const closeSocket = () => { try { socket?.close(); } catch { /* Already unavailable. */ } };

  signal?.addEventListener('abort', cancelStartup, { once: true });
  try {
    checkAbort();
    mic = await deps.prepareMicrophone({
      signal: startup.signal,
      onEnded() {
        startup.abort();
        onTrackEnded?.();
      },
    });
    checkAbort();
    const connection = await deps.connectRealtime({ token, model, signal: startup.signal, ...(streaming ? { streaming } : {}) });
    socket = connection.socket;
    checkAbort();
    const session = deps.createRealtimeSession({
      socket, created: connection.created, port: mic.port, ...(onTranscript ? { onTranscript } : {}),
    });
    let resolveResult, rejectResult;
    const result = new Promise((resolve, reject) => {
      resolveResult = resolve;
      rejectResult = reject;
    });
    const settle = async (value, failed) => {
      if (settled) return;
      settled = true;
      onTrackEnded = undefined;
      const closed = await closeMic();
      if (failed || !closed) rejectResult(failure());
      else resolveResult(value);
    };
    const commandFailed = () => {
      closeSocket();
      void settle(undefined, true);
    };
    onTrackEnded = commandFailed;
    session.result.then(value => settle(value, false), () => settle(undefined, true));
    // A startup failure can settle the result before a caller receives it.
    result.catch(() => {});

    // Let the session report synchronous port setup failures before capture starts.
    await Promise.resolve();
    checkAbort();
    if (settled || mic.start() === false) throw failure();

    let finished = false, canceled = false;
    return {
      result,
      finish() {
        if (!settled && !finished && !canceled) {
          finished = true;
          try { session.finish(); } catch { commandFailed(); }
        }
        return result;
      },
      cancel() {
        if (!settled && !canceled) {
          canceled = true;
          try { session.cancel(); } catch { commandFailed(); }
          void closeMic();
        }
        return result;
      },
    };
  } catch {
    if (!settled) closeSocket();
    await closeMic();
    throw signal?.aborted ? cancellation() : failure();
  } finally {
    signal?.removeEventListener('abort', cancelStartup);
  }
}
