package httpapi

import (
	"net/http"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

const openAIModelsPath = "/openai/v1/models"

type openAIModel struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

func openAIModelsHandler(opts ModelReadOptions) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list := r.URL.Path == openAIModelsPath
		id := strings.TrimPrefix(r.URL.Path, openAIModelsPath+"/")
		if !list && !modelReadID.MatchString(id) {
			writeError(w, r, http.StatusNotFound, speech.CodeModelNotFound, "model not found")
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			writeError(w, r, http.StatusMethodNotAllowed, speech.CodeInvalidArgument, "method not allowed")
			return
		}
		var ids []string
		if opts.CallableModels != nil {
			var err error
			ids, err = opts.CallableModels(r.Context())
			if r.Context().Err() != nil {
				return
			}
			if err != nil {
				code := speech.CodeOf(err)
				writeError(w, r, statusForCode(code), code, messageForCode(code))
				return
			}
		}
		data := make([]openAIModel, 0, len(ids))
		for _, available := range ids {
			record := openAIModel{ID: available, Object: "model", OwnedBy: "voxkite"}
			if !list && id == available {
				writeModelReadJSON(w, r, record)
				return
			}
			data = append(data, record)
		}
		if !list {
			writeError(w, r, http.StatusNotFound, speech.CodeModelNotFound, "model not found")
			return
		}
		writeModelReadJSON(w, r, struct {
			Object string        `json:"object"`
			Data   []openAIModel `json:"data"`
		}{"list", data})
	})
}
