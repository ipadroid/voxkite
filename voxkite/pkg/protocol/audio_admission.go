package protocol

import "github.com/ipadroid/voxkite/pkg/speech"

// AudioAdmission names the IPC capability and the IPC and realtime control message.
const AudioAdmission = "audio.admission"

// RealtimeAudioAdmissionV1 is the version offered in the realtime session payload.
const RealtimeAudioAdmissionV1 = "v1"

// AudioAdmissionPayload reports one binary frame's admission outcome.
type AudioAdmissionPayload struct {
	FrameSeq        uint64            `json:"frame_seq"`
	StartSample     uint64            `json:"start_sample"`
	AcceptedSamples uint64            `json:"accepted_samples"`
	Error           *speech.ErrorBody `json:"error,omitempty"`
}

// DecodeAudioAdmission decodes a single admission confirmation. The caller
// matches the envelope generation, session and frame to the pending Feed.
func (e Envelope) DecodeAudioAdmission() (AudioAdmissionPayload, error) {
	return e.decodeAudioAdmission(false)
}

// DecodeRealtimeAudioAdmission decodes a confirmation without an IPC generation.
func (e Envelope) DecodeRealtimeAudioAdmission() (AudioAdmissionPayload, error) {
	return e.decodeAudioAdmission(true)
}

func (e Envelope) decodeAudioAdmission(realtime bool) (AudioAdmissionPayload, error) {
	var payload AudioAdmissionPayload
	if e.Type != AudioAdmission || e.SessionID == "" || (e.Generation == 0) != realtime || e.RequestID != "" || e.Seq != 0 {
		return payload, speech.NewError(speech.CodeInvalidArgument, "invalid audio admission envelope")
	}
	var wire struct {
		FrameSeq        uint64            `json:"frame_seq"`
		StartSample     *uint64           `json:"start_sample"`
		AcceptedSamples *uint64           `json:"accepted_samples"`
		Error           *speech.ErrorBody `json:"error"`
	}
	if err := e.DecodePayload(&wire); err != nil {
		return payload, err
	}
	if wire.FrameSeq == 0 || wire.StartSample == nil || wire.AcceptedSamples == nil {
		return payload, speech.NewError(speech.CodeInvalidArgument, "audio admission must include frame_seq, start_sample and accepted_samples")
	}
	if wire.Error != nil && (!wire.Error.Code.Valid() || wire.Error.Message == "" || wire.Error.RequestID != "") {
		return payload, speech.NewError(speech.CodeInvalidArgument, "invalid audio admission error")
	}
	if wire.Error == nil && *wire.AcceptedSamples <= *wire.StartSample {
		return payload, speech.NewError(speech.CodeInvalidArgument, "successful audio admission must advance the sample count")
	}
	return AudioAdmissionPayload{
		FrameSeq: wire.FrameSeq, StartSample: *wire.StartSample,
		AcceptedSamples: *wire.AcceptedSamples, Error: wire.Error,
	}, nil
}
