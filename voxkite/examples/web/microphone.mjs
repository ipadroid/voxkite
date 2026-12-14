// Prepare a mono 16 kHz microphone capture graph for the browser realtime session.
//
// The page calls prepareMicrophone() from a user gesture, installs its consumer on
// the returned port and then calls start(). The source stays disconnected until
// start() so no PCM leaves the page before a consumer is attached.
const TARGET_SAMPLE_RATE = 16000;
const PERMISSION_TIMEOUT_MS = 15000;
const WORKLET_PROCESSOR = 'voxkite-pcm16';
const WORKLET_URL = new URL('./pcm-worklet.js', import.meta.url);

const errorText = {
  unavailable: 'Microphone capture is unavailable',
  canceled: 'Microphone capture was canceled',
  timeout: 'Microphone permission timed out',
  disconnected: 'Microphone disconnected',
  sampleRate: 'Microphone sample rate mismatch',
  failed: 'Microphone capture failed',
};

function sanitized(error) {
  if (error instanceof Error && Object.values(errorText).includes(error.message)) return error;
  return new Error(errorText.failed);
}

export async function prepareMicrophone({ signal, onEnded } = {}) {
  const mediaDevices = globalThis.navigator?.mediaDevices;
  const AudioContextConstructor = globalThis.AudioContext ?? globalThis.webkitAudioContext;
  const WorkletNodeConstructor = globalThis.AudioWorkletNode;
  if (!mediaDevices || typeof mediaDevices.getUserMedia !== 'function' ||
      typeof AudioContextConstructor !== 'function' || typeof WorkletNodeConstructor !== 'function') {
    throw new Error(errorText.unavailable);
  }
  if (signal?.aborted) throw new Error(errorText.canceled);

  let stream = null;
  let context = null;
  let source = null;
  let node = null;
  let gain = null;
  let tracks = [];
  let preparing = true;
  let rejectDeviceLoss;
  const deviceLost = new Promise((_, reject) => { rejectDeviceLoss = reject; });
  const handleEnded = () => {
    if (preparing) {
      rejectDeviceLoss(new Error(errorText.disconnected));
    } else {
      void close();
      onEnded?.();
    }
  };

  const stopTracks = mediaStream => {
    for (const track of mediaStream?.getTracks() ?? []) {
      try { track.stop(); } catch { /* Continue releasing the other tracks. */ }
    }
  };
  const disconnectNodes = () => {
    for (const element of [source, node, gain]) {
      try { element?.disconnect(); } catch { /* The node is already disconnected. */ }
    }
  };
  const release = async () => {
    for (const track of tracks) track.removeEventListener('ended', handleEnded);
    tracks = [];
    disconnectNodes();
    stopTracks(stream);
    if (context) {
      try { await context.close(); } catch { /* The context is already closed. */ }
    }
    context = null;
    stream = null;
    source = null;
    node = null;
    gain = null;
  };
  const requireLive = () => {
    if (signal?.aborted) throw new Error(errorText.canceled);
  };
  let onAbort;
  const aborted = signal && new Promise((_, reject) => {
    onAbort = () => reject(new Error(errorText.canceled));
    signal.addEventListener('abort', onAbort, { once: true });
  });
  const interruptible = promise => Promise.race(aborted ? [promise, deviceLost, aborted] : [promise, deviceLost]);

  try {
    // Permission prompts cannot be interrupted by the page. Stop any stream
    // delivered after cancellation or timeout even if the caller has moved on.
    let permissionExpired = false;
    let permissionTimer;
    const timeout = new Promise((_, reject) => {
      permissionTimer = setTimeout(() => {
        permissionExpired = true;
        reject(new Error(errorText.timeout));
      }, PERMISSION_TIMEOUT_MS);
    });
    try {
      const request = mediaDevices.getUserMedia({ audio: { channelCount: 1 }, video: false }).then(acquired => {
        if (permissionExpired || signal?.aborted) stopTracks(acquired);
        else stream = acquired;
      });
      await interruptible(Promise.race([request, timeout]));
    } finally {
      clearTimeout(permissionTimer);
    }
    requireLive();
    tracks = stream.getTracks();
    for (const track of tracks) track.addEventListener('ended', handleEnded);
    if (tracks.length === 0 || tracks.some(track => track.readyState === 'ended')) {
      throw new Error(errorText.disconnected);
    }
    try {
      context = new AudioContextConstructor({ sampleRate: TARGET_SAMPLE_RATE });
    } catch (error) {
      if (error?.name !== 'NotSupportedError') throw error;
      context = new AudioContextConstructor();
    }
    if (![TARGET_SAMPLE_RATE, 44100, 48000].includes(context.sampleRate)) throw new Error(errorText.sampleRate);
    await interruptible(context.audioWorklet.addModule(WORKLET_URL));
    requireLive();
    await interruptible(context.resume());
    requireLive();
    source = context.createMediaStreamSource(stream);
    node = new WorkletNodeConstructor(context, WORKLET_PROCESSOR, {
      numberOfInputs: 1,
      numberOfOutputs: 1,
      outputChannelCount: [1],
      channelCount: 1,
      channelCountMode: 'explicit',
    });
    gain = context.createGain();
    gain.gain.value = 0;
  } catch (error) {
    await release();
    throw signal?.aborted ? new Error(errorText.canceled) : sanitized(error);
  } finally {
    preparing = false;
    if (onAbort) signal.removeEventListener('abort', onAbort);
  }

  let started = false;
  let closed = false;
  let closePromise = null;

  const close = () => {
    if (closePromise) return closePromise;
    closed = true;
    closePromise = release();
    return closePromise;
  };

  const start = () => {
    if (started || closed) return false;
    try {
      source.connect(node);
      node.connect(gain);
      gain.connect(context.destination);
    } catch {
      void close();
      throw new Error(errorText.failed);
    }
    started = true;
    return true;
  };

  return { port: node.port, start, close };
}
