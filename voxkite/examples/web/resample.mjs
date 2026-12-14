const OUTPUT_RATE = 16000;
const HALF = 48;
const TAPS = HALF * 2;
const PHASES = 1024;
const HISTORY = 128;

// Each phase uses a normalized Blackman-windowed sinc with a 7 kHz cutoff.
function makeKernel(rate) {
  const kernel = new Float64Array(PHASES * TAPS);
  const cutoff = 7000 / rate;
  for (let phase = 0; phase < PHASES; phase++) {
    const fraction = phase / PHASES;
    let sum = 0;
    for (let tap = 0; tap < TAPS; tap++) {
      const distance = tap - (HALF - 1) - fraction;
      const x = 2 * cutoff * distance;
      const sinc = x === 0 ? 1 : Math.sin(Math.PI * x) / (Math.PI * x);
      const window = 0.42 + 0.5 * Math.cos(Math.PI * distance / HALF) +
        0.08 * Math.cos(2 * Math.PI * distance / HALF);
      const value = Math.abs(distance) < HALF ? 2 * cutoff * sinc * window : 0;
      kernel[phase * TAPS + tap] = value;
      sum += value;
    }
    for (let tap = 0; tap < TAPS; tap++) kernel[phase * TAPS + tap] /= sum;
  }
  return kernel;
}

export function createResampler(inputRate) {
  if (inputRate !== 44100 && inputRate !== 48000) {
    throw new RangeError('input rate must be 44100 or 48000 Hz');
  }
  const kernel = makeKernel(inputRate);
  const history = new Float32Array(HISTORY);
  let received = 0;
  let position = 0;
  let ended = false;

  function sample() {
    const center = Math.floor(position / OUTPUT_RATE);
    const phase = Math.floor((position % OUTPUT_RATE) * PHASES / OUTPUT_RATE);
    let value = 0;
    for (let tap = 0; tap < TAPS; tap++) {
      const index = center + tap - (HALF - 1);
      if (index >= 0 && index < received) {
        value += history[index % HISTORY] * kernel[phase * TAPS + tap];
      }
    }
    position += inputRate;
    return value;
  }

  return {
    process(input) {
      if (!(input instanceof Float32Array)) throw new TypeError('input must be a Float32Array');
      if (ended) return new Float32Array(0);
      const output = [];
      for (let i = 0; i < input.length; i++) {
        history[received % HISTORY] = input[i];
        received++;
        while (Math.floor(position / OUTPUT_RATE) + HALF < received &&
               position / inputRate < Math.floor(received * OUTPUT_RATE / inputRate)) {
          output.push(sample());
        }
      }
      return Float32Array.from(output);
    },
    flush() {
      if (ended) return new Float32Array(0);
      ended = true;
      const output = [];
      const count = Math.floor(received * OUTPUT_RATE / inputRate);
      while (position / inputRate < count) output.push(sample());
      return Float32Array.from(output);
    },
  };
}
