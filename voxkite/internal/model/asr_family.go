package model

import (
	"slices"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

const ASRFamilyZipformer2 = "zipformer2-transducer"

// ZipformerOptions resolves the bilingual transducer's four roles solely
// from the catalog. Reject ambiguous graphs rather than choosing by file
// order or silently opening a different, unverified filename. Legacy online
// manifests may omit the family but must still declare true_streaming.
func (e Entry) ZipformerOptions() (map[string]string, error) {
	online := e.IsOnlineASR()
	offline := slices.Contains(e.Capabilities, string(speech.StreamingOffline))
	if e.Provider != "sherpa-onnx" || e.Task != "asr" || online == offline ||
		(e.ASRFamily != "" && (e.ASRFamily != ASRFamilyZipformer2 || e.Format != "onnx")) ||
		(e.ASRFamily == "" && !online) {
		return nil, speech.NewError(speech.CodeInvalidArgument, "catalog entry %q has an unsupported ASR family or mode", e.ID)
	}
	options := map[string]string{"asr_family": ASRFamilyZipformer2, "asr_mode": string(speech.StreamingOffline)}
	if online {
		options["asr_mode"] = string(speech.StreamingTrue)
	}
	for _, f := range e.Files {
		name := f.RelativePath
		if !catalogValidRelativePath(name) || strings.Contains(name, "/") {
			continue
		}
		role := ""
		if name == "tokens.txt" {
			role = "tokens"
		} else if strings.HasSuffix(name, ".onnx") {
			for _, key := range []string{"encoder", "decoder", "joiner"} {
				if strings.HasPrefix(name, key+".") || strings.HasPrefix(name, key+"-") || strings.HasPrefix(name, key+"_") {
					role = key
					break
				}
			}
		}
		if role == "" {
			continue
		}
		if options[role] != "" {
			return nil, speech.NewError(speech.CodeInvalidArgument, "catalog entry %q has multiple %s files", e.ID, role)
		}
		options[role] = name
	}
	for _, role := range []string{"encoder", "decoder", "joiner", "tokens"} {
		if options[role] == "" {
			return nil, speech.NewError(speech.CodeInvalidArgument, "catalog entry %q lacks %s", e.ID, role)
		}
	}
	return options, nil
}
