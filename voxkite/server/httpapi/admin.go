package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/internal/clock"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// ModelAdminOptions supplies the trusted catalog and model lifecycle callbacks.
type ModelAdminOptions struct {
	Auth             middleware.Authenticator
	Catalog          *model.Catalog
	Policy           model.Policy
	Download         func(context.Context, model.Entry) error
	Load             func(context.Context, model.Entry) error
	Unload           func(context.Context, string) error
	Lifecycle        context.Context
	Clock            clock.Clock
	OperationTimeout time.Duration
	MaxOperations    int
	OperationTTL     time.Duration
}

var adminOperationID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ModelAdminHandler serves model administration and operation status routes.
func ModelAdminHandler(opts ModelAdminOptions) http.Handler {
	if opts.Lifecycle == nil {
		opts.Lifecycle = context.Background()
	}
	defaultTimeout := opts.OperationTimeout <= 0
	if defaultTimeout {
		opts.OperationTimeout = 5 * time.Minute
	}
	registry := newOperationRegistry(opts.Clock, opts.MaxOperations, opts.OperationTTL)
	slot := make(chan struct{}, 1)
	fail := func(w http.ResponseWriter, r *http.Request, code speech.Code) {
		if !code.Valid() {
			code = speech.CodeInternal
		}
		writeError(w, r, statusForCode(code), code, messageForCode(code))
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.ForceQuery || r.ContentLength != 0 {
			fail(w, r, speech.CodeInvalidArgument)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/v1/operations/") {
			id := strings.TrimPrefix(r.URL.Path, "/v1/operations/")
			op, ok := registry.get(id)
			if !ok {
				fail(w, r, speech.CodeModelNotFound)
				return
			}
			if r.Method == http.MethodDelete {
				ctl := registry.downloadControl(id)
				if ctl == nil {
					fail(w, r, speech.CodeModelNotReady)
					return
				}
				ctl.cancel()
				select {
				case <-r.Context().Done():
					return
				case <-ctl.done:
				}
				op, ok = registry.get(id)
				if !ok {
					fail(w, r, speech.CodeModelNotFound)
					return
				}
			}
			result := struct {
				ID        string         `json:"operation_id"`
				State     operationState `json:"state"`
				ErrorCode speech.Code    `json:"error_code,omitempty"`
			}{op.ID, op.State, op.ErrorCode}
			writeModelReadJSON(w, r, result)
			return
		}
		if r.Context().Err() != nil {
			return
		}
		if opts.Lifecycle.Err() != nil {
			fail(w, r, speech.CodeUnavailable)
			return
		}
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/models/"), "/")
		id, action := parts[0], parts[1]
		if opts.Catalog == nil {
			fail(w, r, speech.CodeUnavailable)
			return
		}
		entry, ok := opts.Catalog.Find(id, "")
		if !ok {
			for _, e := range opts.Catalog.Entries {
				if e.ID == id {
					fail(w, r, speech.CodeModelNotReady)
					return
				}
			}
			fail(w, r, speech.CodeModelNotFound)
			return
		}
		if action == "download" {
			if entry.CheckDownload(opts.Policy) != nil {
				fail(w, r, speech.CodeForbidden)
				return
			}
		}
		if (action == "download" && opts.Download == nil) || (action == "load" && opts.Load == nil) || (action == "unload" && opts.Unload == nil) {
			fail(w, r, speech.CodeUnsupported)
			return
		}
		select {
		case slot <- struct{}{}:
		default:
			fail(w, r, speech.CodeModelNotReady)
			return
		}
		op, err := registry.create()
		if err != nil {
			<-slot
			fail(w, r, speech.CodeOf(err))
			return
		}
		if action == "unload" {
			ctx, cancel := context.WithTimeout(opts.Lifecycle, opts.OperationTimeout)
			if ctx.Err() != nil {
				cancel()
				registry.discard(op.ID)
				<-slot
				fail(w, r, speech.CodeUnavailable)
				return
			}
			err = opts.Unload(ctx, id)
			cancel()
			if err != nil {
				registry.discard(op.ID)
				<-slot
				fail(w, r, speech.CodeOf(err))
				return
			}
			registry.transition(op.ID, operationRunning, "")
			registry.transition(op.ID, operationCompleted, "")
			<-slot
		} else {
			timeout := opts.OperationTimeout
			if action == "download" && defaultTimeout {
				timeout = model.DefaultDownloadTimeout
			}
			ctx, cancel := context.WithTimeout(opts.Lifecycle, timeout)
			var control *downloadControl
			if action == "download" {
				control = &downloadControl{cancel: cancel, done: make(chan struct{})}
				registry.bindDownload(op.ID, control)
			}
			go func() {
				if control != nil {
					defer close(control.done)
				}
				defer cancel()
				registry.transition(op.ID, operationRunning, "")
				err := ctx.Err()
				if err == nil {
					if action == "download" {
						err = opts.Download(ctx, entry)
					} else {
						err = opts.Load(ctx, entry)
					}
				}
				// A terminal record signals that its callback has released the slot.
				<-slot
				if err == nil {
					registry.transition(op.ID, operationCompleted, "")
					return
				}
				code := speech.CodeOf(err)
				if ctx.Err() != nil {
					code = speech.CodeOf(ctx.Err())
				}
				if code == speech.CodeCanceled {
					registry.transition(op.ID, operationCanceled, "")
				} else {
					registry.transition(op.ID, operationFailed, code)
				}
			}()
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusAccepted)
		if err := json.NewEncoder(w).Encode(struct {
			ID string `json:"operation_id"`
		}{op.ID}); err != nil {
			return
		}
	})
	authenticated := middleware.RequireScopes(opts.Auth, middleware.ScopeAdmin)(handler)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		escaped := strings.ToLower(r.URL.EscapedPath())
		valid := false
		method := ""
		if !strings.Contains(escaped, "%2f") && !strings.Contains(escaped, "%5c") {
			if strings.HasPrefix(path, "/v1/models/") {
				parts := strings.Split(strings.TrimPrefix(path, "/v1/models/"), "/")
				if len(parts) == 2 && modelReadID.MatchString(parts[0]) && (parts[1] == "download" || parts[1] == "load" || parts[1] == "unload") {
					valid = true
					method = http.MethodPost
				}
			}
			if strings.HasPrefix(path, "/v1/operations/") && adminOperationID.MatchString(strings.TrimPrefix(path, "/v1/operations/")) {
				valid = true
				method = http.MethodGet
				if r.Method == http.MethodDelete {
					method = http.MethodDelete
				}
			}
		}
		if !valid {
			writeError(w, r, 404, speech.CodeModelNotFound, "no such endpoint")
			return
		}
		if r.Method != method {
			if method == http.MethodGet {
				method = "GET, DELETE"
			}
			w.Header().Set("Allow", method)
			writeError(w, r, 405, speech.CodeInvalidArgument, "method not allowed")
			return
		}
		authenticated.ServeHTTP(w, r)
	})
}
