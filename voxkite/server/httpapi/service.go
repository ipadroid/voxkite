package httpapi

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
	"github.com/ipadroid/voxkite/server/ws"
)

// ServiceOptions configures the P3 HTTP and realtime service.
type ServiceOptions struct {
	AllowedHosts, AllowedOrigins []string
	Auth                         middleware.Authenticator
	Logger                       *slog.Logger
	Lifecycle                    context.Context
	MaxUploadBytes               int64
	// AudioUploadReadTimeout limits POST audio and JSON body reads; nonpositive disables it.
	AudioUploadReadTimeout time.Duration
	Transcriptions         TranscriptionsOptions
	Speech                 SpeechOptions
	Realtime               ws.RealtimeSessionOptions
	Health                 HealthOptions
	Normalize              NormalizeOptions
	Rewrite                RewriteOptions
	Punctuate              PunctuateOptions
	ModelRead              ModelReadOptions
	ModelAdmin             ModelAdminOptions
	Resources              ResourcesOptions
	Embedding              speech.EmbeddingRuntime
	// LLM 提供通用纯 LLM 推理能力，为 nil 时相应 OpenAI 兼容接口返回 503 UNAVAILABLE。
	LLM LLMChatRuntime
	// Demo, when non-nil, mounts the loopback --web-demo-only model listing
	// and LLM comparison routes. It stays nil for every non-demo service.
	Demo *DemoOptions
}

type serviceAuthKey struct{}
type serviceAuthState struct {
	mu     sync.Mutex
	done   bool
	digest [32]byte
	scopes middleware.Scopes
	err    error
}

// ServiceHandler composes the P3 routes and their security middleware.
func ServiceHandler(opts ServiceOptions) http.Handler {
	policy := middleware.NewOriginPolicy(middleware.OriginOptions{AllowedOrigins: opts.AllowedOrigins})
	tickets := ws.NewTicketStore(ws.TicketStoreOptions{})
	cached := func(ctx context.Context, token string) (middleware.Scopes, error) {
		state, ok := ctx.Value(serviceAuthKey{}).(*serviceAuthState)
		if !ok || state == nil || opts.Auth == nil {
			return nil, speech.ErrUnauthenticated
		}
		digest := sha256.Sum256([]byte(token))
		state.mu.Lock()
		defer state.mu.Unlock()
		if state.done {
			if state.digest != digest {
				return nil, speech.ErrUnauthenticated
			}
			return state.scopes, state.err
		}
		state.scopes, state.err = opts.Auth(ctx, token)
		state.digest = digest
		state.done = true
		return state.scopes, state.err
	}
	opts.Health.Auth = cached
	opts.Normalize.Auth = cached
	opts.Rewrite.Auth = cached
	opts.Punctuate.Auth = cached
	opts.ModelRead.Auth = cached
	opts.ModelAdmin.Auth = cached
	opts.Resources.Auth = cached
	opts.ModelAdmin.Lifecycle = opts.Lifecycle
	health := HealthHandler(opts.Health)
	models := ModelReadHandler(opts.ModelRead)
	admin := ModelAdminHandler(opts.ModelAdmin)
	origin := serviceOrigin(policy)
	protect := func(scope middleware.Scope, h http.Handler) http.Handler {
		return middleware.RequireScopes(cached, scope)(origin(h))
	}
	limit := opts.MaxUploadBytes
	if limit <= 0 {
		limit = 32 << 20
	}
	if opts.Transcriptions.MaxRequestBytes <= 0 || opts.Transcriptions.MaxRequestBytes > limit {
		opts.Transcriptions.MaxRequestBytes = limit
	}
	limitPostUpload := func(h http.Handler) http.Handler {
		limited := middleware.LimitUploadTime(opts.AudioUploadReadTimeout)(h)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				limited.ServeHTTP(w, r)
				return
			}
			h.ServeHTTP(w, r)
		})
	}
	transcription := protect(middleware.ScopeInference, limitPostUpload(TranscriptionsHandler(opts.Transcriptions)))
	alignment := protect(middleware.ScopeInference, limitPostUpload(AlignmentsHandler(opts.Transcriptions)))
	openAITranscription := protect(middleware.ScopeInference, limitPostUpload(openAITranscriptionsHandler(opts.Transcriptions)))
	if opts.Speech.MaxRequestBytes <= 0 || opts.Speech.MaxRequestBytes > limit {
		opts.Speech.MaxRequestBytes = limit
	}
	speechRoute := protect(middleware.ScopeInference, limitPostUpload(SpeechHandler(opts.Speech)))
	openAISpeech := protect(middleware.ScopeInference, limitPostUpload(newSpeechHandler(opts.Speech, openAISpeechPath)))
	ticket := protect(middleware.ScopeInference, ws.TicketHandler(tickets, cached))
	openAIModels := protect(middleware.ScopeInference, openAIModelsHandler(opts.ModelRead))
	modelList := protect(middleware.ScopeInference, models)
	modelStatus := protect(middleware.ScopeAdmin, models)
	modelAdmin := protect(middleware.ScopeAdmin, admin)
	normalize := protect(middleware.ScopeInference, limitPostUpload(NormalizeHandler(opts.Normalize)))
	rewrite := protect(middleware.ScopeInference, limitPostUpload(RewriteHandler(opts.Rewrite)))
	punctuate := protect(middleware.ScopeInference, limitPostUpload(PunctuateHandler(opts.Punctuate)))
	var demoModels, demoGenerate http.Handler
	if opts.Demo != nil {
		demo := DemoHandler(*opts.Demo)
		demoModels = protect(middleware.ScopeInference, demo)
		demoGenerate = protect(middleware.ScopeInference, limitPostUpload(demo))
	}
	resources := protect(middleware.ScopeAdmin, ResourcesHandler(opts.Resources))
	metrics := protect(middleware.ScopeAdmin, health)
	var embedding, openAIEmbedding http.Handler
	if opts.Embedding != nil {
		opts := EmbeddingOptions{Auth: cached, Runtime: opts.Embedding}
		embedding = protect(middleware.ScopeInference, limitPostUpload(EmbeddingHandler(opts)))
		openAIEmbedding = protect(middleware.ScopeInference, limitPostUpload(embeddingHandler(opts, openAIEmbeddingsPath)))
	}
	openAILLM := protect(middleware.ScopeInference, limitPostUpload(llmOpenAIHandler(opts.LLM)))
	probes := origin(health)
	realtime := ws.RealtimeHandler(ws.RealtimeOptions{Auth: opts.Auth, Origins: policy, Tickets: tickets, Session: opts.Realtime, Lifecycle: opts.Lifecycle})
	realtimePreflight := origin(realtime)
	openAIRealtime := protect(middleware.ScopeInference, openAIRealtimeHandler(opts.Realtime, opts.Lifecycle))
	router := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var h http.Handler
		switch r.URL.Path {
		case "/healthz", "/readyz":
			h = probes
		case "/metrics":
			h = metrics
		case "/v1/audio/transcriptions":
			h = transcription
		case AlignmentsPath:
			h = alignment
		case openAITranscriptionsPath:
			h = openAITranscription
		case SpeechPath:
			h = speechRoute
		case openAISpeechPath:
			h = openAISpeech
		case "/v1/realtime/tickets":
			h = ticket
		case "/v1/realtime":
			h = realtime
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				h = realtimePreflight
			}
		case openAIRealtimePath:
			h = openAIRealtime
		case openAIModelsPath:
			h = openAIModels
		case "/v1/models":
			h = modelList
		case "/v1/text/normalize":
			h = normalize
		case "/v1/text/rewrite":
			h = rewrite
		case "/v1/text/punctuate":
			h = punctuate
		case demoModelsPath:
			h = demoModels
		case demoLLMGeneratePath:
			h = demoGenerate
		case openAIEmbeddingsPath:
			h = openAIEmbedding
		case ChatCompletionsPath, openAIChatCompletionsPath, ResponsesPath, openAIResponsesPath:
			h = openAILLM
		case "/v1/embedding/encode":
			h = embedding
		case "/v1/system/resources":
			h = resources
		default:
			parts := strings.Split(r.URL.Path, "/")
			if strings.HasPrefix(r.URL.Path, openAIModelsPath+"/") {
				h = openAIModels
			} else if len(parts) == 5 && parts[0] == "" && parts[1] == "v1" && parts[2] == "models" && parts[3] != "" {
				switch parts[4] {
				case "status":
					h = modelStatus
				case "download", "load", "unload":
					h = modelAdmin
				}
			} else if len(parts) == 4 && parts[0] == "" && parts[1] == "v1" && parts[2] == "operations" && parts[3] != "" {
				h = modelAdmin
			}
		}
		if h == nil {
			writeError(w, r, http.StatusNotFound, speech.CodeModelNotFound, "no such endpoint")
			return
		}
		h.ServeHTTP(w, r)
	})
	withState := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		router.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), serviceAuthKey{}, &serviceAuthState{})))
	})
	return middleware.Chain(withState, middleware.RequestID(), middleware.OpenAIErrorFormat, middleware.RequestLogger(opts.Logger, nil), middleware.HostAllowlist(opts.AllowedHosts))
}

// serviceOrigin validates the header shape before applying the shared policy.
// HTTP and WebSocket both require at most one nonempty Origin field.
func serviceOrigin(policy *middleware.OriginPolicy) middleware.Middleware {
	return func(next http.Handler) http.Handler {
		checked := middleware.RequireOrigin(policy)(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			values := r.Header.Values("Origin")
			if len(values) > 1 || (len(values) == 1 && strings.TrimSpace(values[0]) == "") {
				writeError(w, r, http.StatusForbidden, speech.CodeForbidden, "origin not allowed")
				return
			}
			checked.ServeHTTP(w, r)
		})
	}
}
