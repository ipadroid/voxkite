package httpapi

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/ipadroid/voxkite/internal/observability"
	"github.com/ipadroid/voxkite/internal/resource"
	"github.com/ipadroid/voxkite/pkg/protocol"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

// ResourcesOptions configures the administrative resource snapshot endpoint.
type ResourcesOptions struct {
	Auth           middleware.Authenticator
	BudgetSnapshot func() resource.Snapshot
	// QueryBudget supplies a context-bound snapshot for a separate Worker.
	QueryBudget func(context.Context) (protocol.AudioBudgetPayload, error)
	Metrics     *observability.Registry
}

type resourceBucketDTO struct {
	UpperBound      float64 `json:"upper_bound"`
	CumulativeCount uint64  `json:"cumulative_count"`
}
type resourceMetricDTO struct {
	Name    string               `json:"name"`
	Type    string               `json:"type"`
	Labels  map[string]string    `json:"labels"`
	Value   *float64             `json:"value,omitempty"`
	Count   *uint64              `json:"count,omitempty"`
	Sum     *float64             `json:"sum,omitempty"`
	Buckets *[]resourceBucketDTO `json:"buckets,omitempty"`
}
type resourceStatusDTO struct {
	AudioBudget protocol.AudioBudgetPayload `json:"audio_budget"`
	Metrics     []resourceMetricDTO         `json:"metrics"`
}

// ResourcesHandler serves the admin-only resource snapshot endpoint.
func ResourcesHandler(opts ResourcesOptions) http.Handler {
	inner := middleware.RequireScopes(opts.Auth, middleware.ScopeAdmin)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var budget protocol.AudioBudgetPayload
		switch {
		case opts.QueryBudget != nil:
			var err error
			budget, err = opts.QueryBudget(r.Context())
			if err != nil {
				writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, "service unavailable")
				return
			}
		case opts.BudgetSnapshot != nil:
			s := opts.BudgetSnapshot()
			budget = protocol.AudioBudgetPayload{TotalBytes: s.TotalBytes, UsedBytes: s.UsedBytes, FreeBytes: s.FreeBytes, ByCategory: make(map[string]int64, len(s.ByCategory)), UncappedBytes: s.UncappedBytes, GlobalBytes: s.GlobalBytes, ActiveLeases: s.ActiveLeases, Rejected: s.Rejected}
			for k, v := range s.ByCategory {
				budget.ByCategory[k.String()] = v
			}
		default:
			writeError(w, r, http.StatusServiceUnavailable, speech.CodeUnavailable, "service unavailable")
			return
		}
		samples := opts.Metrics.Snapshot()
		metrics := make([]resourceMetricDTO, 0, len(samples))
		for _, s := range samples {
			m := resourceMetricDTO{Name: s.Name, Type: s.Type, Labels: make(map[string]string, len(s.Labels))}
			for _, l := range s.Labels {
				m.Labels[l.Key] = l.Value
			}
			if s.Type == "histogram" {
				count, sum := s.Count, s.Sum
				buckets := make([]resourceBucketDTO, 0, len(s.Buckets))
				for _, b := range s.Buckets {
					buckets = append(buckets, resourceBucketDTO{UpperBound: b.UpperBound, CumulativeCount: b.CumulativeCount})
				}
				m.Count = &count
				m.Sum = &sum
				m.Buckets = &buckets
			} else {
				value := s.Value
				m.Value = &value
			}
			metrics = append(metrics, m)
		}
		body, err := json.Marshal(resourceStatusDTO{AudioBudget: budget, Metrics: metrics})
		if err != nil {
			writeError(w, r, http.StatusInternalServerError, speech.CodeInternal, "internal server error")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write(body); err != nil {
			return
		}
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/system/resources" {
			writeError(w, r, http.StatusNotFound, speech.CodeModelNotFound, "no such endpoint")
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeError(w, r, http.StatusMethodNotAllowed, speech.CodeInvalidArgument, "method not allowed")
			return
		}
		inner.ServeHTTP(w, r)
	})
}
