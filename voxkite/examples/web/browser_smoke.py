#!/usr/bin/env python3
"""Opt-in local synthetic-audio smoke: python3 examples/web/browser_smoke.py --run.

Requires installed Python Playwright, Go, and local Google Chrome. No downloads,
physical microphone, permission prompt, or existing browser profile are used.
"""
import argparse
import importlib.metadata
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time

MODULE = Path(__file__).resolve().parents[2]
CHROME = Path('/Applications/Google Chrome.app/Contents/MacOS/Google Chrome')
GO_MAIN = r'''package main
import (
 "fmt"
 "net"
 "net/http"
 "os"
 webdemo "github.com/ipadroid/voxkite/examples/web"
)
func main() {
 listener, err := net.Listen("tcp", "127.0.0.1:0")
 if err != nil { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
 if err = os.WriteFile(os.Args[1], []byte(listener.Addr().String()), 0600); err != nil { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
 if err = http.Serve(listener, webdemo.Handler()); err != nil { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
}
'''

AUDIO_TEST = r'''async rate => {
  const ctx = new AudioContext({sampleRate: rate});
  try {
    if (ctx.sampleRate !== rate) throw Error(`requested ${rate}, got ${ctx.sampleRate}`);
    await ctx.audioWorklet.addModule('/demo/pcm-worklet.js');
    const source = new ConstantSourceNode(ctx, {offset: 0.5});
    const node = new AudioWorkletNode(ctx, 'voxkite-pcm16', {
      numberOfInputs: 1, numberOfOutputs: 1, outputChannelCount: [1],
      channelCount: 1, channelCountMode: 'explicit'
    });
    const mute = new GainNode(ctx, {gain: 0});
    const messages = [];
    let resolveFirst, resolveDone, rejectDone;
    const first = new Promise(resolve => { resolveFirst = resolve; });
    const done = new Promise((resolve, reject) => { resolveDone = resolve; rejectDone = reject; });
    node.port.onmessage = ({data}) => {
      if (data.type === 'error') { rejectDone(Error(`worklet: ${data.code}`)); return; }
      if (data.type === 'pcm') {
        const view = new DataView(data.buffer);
        const values = Array.from({length: view.byteLength / 2}, (_, i) => view.getInt16(i * 2, true));
        messages.push({type: 'pcm', bytes: view.byteLength, values});
        node.port.postMessage({type: 'ack'});
        if (messages.length === 5) resolveFirst();
      } else {
        messages.push({type: data.type});
        if (data.type === 'flushed') resolveDone();
      }
    };
    source.connect(node).connect(mute).connect(ctx.destination);
    const startedAt = ctx.currentTime;
    source.start();
    await ctx.resume();
    await Promise.race([first, done.then(() => { throw Error('flushed before PCM'); })]);
    await new Promise(resolve => setTimeout(resolve, 7));
    node.port.postMessage({type: 'stop'});
    await done;
    source.stop();
    if (messages.at(-1).type !== 'flushed') throw Error('missing flushed');
    const frames = messages.slice(0, -1);
    if (frames.length < 2 || frames.some(f => f.type !== 'pcm')) throw Error('missing PCM frames');
    if (frames.slice(0, -1).some(f => f.bytes !== 640)) throw Error('invalid full frame size');
    const tail = frames.at(-1);
    if (tail.bytes <= 0 || tail.bytes >= 640 || tail.bytes % 2) throw Error(`invalid tail: ${tail.bytes}`);
    const values = frames.flatMap(f => f.values);
    const elapsed = ctx.currentTime - startedAt;
    const outputRate = values.length / elapsed;
    if (outputRate < 12000 || outputRate > 20000) throw Error(`unexpected output rate: ${outputRate}`);
    if (!values.some(v => v > 10000 && v < 20000)) throw Error('no positive PCM16LE signal');
    if (values.some(v => v < -1000 || v > 20000)) throw Error('unexpected PCM16LE samples');
    return {rate: ctx.sampleRate, frames: frames.length, tailBytes: tail.bytes,
            positiveSamples: values.filter(v => v > 10000).length, estimatedOutputRate: Math.round(outputRate), order: 'pcm tail -> flushed'};
  } finally { await ctx.close(); }
}'''

LATE_TEST = r'''async () => {
  const {prepareMicrophone} = await import('/demo/microphone.mjs');
  const sourceContext = new AudioContext();
  const source = new ConstantSourceNode(sourceContext, {offset: 0.5});
  const destination = sourceContext.createMediaStreamDestination();
  source.connect(destination); source.start();
  const track = destination.stream.getAudioTracks()[0];
  const original = navigator.mediaDevices.getUserMedia;
  let deliver;
  navigator.mediaDevices.getUserMedia = () => new Promise(resolve => { deliver = resolve; });
  try {
    const controller = new AbortController();
    const pending = prepareMicrophone({signal: controller.signal});
    if (!deliver) throw Error('simulated request not made');
    controller.abort();
    let reason = '';
    try { await pending; throw Error('unexpected success'); } catch (error) { reason = error.message; }
    if (reason !== 'Microphone capture was canceled') throw Error(`unexpected rejection: ${reason}`);
    deliver(destination.stream);
    await new Promise(resolve => setTimeout(resolve, 50));
    if (track.readyState !== 'ended') throw Error(`late track not stopped: ${track.readyState}`);
    return {permission: 'simulated delayed getUserMedia', input: 'synthetic', track: track.readyState};
  } finally {
    navigator.mediaDevices.getUserMedia = original;
    track.stop(); source.stop(); await sourceContext.close();
  }
}'''


TIMEOUT_TEST = r'''async () => {
  const {prepareMicrophone} = await import('/demo/microphone.mjs');
  const ctx = new AudioContext();
  const source = new ConstantSourceNode(ctx, {offset: 0.5});
  const destination = ctx.createMediaStreamDestination();
  source.connect(destination); source.start();
  const track = destination.stream.getAudioTracks()[0];
  const original = navigator.mediaDevices.getUserMedia;
  let deliver;
  navigator.mediaDevices.getUserMedia = () => new Promise(resolve => { deliver = resolve; });
  try {
    const started = performance.now();
    const pending = prepareMicrophone();
    if (!deliver) throw Error('simulated request not made');
    let reason = '';
    try { await pending; throw Error('unexpected success'); } catch (error) { reason = error.message; }
    const elapsed = performance.now() - started;
    if (reason !== 'Microphone permission timed out') throw Error(`unexpected rejection: ${reason}`);
    if (elapsed < 14900 || elapsed > 19000) throw Error(`unexpected timeout: ${elapsed}ms`);
    deliver(destination.stream);
    await new Promise(resolve => setTimeout(resolve, 50));
    if (track.readyState !== 'ended') throw Error(`late track not stopped: ${track.readyState}`);
    return {reason, elapsedMs: Math.round(elapsed), track: track.readyState};
  } finally {
    navigator.mediaDevices.getUserMedia = original;
    track.stop(); source.stop(); await ctx.close();
  }
}'''

FALLBACK_TEST = r'''async () => {
  const {prepareMicrophone} = await import('/demo/microphone.mjs');
  const NativeAudioContext = globalThis.AudioContext;
  const sourceContext = new NativeAudioContext({sampleRate: 48000});
  const source = new ConstantSourceNode(sourceContext, {offset: 0.5});
  const destination = sourceContext.createMediaStreamDestination();
  source.connect(destination); source.start();
  await sourceContext.resume();
  const track = destination.stream.getAudioTracks()[0];
  const originalGetUserMedia = navigator.mediaDevices.getUserMedia;
  let attempts = 0, captureContext, capture;
  navigator.mediaDevices.getUserMedia = async () => destination.stream;
  globalThis.AudioContext = function(options) {
    attempts++;
    if (attempts === 1 && options?.sampleRate === 16000)
      throw new DOMException('simulated unsupported rate', 'NotSupportedError');
    if (attempts !== 2 || options !== undefined) throw Error('unexpected AudioContext retry');
    captureContext = new NativeAudioContext();
    return captureContext;
  };
  try {
    capture = await prepareMicrophone();
    if (attempts !== 2 || ![44100, 48000].includes(captureContext.sampleRate))
      throw Error(`unexpected fallback: ${attempts}, ${captureContext?.sampleRate}`);
    const frames = [];
    let resolveFirst, resolveFlushed, rejectFlushed;
    const first = new Promise(resolve => { resolveFirst = resolve; });
    const flushed = new Promise((resolve, reject) => { resolveFlushed = resolve; rejectFlushed = reject; });
    capture.port.onmessage = ({data}) => {
      if (data.type === 'error') { rejectFlushed(Error(`worklet: ${data.code}`)); return; }
      if (data.type === 'pcm') {
        const view = new DataView(data.buffer);
        const values = Array.from({length: view.byteLength / 2}, (_, i) => view.getInt16(i * 2, true));
        frames.push({bytes: view.byteLength, values});
        capture.port.postMessage({type: 'ack'});
        if (frames.length === 5) resolveFirst();
      } else if (data.type === 'flushed') resolveFlushed();
    };
    if (!capture.start()) throw Error('capture did not start');
    await Promise.race([first, flushed.then(() => { throw Error('flushed before PCM'); })]);
    await new Promise(resolve => setTimeout(resolve, 7));
    capture.port.postMessage({type: 'stop'});
    await flushed;
    const tail = frames.at(-1);
    if (frames.length < 5 || frames.slice(0, -1).some(f => f.bytes !== 640) ||
        !tail || tail.bytes <= 0 || tail.bytes >= 640 || tail.bytes % 2)
      throw Error(`invalid frames or tail: ${frames.map(f => f.bytes)}`);
    const values = frames.flatMap(f => f.values);
    if (values.filter(v => v > 10000 && v < 20000).length < 1000 ||
        values.some(v => v < -1000 || v > 20000)) throw Error('unstable PCM signal');
    await capture.close();
    if (track.readyState !== 'ended' || captureContext.state !== 'closed')
      throw Error(`resources not released: ${track.readyState}, ${captureContext.state}`);
    return {attempts, rate: captureContext.sampleRate, frames: frames.length,
            tailBytes: tail.bytes, track: track.readyState, context: captureContext.state};
  } finally {
    navigator.mediaDevices.getUserMedia = originalGetUserMedia;
    globalThis.AudioContext = NativeAudioContext;
    if (capture) await capture.close();
    track.stop(); source.stop(); await sourceContext.close();
  }
}'''


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--run', action='store_true', help='opt in to local browser smoke')
    args = parser.parse_args()
    if not args.run:
        parser.print_help()
        return 0
    if not shutil.which('go') or not CHROME.is_file():
        raise RuntimeError(f'Go and Chrome at {CHROME} are required')
    try:
        from playwright.sync_api import sync_playwright
        version = importlib.metadata.version('playwright')
    except ImportError as exc:
        raise RuntimeError('Python Playwright is required; install separately, no downloads are performed') from exc
    print('Playwright', version, flush=True)
    with tempfile.TemporaryDirectory(prefix='voxkite-browser-smoke-') as tmp:
        root = Path(tmp)
        (root / 'main.go').write_text(GO_MAIN)
        binary = root / 'server'
        subprocess.run(['go', 'build', '-o', str(binary), str(root / 'main.go')], cwd=MODULE,
                       check=True, timeout=90, env={**os.environ, 'GOPROXY': 'off'})
        with (root / 'server.log').open('w+') as log:
            server = subprocess.Popen([str(binary), str(root / 'address')], stdout=log, stderr=log)
            try:
                deadline = time.monotonic() + 10
                while not (root / 'address').exists():
                    if server.poll() is not None or time.monotonic() >= deadline:
                        log.flush(); log.seek(0)
                        raise RuntimeError('local server failed to start: ' + log.read())
                    time.sleep(0.05)
                url = 'http://' + (root / 'address').read_text() + '/demo/'
                with sync_playwright() as playwright:
                    context = playwright.chromium.launch_persistent_context(
                        str(root / 'profile'), executable_path=str(CHROME), headless=True,
                        args=['--autoplay-policy=no-user-gesture-required'], timeout=15000)
                    try:
                        print(subprocess.check_output([str(CHROME), '--version'], text=True, timeout=10).strip(), flush=True)
                        page = context.new_page()
                        page.set_default_timeout(10000)
                        page.goto(url, wait_until='load', timeout=10000)
                        # Bound evaluate promises too, including AudioWorklet failures.
                        def evaluate(script, arg=None, timeout=10000):
                            return page.evaluate('''async ([source, arg]) => Promise.race([
                              (0, eval)(source)(arg),
                              new Promise((_, reject) => setTimeout(() => reject(Error('browser test timed out')), timeout))
                            ])'''.replace('[source, arg]', '[source, arg, timeout]'), [script, arg, timeout])
                        for rate in (44100, 48000):
                            print('PASS synthetic audio:', evaluate(AUDIO_TEST, rate), flush=True)
                        print('PASS simulated permission:', evaluate(LATE_TEST), flush=True)
                        print('PASS permission timeout:', evaluate(TIMEOUT_TEST, timeout=22000), flush=True)
                        print('PASS AudioContext fallback:', evaluate(FALLBACK_TEST), flush=True)
                    finally:
                        context.close()
            finally:
                server.terminate()
                try:
                    server.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    server.kill()
                    server.wait(timeout=5)
    return 0


if __name__ == '__main__':
    try:
        sys.exit(main())
    except (Exception, KeyboardInterrupt) as exc:
        print(f'browser smoke failed: {exc}', file=sys.stderr)
        sys.exit(1)
