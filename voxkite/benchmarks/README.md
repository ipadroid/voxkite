# Native benchmark collector

On macOS amd64, provide the existing local SenseVoice and Silero VAD model cache and the existing English fixture. The collectors use one inference thread and short sampling windows. Set `VOXKITE_MODEL_CACHE` if the models are not in the default cache. Install the Go toolchain and dependencies in the local cache beforehand; this command disables Go proxy access and toolchain downloads and does not download models.

```sh
python3 voxkite/scripts/collect-native-benchmarks.py --samples 3 > report.json
```

The command works from any working directory when invoked by its script path. `--samples` defaults to 3 and accepts decimal integers from 1 to 200. Each of the first three collectors receives that count; active and idle resources each use their own fixed window. Five separate `go test -json -count=1 -timeout=30m -tags native ./benchmarks -run '^<test name>$'` processes run in order, with cold first. Only the corresponding collector enable variable is set for each process; `VOXKITE_BENCH_WARM_REPORT=1` is fixed. Existing path settings are inherited; `GOPROXY=off` and `GOTOOLCHAIN=local` enforce local Go resources.

On success stdout contains one JSON array of five original report objects, each paired with its collector name. A failure, skip, missing test, or invalid or duplicate report produces a nonzero exit and a collector-specific diagnostic on stderr, with no stdout report. Check the diagnostic for missing models, fixtures, native libraries or Go dependencies. Do not use a failed run as a baseline.

Metrics and windows are independent and must not be combined. This short collection does not establish the full hardware or Worker matrix, threshold conclusions, or long-duration behavior; those belong to subsequent work. Keep generated reports and models out of git.

For the independent five-second warm decode collector, select its exact test name directly (it is not part of the script above):

```sh
cd voxkite
VOXKITE_BENCH_DECODE_5S_SAMPLES=3 VOXKITE_BENCH_DECODE_5S_THREADS=2 \
  VOXKITE_BENCH_WARM_REPORT=1 go test -tags native ./benchmarks \
  -run '^TestCollectSenseVoiceWarmDecode5s$' -count=1 -v
```

The sample count enables collection and must be a decimal integer from 1 to 200. Threads defaults to 1 and accepts only `1`, `2`, or `4`. The collector checks the frozen model and reads its existing English `test_wavs/en.wav`, then uses the first 80,000 samples of its 16 kHz mono float32 buffer without resampling or padding. It checks every transcription is nonempty without printing the text. The original collector and script retain their 7,152 ms input and single thread. A short run is a smoke test, not a capacity conclusion; the full repeated matrix is specified in the design benchmark.

For a separate paced long-session collection on macOS amd64, run one duration at a time with the same local model cache and English fixture:

```sh
cd voxkite
VOXKITE_BENCH_LONG_SESSION_SECONDS=30 VOXKITE_BENCH_LONG_SESSION_SAMPLES=1 \
  GOPROXY=off GOTOOLCHAIN=local go test -tags native ./benchmarks \
  -run '^TestCollectEmbeddedPacedLongSessions$' -count=1 -timeout=20m -v
```

The duration variable explicitly enables collection and accepts a plain decimal integer from 30 to 600 seconds (digits only, no sign, no whitespace and no leading zero); the sample count defaults to 1 and accepts 1–20. The collector verifies the PCM payload against the locked English WAV. Each ten-second block contains the complete 7,152 ms fixture followed by silence. Frames are paced at 100 ms intervals; one short session warms the model and is excluded. The single `benchmark_run=` JSON line reports the selected input duration and warm `finish_ms` and `rtf_session` samples. Run each duration separately without other benchmarks running. The default `go test` timeout is 10 minutes, which is shorter than the finish budget of one measured session at the longest accepted duration (600 seconds plus a two-minute grace), so pass a `-timeout` that covers the warmup session plus every measured session; `-timeout=20m` covers 600 seconds with one sample. A one-sample run is only a collection smoke test: it does not establish Worker behavior, long-term RSS, a silent-drop capacity threshold, or the full benchmark matrix. Keep reports, models, and audio out of git.

### Offline keyword quality baseline

Run the BM25 baseline against a locked quality dataset directory containing
`manifest.json` and its six SHA-256-verified JSONL files:

```sh
VOXKITE_EMBED_QUALITY_DATASET=/path/to/locked-dataset \
VOXKITE_EMBED_QUALITY_STRICT=1 GOPROXY=off \
  go -C voxkite test ./benchmarks -run '^TestCollectEmbeddingKeywordQuality$' -v -count=1
```

A successful run prints one `embedding_keyword_report=` JSON line. It contains
`bm25-v1`, the manifest version and file hashes, and query macro averages for
both partitions overall and by domain and language. Each partition has an
independent index; labels are sorted and query sums follow dataset order. The
report contains no query text, document text, relevance judgments, cleanup
samples, machine paths, or timestamps, and writes no output file. No model is
loaded or downloaded.

Without a configured directory the default mode (`VOXKITE_EMBED_QUALITY_STRICT`
unset or `0`) skips explicitly; strict mode (`1`) fails. Only `0` and `1` are
accepted when set. An explicitly empty directory, missing files, and invalid
data fail in either mode. Strict mode checks data availability and validity
only; sample counts, label review, licensing and model quality thresholds are
outside this baseline's scope. Test fixtures are synthetic and temporary.

### Local Parakeet and SenseVoice quality collector

This opt-in native test uses one local dataset and runs the two models serially,
with CPU and one inference thread for both ASR and Silero VAD. Supply all four
explicit directories; missing or invalid inputs fail once opted in. No model or
corpus is downloaded. For example, from the repository root:

```sh
VOXKITE_PARAKEET_QUALITY=1 \
VOXKITE_QUALITY_DATASET=/local/dataset \
VOXKITE_PARAKEET_DIR=/local/parakeet \
VOXKITE_SENSEVOICE_DIR=/local/sensevoice \
VOXKITE_SILERO_DIR=/local/silero \
GOPROXY=off GOTOOLCHAIN=local go test -C voxkite -p 1 -tags native ./benchmarks -run '^TestParakeetQualityNative$' -count=1 -v
```

The dataset directory contains `manifest.json` with `version: 1` and a
nonempty `samples` array. Each sample requires a unique `id`, lowercase
2–3 letter `language`, `length_group` (`word`, `short`, or `long`),
`reference`, `source`, `license`, a basename `audio` ending in `.wav`, and
its hexadecimal `sha256`. WAVs are PCM16 and are rechecked against their hash
when read. The word group requires a single normalized reference word. Source
and license are provenance supplied by the dataset owner, not a license audit.
Results are aggregate statistics by model, language, and length; unsupported
languages require both a typed unsupported error and absence from the model's
capabilities. Other errors fail the test and are reported by code only. Empty
successful raw transcripts are scored normally. A synthetic smoke run does not
establish real-corpus quality or license eligibility.

在 macOS 可用 `python3 voxkite/experiments/asr/make_synthetic_dataset.py <new-directory>`
生成 20 条英文、西班牙文、法文和德文测试录音，覆盖单词、短句和长句。生成器需要系统对应语音
与 ffmpeg，输出原生评分入口所需的 `manifest.json`、带参考文本和音频哈希的 `samples.jsonl`
以及 16 kHz PCM16 WAV。将该目录传给 `VOXKITE_QUALITY_DATASET` 可复验真实模型调用、
分组评分和不支持语言的错误计数。合成录音适用于回归检查，正式质量判定需要人工审核的真实录音。
