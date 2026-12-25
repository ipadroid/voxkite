# VoxKite

[中文](README.md) · [Website](https://voxkite.pages.dev/en) · [User Guide](USER_GUIDE.en.md) · [Install and verify](https://voxkite.pages.dev/en/docs/getting-started)

VoxKite is a local-first speech workbench and Go runtime. On macOS it offers shortcut-based dictation, live captions, audio/video transcription, and on-device read aloud with WAV export. Models are installed as needed. With compatible models ready, local recognition and synthesis do not upload audio or text.

- Use **Home → Try dictation** to test in the app. Enable system permissions only when you need dictation into another app.
- Use **Transcription** to add local media. Export TXT, or SRT/WebVTT if the result has timestamps.
- Use **Read Aloud** to preview speech and export WAV.
- Separate the downloaded model store from models loaded into memory. **Fast Correction** does not use a language model; Smart Correction and Smart Rewrite require a suitable configured model.
- CLI and local HTTP integrations are covered by the [runtime handbook (Chinese)](voxkite/docs/USER-GUIDE.md). Native, mock, and optional remote configurations are not interchangeable.

## Build the desktop app

The verified scope of the guide is Intel macOS. Check release notes for the package’s architecture and minimum OS version. For source builds, obtain access to this repository; install the Xcode Command Line Tools, the Go version from the project modules, and Node.js with pnpm.

```sh
bash voxkite/apps/desktop/build/package-macos.sh
```

For project checks, use `make check`. The [website](website/README.md) uses a separate Next.js + Fumadocs static build.

## License

Project-owned source code is licensed under [Apache-2.0](LICENSE). Third-party dependencies and assets retain their own terms. Model weights, brand marks, and product screenshots are not covered by the source-code license. See [Third-party notices](THIRD_PARTY_NOTICES.md).
