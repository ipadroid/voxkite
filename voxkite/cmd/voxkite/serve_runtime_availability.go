package main

import (
	"slices"
	"strings"

	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/providers/sherpa"
	"github.com/ipadroid/voxkite/runtime/embedded"
)

// callableASRModels selects installed ASR models backed by the current
// runtime. Demo can also open true streaming sessions and show mock models.
func (r *serveRuntime) callableASRModels(caps speech.Capabilities, demo bool) []model.Entry {
	if r.catalog == nil || r.store == nil || (caps.Mode != "embedded" && caps.Mode != "worker") {
		return nil
	}
	var offline *speech.ModelCapabilities
	var online bool
	for i := range caps.Models {
		capability := &caps.Models[i]
		if capability.Task != embedded.TaskASR {
			continue
		}
		switch {
		case capability.ID == mockASRModelID && !capability.Unavailable && demo:
			return []model.Entry{{ID: mockASRModelID, Task: embedded.TaskASR, Provider: providerMock}}
		case capability.Streaming == speech.StreamingTrue:
			online = online || !capability.Unavailable
		case capability.ID == sherpa.SenseVoiceModelID:
			// The current capability report identifies the Sherpa provider
			// by its default family. It need not list all models it supports.
			offline = capability
		}
	}
	if offline == nil {
		return nil
	}
	resolver := embedded.CatalogResolver{
		Catalog: r.catalog, Store: r.store, AllowLocalUnverified: r.config.Models.AllowLocalUnverified, LocalParakeet: r.config.Models.LocalParakeet,
		ParakeetDisableITN: r.config.Models.ParakeetDisableITN,
		Policy:             model.Policy{AllowUnverified: r.config.Models.AllowUnverified},
	}
	offlineReady := !offline.Unavailable && r.asrVADAvailable(caps, resolver)
	language := strings.TrimSpace(r.config.ASR.Language)
	onlineReady := demo && caps.Mode == "embedded" && online &&
		(language == "" || strings.EqualFold(language, "auto"))
	if !offlineReady && !onlineReady {
		return nil
	}

	// CapabilitiesFor describes Sherpa's other offline families without
	// constructing a native recognizer, including when the serving provider
	// is in a separate Worker binary.
	sherpaFamilies := sherpa.NewProvider(sherpa.Options{})
	var entries []model.Entry
	for _, candidate := range r.catalog.Entries {
		if candidate.Task != embedded.TaskASR || candidate.Provider != "sherpa-onnx" {
			continue
		}
		if candidate.IsOnlineASR() {
			if !onlineReady || !hasOnlineASRFiles(candidate) {
				continue
			}
		} else if !offlineReady || !r.offlineASRSupported(candidate, *offline, sherpaFamilies, resolver) {
			continue
		}
		if entry, err := resolver.InstalledEntry(candidate.ID); err == nil {
			entries = append(entries, entry)
		}
	}
	return entries
}

func (r *serveRuntime) offlineASRSupported(entry model.Entry, live speech.ModelCapabilities, sherpaFamilies *sherpa.Provider, resolver embedded.CatalogResolver) bool {
	if entry.ID == live.ID {
		return !r.config.ASR.ITN || live.ITN || resolver.ParakeetITNDisabled(entry)
	}
	capability, err := sherpaFamilies.CapabilitiesFor(entry.ID)
	if err != nil {
		return false
	}
	if r.config.ASR.ITN && !capability.ITN && !resolver.ParakeetITNDisabled(entry) && entry.ID != sherpa.XASRZipformerModelID {
		return false
	}
	// The additional offline provider family uses the configured language
	// at load time, even if the request carries its own language hint.
	language := r.config.ASR.Language
	return language == "" || language == "auto" || slices.Contains(capability.Languages, language)
}

// hasOnlineASRFiles 校验在线 transducer 模型是否具备完整的 encoder/decoder/joiner/tokens 四件套。
func hasOnlineASRFiles(entry model.Entry) bool {
	var hasEnc, hasDec, hasJoin, hasTok bool
	for _, file := range entry.Files {
		p := file.RelativePath
		switch {
		case p == "tokens.txt":
			hasTok = true
		case strings.HasPrefix(p, "encoder") && strings.HasSuffix(p, ".onnx"):
			hasEnc = true
		case strings.HasPrefix(p, "decoder") && strings.HasSuffix(p, ".onnx"):
			hasDec = true
		case strings.HasPrefix(p, "joiner") && strings.HasSuffix(p, ".onnx"):
			hasJoin = true
		}
	}
	return hasEnc && hasDec && hasJoin && hasTok
}

func (r *serveRuntime) asrVADAvailable(caps speech.Capabilities, resolver embedded.CatalogResolver) bool {
	vad := caps.VAD
	switch r.config.VAD.Segmentation {
	case "native":
		if !vad.NativeSegmentation {
			return false
		}
	case "custom":
		if !vad.FrameProbability && !vad.SpeechDetection {
			return false
		}
	default:
		if !vad.NativeSegmentation && !vad.FrameProbability && !vad.SpeechDetection {
			return false
		}
	}
	for _, capability := range caps.Models {
		if capability.Task != embedded.TaskVAD || capability.Unavailable {
			continue
		}
		switch capability.ID {
		case mockVADModelID:
			return true
		case defaultVADModelID:
			entry, err := resolver.InstalledEntry(capability.ID)
			if err == nil && entry.Task == embedded.TaskVAD && entry.Provider == "sherpa-onnx" {
				return true
			}
		}
	}
	return false
}
