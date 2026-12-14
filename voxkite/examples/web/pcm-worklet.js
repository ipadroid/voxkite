import { createResampler } from './resample.mjs';

class VoxkitePCM16Processor extends AudioWorkletProcessor {
  constructor() {
    super();
    this.resampler = sampleRate === 44100 || sampleRate === 48000 ? createResampler(sampleRate) : null;
    this.pending = 0;
    this.count = 0;
    this.buffer = new ArrayBuffer(640);
    this.view = new DataView(this.buffer);
    this.ended = false;
    this.port.onmessage = event => {
      if (this.ended || !event.data) return;
      switch (event.data.type) {
        case 'ack':
          if (this.pending > 0) this.pending--;
          break;
        case 'stop':
          if (this.resampler && !this.writeSamples(this.resampler.flush())) return;
          if (this.count && !this.sendFrame()) return;
          this.ended = true;
          this.port.postMessage({ type: 'flushed' });
          break;
        case 'cancel':
          this.count = 0;
          this.ended = true;
          this.port.postMessage({ type: 'canceled' });
          break;
      }
    };
    if (sampleRate !== 16000 && !this.resampler) this.fail('SAMPLE_RATE');
  }

  fail(code) {
    this.ended = true;
    this.port.postMessage({ type: 'error', code });
  }

  sendFrame() {
    if (this.pending >= 8) {
      this.fail('BACKPRESSURE');
      return false;
    }
    const buffer = this.count === 320 ? this.buffer : this.buffer.slice(0, this.count * 2);
    this.port.postMessage({ type: 'pcm', buffer }, [buffer]);
    this.pending++;
    this.buffer = new ArrayBuffer(640);
    this.view = new DataView(this.buffer);
    this.count = 0;
    return true;
  }

  process(inputs) {
    if (this.ended) return false;
    const channels = inputs[0];
    if (!channels || channels.length === 0) return true;
    if (channels.length !== 1 || inputs.length > 1) {
      this.fail('CHANNELS');
      return false;
    }
    const samples = channels[0];
    for (const sample of samples) {
      if (!Number.isFinite(sample)) {
        this.fail('NON_FINITE');
        return false;
      }
    }
    return this.writeSamples(this.resampler ? this.resampler.process(samples) : samples);
  }

  writeSamples(samples) {
    for (const sample of samples) {
      const scaled = Math.max(-1, Math.min(1, sample)) * 32768;
      const rounded = scaled < 0 ? -Math.round(-scaled) : Math.round(scaled);
      this.view.setInt16(this.count * 2, Math.max(-32768, Math.min(32767, rounded)), true);
      this.count++;
      if (this.count === 320 && !this.sendFrame()) return false;
    }
    return true;
  }
}

registerProcessor('voxkite-pcm16', VoxkitePCM16Processor);
