package services

import "strings"

// isStreamingASRModel 判断模型 ID 是否为已知的真流式（online transducer）字幕模型。
func isStreamingASRModel(id string) bool {
	switch strings.TrimSpace(id) {
	case "zipformer-streaming-zh-en",
		"x-asr-160ms-streaming-zipformer-zh-en-punct-int8",
		"x-asr-480ms-streaming-zipformer-zh-en-punct-int8":
		return true
	default:
		return false
	}
}

func hasASRCapability(caps []string, target string) bool {
	for _, c := range caps {
		n := strings.ToLower(strings.TrimSpace(c))
		if target == "true_streaming" && (n == "true_streaming" || n == "streaming:true_streaming") {
			return true
		}
		if target == "offline" && (n == "offline" || n == "streaming:offline") {
			return true
		}
	}
	return false
}

func isStreamingOnlyModelInfo(m ModelResidencyInfo) bool {
	if isStreamingASRModel(m.ID) {
		return true
	}
	if len(m.Capabilities) == 0 {
		// 旧 daemon 缺 capabilities 字段时，不凭空判定为仅流式。
		return false
	}
	return hasASRCapability(m.Capabilities, "true_streaming") && !hasASRCapability(m.Capabilities, "offline")
}

func isModelBlocked(m ModelResidencyInfo) bool {
	return strings.EqualFold(strings.TrimSpace(m.Verification), "blocked") ||
		strings.EqualFold(strings.TrimSpace(m.State), "blocked")
}

func findASRModelInfo(id string, models []ModelResidencyInfo) (ModelResidencyInfo, bool) {
	cleanID := strings.TrimSpace(id)
	for _, m := range models {
		if m.ID == cleanID && (m.Task == "" || strings.EqualFold(strings.TrimSpace(m.Task), "asr")) {
			return m, true
		}
	}
	return ModelResidencyInfo{}, false
}

func isStreamingOnlyASRModelID(id string, models []ModelResidencyInfo) bool {
	cleanID := strings.TrimSpace(id)
	if cleanID == "" {
		return false
	}
	if isStreamingASRModel(cleanID) {
		return true
	}
	if m, ok := findASRModelInfo(cleanID, models); ok {
		return isStreamingOnlyModelInfo(m)
	}
	return false
}

func isBlockedASRModelID(id string, models []ModelResidencyInfo) bool {
	if m, ok := findASRModelInfo(id, models); ok {
		return isModelBlocked(m)
	}
	return false
}

func isUnavailableASRState(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "FAILED", "ERROR", "MISSING", "NOT_INSTALLED", "UNLOADING", "DOWNLOADING", "VERIFYING", "BLOCKED":
		return true
	default:
		return false
	}
}

func isCompatibleOfflineASRCandidate(m ModelResidencyInfo) bool {
	if !strings.EqualFold(strings.TrimSpace(m.Task), "asr") || strings.TrimSpace(m.ID) == "" {
		return false
	}
	if isModelBlocked(m) || isStreamingOnlyModelInfo(m) {
		return false
	}
	return len(m.Capabilities) == 0 || hasASRCapability(m.Capabilities, "offline")
}

func isAvailableOfflineASRState(m ModelResidencyInfo) bool {
	if isUnavailableASRState(m.State) {
		return false
	}
	state := strings.ToUpper(strings.TrimSpace(m.State))
	if state == "LOADING" || state == "INSTALLED" || state == "VERIFIED" {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(m.Verification), "verified")
}

func isLegacyOfflineFallback(m ModelResidencyInfo) bool {
	if isUnavailableASRState(m.State) {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(m.State), "ABSENT") {
		return strings.TrimSpace(m.Verification) == ""
	}
	return true
}

func validateExplicitOfflineASRModel(model string, models []ModelResidencyInfo) error {
	if isStreamingOnlyASRModelID(model, models) {
		return &ServiceError{
			Code:    "INVALID_ARGUMENT",
			Message: "当前任务需要离线语音识别模型，不支持仅流式模型: " + model,
		}
	}
	if isBlockedASRModelID(model, models) {
		return &ServiceError{
			Code:    "FORBIDDEN",
			Message: "所选语音识别模型已被禁用，无法使用: " + model,
		}
	}
	return nil
}

// resolveOfflineASRModel 为普通实时、听写、分段字幕和文件/批量转写解析离线兼容 ASR 模型。
// 显式选择与热启动不触发 Snapshot() 慢探测，也不偷偷更换或下载。
func resolveOfflineASRModel(rt *RuntimeService, requested string) (string, error) {
	model := strings.TrimSpace(requested)
	if model != "" {
		var knownModels []ModelResidencyInfo
		if rt != nil {
			knownModels = rt.currentSnapshot().Models
		}
		if err := validateExplicitOfflineASRModel(model, knownModels); err != nil {
			return "", err
		}
		return model, nil
	}

	if rt == nil {
		return "", &ServiceError{
			Code:    "MODEL_NOT_FOUND",
			Message: "未找到可用的语音识别模型，请先安装并加载 ASR 模型",
		}
	}

	snap := rt.currentSnapshot()
	if prefID := strings.TrimSpace(rt.audioDefaults().ASRModel); prefID != "" {
		if isBlockedASRModelID(prefID, snap.Models) {
			return "", &ServiceError{
				Code:    "FORBIDDEN",
				Message: "默认语音识别模型已被禁用，无法使用: " + prefID,
			}
		}
		if !isStreamingOnlyASRModelID(prefID, snap.Models) {
			return prefID, nil
		}
	}

	if len(snap.Models) == 0 && snap.Capabilities.ASR.ModelID == "" {
		snap = rt.Snapshot()
	}

	capID := strings.TrimSpace(snap.Capabilities.ASR.ModelID)
	capUsable := false
	if capID != "" && snap.Capabilities.ASR.Status == CapabilityAvailable {
		if capInfo, ok := findASRModelInfo(capID, snap.Models); ok {
			if isCompatibleOfflineASRCandidate(capInfo) && !isUnavailableASRState(capInfo.State) {
				if isLoadedState(capInfo.State) {
					return capID, nil
				}
				capUsable = true
			}
		} else if len(snap.Models) == 0 && !isStreamingASRModel(capID) {
			capUsable = true
		}
	}

	var availableID, fallbackID string
	for _, m := range snap.Models {
		if !isCompatibleOfflineASRCandidate(m) {
			continue
		}
		if isLoadedState(m.State) {
			return m.ID, nil
		}
		if availableID == "" && isAvailableOfflineASRState(m) {
			availableID = m.ID
		} else if fallbackID == "" && isLegacyOfflineFallback(m) {
			fallbackID = m.ID
		}
	}

	if availableID != "" {
		return availableID, nil
	}
	if capUsable {
		return capID, nil
	}
	if fallbackID != "" {
		return fallbackID, nil
	}

	return "", &ServiceError{
		Code:    "MODEL_NOT_FOUND",
		Message: "未检测到可用的 ASR 模型，请先前往模型管理下载并加载语音识别模型",
	}
}
