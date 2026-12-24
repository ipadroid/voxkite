# VoxKite User Guide

VoxKite is a local speech workbench for macOS and a runtime you can reach through the CLI or local HTTP API.

![VoxKite 2.0 Home, with quick access to dictation, captions, file transcription, and read aloud (Chinese interface)](website/public/screenshots/voxkite-home.webp)

Initial model downloads normally require a connection. Local transcription and speech synthesis do not require uploads once models are ready. Dictation history is off by default; when enabled, it stores text, not original recordings.

## Get started

### Install the desktop app

1. If you received an app package, check the macOS and architecture requirements first. If no package fits and you have repository access, build from source below.
2. Unpack a trusted release, move Voxkite.app to Applications, and open it.
3. Open Models, review the licenses, and install the models needed for speech recognition and pause detection. Then choose **Try dictation** on Home. This trial stays inside VoxKite.
4. Allow microphone access when macOS asks. Once text appears, follow [System dictation](https://voxkite.pages.dev/en/docs/dictation) to configure shortcuts and delivery to other apps.

### Build from source

You need access to the repository, Xcode Command Line Tools, the Go version specified by the project modules, and Node.js with pnpm. Run from the repository root. Packaging writes Voxkite.app to a temporary output directory; it does not replace your installed app.

```sh
git clone https://github.com/ipadroid/voxkite.git
cd voxkite
xcode-select --install  # Only if the Command Line Tools are missing
bash voxkite/apps/desktop/build/package-macos.sh
```

Follow signing, notarization, and install instructions for the build you chose. Do not add security exceptions for unverified packages. Package versions and on-screen labels can differ; trust the build that is actually installed.

## System dictation

## Try it on Home first

**Home → Try dictation** tests recording and recognition inside VoxKite. For input into other apps, follow its guidance in **System Settings → Privacy & Security** to grant the necessary Microphone, Accessibility, and Input Monitoring permissions. Only grant access to the intended app, then retry.

### Hold to speak or toggle recording

![Hold-to-talk and toggle recording shortcuts](website/public/screenshots/dictation-en.webp)

*In Dictation, configure the shortcuts for hold-to-talk and toggle recording separately. (Current desktop UI, demo data.)*

Configure the two shortcuts separately in Dictation: one to hold while recording and release to finish, and one to press once to start and again to stop. Check your current key bindings rather than assuming the defaults. VoxKite verifies the original destination before delivery. If you switch focus, do not assume text was pasted; copy the last result and paste it manually.

### Pick a text mode

- **Keep original**: preserve the recognized text.
- **Fast Correction**: apply local text rules without invoking a language model.
- **Smart Correction / Smart Rewrite**: process the completed result with the chosen text model. Review terms, paths, numbers, and negations before using rewritten text.

Use the personal dictionary for recurring names and terms. Dictation history is off by default; enable it only when you want to retain text.

## Transcription and captions

## Transcribe existing files

![File transcription queue with transcript, timestamps, and caption exports](website/public/screenshots/transcription-en.webp)

*In Transcription → Files, add your media, then select a completed file. (Current desktop UI, demo data.)*

1. Open **Transcription → File transcription**. Set the language, model, and text mode. These choices apply to new files, not microphone recordings.
2. Drag files into the queue or use the add button. The current UI accepts WAV, MP3, M4A, FLAC, OGG, AAC, MP4, MOV, and WEBM, up to 500 MiB per file.
3. Wait for decoding and recognition. Review the original and processed text, edit if needed, then copy or export TXT. SRT and WebVTT are available when timestamps exist. Captions keep the original transcript's timestamps; edits are not retimed automatically.
4. Retry failed items. Save any unsaved draft before clearing completed jobs.

![Original transcript with timestamps and SRT/WebVTT export buttons](website/public/screenshots/transcription-result-en.webp)

*Select a file with timestamps, then use the results panel to view the original transcript and export SRT or WebVTT. (Current desktop UI, demo data.)*

### Live recording and floating captions

![Live captions entry point on the microphone recording view](website/public/screenshots/captions-en.webp)

*Open Transcription → Live recording and choose Floating captions to start caption mode. (Current desktop UI, demo data.)*

Open **Transcription → Live recording** and select an input device, language, and compatible model. True-streaming caption models are selected separately from offline file-transcription models. Interim results can change as the recognizer gets more context.

## Read aloud

![Read Aloud text, voice, and speed controls](website/public/screenshots/read-aloud-en.webp)

*Paste text, choose a voice and speed, then use Synthesize & Play. Export when you need a reusable audio file. (Current desktop UI, demo data.)*

1. In Models, install a speech synthesis model that supports your text, such as Kokoro.
2. Open **Read Aloud**, paste or type text, and pick a language, voice, and speed. Availability depends on the installed model.
3. Choose **Synthesize & Play**. Regenerate after editing text or changing the voice or speed. Use **Export WAV** to save the result.
4. If audio is silent, check the output device and system volume. Some playback results are not retained in a replay cache; generate them again when necessary.

If vowel or word pronunciation is unusual at reduced speed, compare it at normal speed first, then try another voice or model.

## Manage models

![Model library with capability, installation, and residency states](website/public/screenshots/models-en.webp)

*Expand the model guide to compare recommended, installed, loaded, and missing models by task. (Current desktop UI, demo data.)*

Filter the model library by capability. Review the license before an initial download. An installed model need not already be loaded: it can load on first use, or manually where the UI offers that action. Releasing idle memory keeps the downloaded files on disk.

| Task | Example model or family |
| --- | --- |
| Offline transcription and dictation | SenseVoice Small INT8, with Silero VAD where required |
| Live captions | Streaming Zipformer; check caption compatibility in your catalogue |
| Read aloud | Kokoro 82M; languages and voices depend on the selected model |
| Smart correction or rewrite | A configured local text model; Fast Correction does not need an LLM |
| Semantic vectors | A compatible embedding model through the CLI or local service |

The bundled catalogue depends on app version. Use it for size, license, checksums, and compatibility. If an installed model is unavailable, refresh, check the model directory and local service, and avoid deleting and reinstalling everything as a first step. For offline import, check `voxkite models --help` for your build.

## CLI and local API

Build the CLI and worker from the repository root. Use the `native` build for actual local speech recognition; a mock build does not measure recognition accuracy.

```sh
mkdir -p "$HOME/.local/bin"
CGO_ENABLED=1 go -C voxkite build -p 2 -tags native -o "$HOME/.local/bin/" ./cmd/voxkite ./cmd/voxkite-worker
"$HOME/.local/bin/voxkite" version
"$HOME/.local/bin/voxkite" --help
```

Pass your model catalogue and model store to `models verify` or `doctor` to check the installation. For HTTP integrations, use `serve --host 127.0.0.1` and keep it on the loopback interface. Use the required inference token; do not put it in client-side code, logs, or screenshots.

- `/healthz`: reports whether the process is alive.
- `/readyz`: reports whether it can serve requests. Process liveness does not imply model readiness.
- Find audio, text, and vector request examples in the [runtime handbook (Chinese)](https://github.com/ipadroid/voxkite/blob/main/voxkite/docs/USER-GUIDE.md). Repository access is required.

## Troubleshooting

| Symptom | Check first |
| --- | --- |
| No recording waveform | Check Microphone permission, the selected input device, and input level. Try dictation on Home to isolate other apps. |
| Transcription appears, but nothing reaches another app | Check Accessibility and Input Monitoring. Confirm the target still has focus; try copying the last result. |
| Model download or verification fails | Check whether the catalogue's source is reachable and the model directory is writable with enough space. Do not disable HTTPS or file verification. |
| A downloaded model is unavailable | Check capability compatibility, whether the model is loaded, and the local service status. |
| Wrong language or missing punctuation | Check the chosen recognition language and model. Review raw output before applying text processing. |
| SRT / WebVTT is unavailable | The result may not have timestamps. Export TXT instead. |

When reporting a problem, include the app build, macOS version, CPU architecture, model, and minimal steps. Remove tokens, personal paths, private recordings, and private transcript text.
