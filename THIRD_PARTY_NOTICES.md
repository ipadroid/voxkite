# Third-party notices

The Git repository does not vendor the dependency packages or native libraries listed below. The Go module manifests and checksums, the desktop frontend lockfile and documentation-site lockfile select separate dependencies under their own licenses. The root Apache-2.0 license makes no change to those terms.

The up-front inventory below is not a binary release SBOM. Selected exact-version notices, where available, are preserved in [third_party/licenses](third_party/licenses). License files in that directory retain their own terms.

- Go runtime dependencies: [coder/websocket](https://github.com/coder/websocket), [malgo/miniaudio](https://github.com/gen2brain/malgo), [sherpa-onnx Go](https://github.com/k2-fsa/sherpa-onnx-go), [golang.org/x/sys](https://go.googlesource.com/sys), and [yaml.v3](https://github.com/go-yaml/yaml).
- Desktop shell: [Wails](https://github.com/wailsapp/wails) and dependencies in `voxkite/apps/desktop/go.mod`; desktop packages are locked in `voxkite/apps/desktop/frontend/pnpm-lock.yaml`.
- Documentation site: packages are locked in `website/package-lock.json`, including Fumadocs, Next.js, React, Tailwind CSS and Lucide. These are dependencies, not relicensed components.
- [ONNX Runtime](https://github.com/microsoft/onnxruntime) can be present transitively in native sherpa-onnx distributions. [llama.cpp](https://github.com/ggml-org/llama.cpp) and [FFmpeg](https://ffmpeg.org/legal.html) are optional external runtimes/tools, not included here. Before publishing any app archive, inventory the exact contents and collect applicable license/NOTICE files and any other obligations for that build; FFmpeg terms depend on its build configuration.
- `voxkite/models/catalog.json` contains descriptive metadata and upstream references, not model bytes or a license grant. Verify each exact upstream package and companion (including test audio/data) before offering mirrors or binaries. Unknown or catalog-restricted entries are not approved for redistribution by this repository.
- The VoxKite name identifies the software; trademark rights are not granted. Product artwork, screenshots and brand logos are excluded from the source-code license.

- The macOS Intel application copies the sherpa-onnx v2.0.3 C/C++ libraries and ONNX Runtime 1.28.2. See [native source and license inventory](third_party/voxkite-native-v2.0.3/SOURCES.tsv) and the corresponding Eigen source instructions. The public archive does not contain model weights, recorded clips, datasets, FFmpeg, or llama.cpp.
