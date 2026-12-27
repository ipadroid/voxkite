# Voxkite developer entry points. All Go commands run inside ./voxkite.
GO ?= go
MOD := voxkite

.PHONY: all build test test-race vet fmt fmt-check cgo0-check native-test check dictation-check transcription-check streaming-check clean

all: check

build:
	cd $(MOD) && $(GO) build ./...

test:
	cd $(MOD) && $(GO) test ./...

test-race:
	cd $(MOD) && $(GO) test -race ./...

vet:
	cd $(MOD) && $(GO) vet ./...

fmt:
	cd $(MOD) && gofmt -w .

fmt-check:
	@out="$$(cd $(MOD) && gofmt -l .)"; if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

# The product must build and test without CGO. Native code is isolated behind
# the "native" build tag.
cgo0-check:
	cd $(MOD) && CGO_ENABLED=0 $(GO) build ./... && CGO_ENABLED=0 $(GO) test ./...

# Native tests need real models. They are never part of `check`.
native-test:
	cd $(MOD) && $(GO) test -tags native ./providers/...
	@if [ -f $(MOD)/experiments/native-smoke/go.mod ]; then \
		cd $(MOD)/experiments/native-smoke && $(GO) test ./...; \
	fi

check: fmt-check vet cgo0-check test-race

# Explicit offline corpus check. Passing does not certify labels or licensing.
.PHONY: quality-preflight
quality-preflight:
	@set -eu; \
	dir="$${VOXKITE_EMBED_QUALITY_DATASET:-}"; \
	if [ -z "$$dir" ]; then echo "Set VOXKITE_EMBED_QUALITY_DATASET to a locked dataset directory" >&2; exit 1; fi; \
	case "$$dir" in /*) ;; *) dir="$$PWD/$$dir" ;; esac; \
	VOXKITE_EMBED_QUALITY_DATASET="$$dir" GOPROXY=off $(GO) -C $(MOD) test -count=1 -v \
		-run '^TestQualityDatasetPreflight$$' ./benchmarks

# Desktop is a separate module. Run only simulated capture and delivery here.
dictation-check:
	cd $(MOD) && $(GO) test -race -count=1 ./pkg/client ./server/ws \
		-run '^Test(ConfirmedAdmissionShortFrame|ConfirmedFeedQueuedContextCancellation|Admission|RealtimeDisconnectAndInvalidAudio)'
	cd $(MOD)/apps/desktop && $(GO) test -race -count=1 ./dictation ./preferences
	cd $(MOD)/apps/desktop && $(GO) test -race -count=1 ./audio ./services ./tests \
		-run '^Test(D11Drain|RingBuffer|ManagedCaptureStream|SpeechServiceRealtime|D03|BufferedSpeechAdmission|EarlyDictation|D06|DictationService|D07Snapshot|E2E_ContinuousDictation30Samples|D12PreviewHUD|D14|LearningService)'
	cd $(MOD)/apps/desktop/frontend && pnpm test tests/d14.spec.ts tests/defaultMode.spec.ts

# File transcription, model selection and subtitle exports. No native models required.
transcription-check:
	cd $(MOD)/apps/desktop && $(GO) test -race -count=1 ./services \
		-run 'TestSubtitle|TestBatch|TestD12_Subtitle|ModelDefaults|ASRModel|TestD03|TestVocab|RewriteProtection|TestRewriteGetCapabilities|TestApplyPerformance|TestPreferenceServiceSavePerformance'
	cd $(MOD)/apps/desktop/frontend && pnpm test tests/asr.spec.ts tests/d12.spec.ts

# Run the SDKs against the same pair of loopback servers and public speech sample.
# Requires VOXKITE_STREAMING_{EMBEDDED,WORKER}_{URL,TOKEN_FILE} and
# VOXKITE_STREAMING_WAV (absolute path, public mono 16 kHz PCM16, <= 10 s).
# Use cached packages only. Fixtures may appear in the SDK test output.
streaming-check:
	@set -eu; \
	: "$${VOXKITE_STREAMING_EMBEDDED_URL:?}" "$${VOXKITE_STREAMING_EMBEDDED_TOKEN_FILE:?}"; \
	: "$${VOXKITE_STREAMING_WORKER_URL:?}" "$${VOXKITE_STREAMING_WORKER_TOKEN_FILE:?}" "$${VOXKITE_STREAMING_WAV:?}"; \
	tmp=$$(mktemp -d); trap 'rm -rf "$$tmp"' EXIT; trap 'exit 1' HUP INT TERM; \
	sdk=$(MOD)/tests/compat; export GOPROXY=off; \
	uv venv --offline --python 3.11 -q "$$tmp/venv"; \
	py="$$tmp/venv/bin/python"; \
	uv pip install --offline --python "$$py" -q -r "$$sdk/realtime-requirements.txt"; \
	cp "$$sdk/node/package.json" "$$sdk/node/package-lock.json" "$$sdk/node/sse.mjs" "$$tmp/"; \
	(cd "$$tmp" && npm ci --offline --ignore-scripts --no-audit --no-fund); \
	export VOXKITE_SSE_URL="$$VOXKITE_STREAMING_EMBEDDED_URL" VOXKITE_WS_URL="$$VOXKITE_STREAMING_EMBEDDED_URL"; \
	export VOXKITE_SSE_TOKEN_FILE="$$VOXKITE_STREAMING_EMBEDDED_TOKEN_FILE" VOXKITE_WS_TOKEN_FILE="$$VOXKITE_STREAMING_EMBEDDED_TOKEN_FILE"; \
	export VOXKITE_SSE_WAV="$$tmp/multi.wav" VOXKITE_WS_WAV="$$tmp/multi24.wav"; \
	ffmpeg -nostdin -v error -i "$$VOXKITE_STREAMING_WAV" -filter_complex 'asplit=2[a][b];[a]apad=pad_dur=4[c];[c][b]concat=n=2:v=0:a=1' -c:a pcm_s16le "$$VOXKITE_SSE_WAV"; \
	ffmpeg -nostdin -v error -i "$$VOXKITE_SSE_WAV" -ar 24000 -c:a pcm_s16le "$$VOXKITE_WS_WAV"; \
	failed=0; run_sdk() { "$$@" || { echo "SDK check failed ($$?)" >&2; failed=1; }; }; \
	run_sdk "$$py" -B "$$sdk/openai_sse.py"; \
	run_sdk node "$$tmp/sse.mjs"; \
	run_sdk $(GO) -C "$$sdk/go" test -count=1 -v .; \
	run_sdk "$$py" -B "$$sdk/openai_realtime.py"; \
	run_sdk $(GO) -C $(MOD) test -tags native -count=1 -run '^TestNative(EmbeddedStreaming|WorkerRejectsStreaming)SDK$$' ./tests/compat; \
	for mode in EMBEDDED WORKER; do \
		url=$$(printenv "VOXKITE_STREAMING_$${mode}_URL"); token=$$(printenv "VOXKITE_STREAMING_$${mode}_TOKEN_FILE"); \
		run_sdk "$$py" -B "$$sdk/openai_transcription.py" --url "$$url" --token-file "$$token" --wav "$$VOXKITE_STREAMING_WAV"; \
	done; \
	exit "$$failed"

clean:
	cd $(MOD) && $(GO) clean ./...

# Standalone, loopback-only article API for an existing local Parakeet install.
# Keep credentials separate from the desktop daemon. The model policy applies
# only to this invocation. No models are downloaded or enabled in preferences.
.PHONY: article-api
article-api:
	@set -eu; umask 077; \
	base="$$HOME/Library/Application Support/Voxkite"; \
	work="$${VOXKITE_ARTICLE_HOME:-$$base/quickstart}"; \
	store="$${VOXKITE_MODEL_CACHE:-$$base/model-library/store}"; \
	port="$${VOXKITE_ARTICLE_PORT:-18081}"; \
	test -d "$$store/parakeet-tdt-0.6b-v3-int8" && test -d "$$store/silero-vad" || { echo 'Install Parakeet and Silero VAD in the local model store first.' >&2; exit 1; }; \
	mkdir -p "$$work"; \
	d=$$(mktemp -d); trap 'rm -rf "$$d"' EXIT; trap 'exit 1' HUP INT TERM; \
	printf '%s\n' 'models:' '  local_parakeet: true' '  parakeet_disable_itn: true' > "$$d/article.yaml"; \
	CGO_ENABLED=1 $(GO) -C $(MOD) build -tags native -o "$$d/voxkite" ./cmd/voxkite; \
	echo "Article API: http://127.0.0.1:$$port   Credentials: $$work/article-credentials.json"; \
	"$$d/voxkite" serve --config "$$d/article.yaml" --runtime embedded --host 127.0.0.1 --port "$$port" \
	  --model-cache "$$store" --catalog "$(MOD)/models/catalog.json" --token-file "$$work/article-credentials.json" \
	  --asr-provider sherpa --vad-provider silero

# macOS opt-in native regression. Use installed models and cached SDK wheels only.
.PHONY: article-check
article-check:
	@set -eu; umask 077; export GOPROXY=off; \
	tmp=$$(mktemp -d); trap 'rm -rf "$$tmp"' EXIT; trap 'exit 1' HUP INT TERM; \
	uv venv --offline --python 3.11 -q "$$tmp/venv"; \
	py="$$tmp/venv/bin/python"; \
	uv pip install --offline --python "$$py" -q -r $(MOD)/tests/compat/requirements.txt; \
	CGO_ENABLED=1 $(GO) -C $(MOD) build -tags native -o "$$tmp/" ./cmd/voxkite ./cmd/voxkite-worker; \
	$(GO) -C $(MOD) build -o "$$tmp/check-sdk" ../.github/scripts/article_sdk.go; \
	"$$py" -B .github/scripts/article_check.py "$$tmp"
