// Package httpapi implements the HTTP API of the Voxkite server.
//
// The package holds the endpoints of the REST API. It depends on the
// standard library, on github.com/ipadroid/voxkite/pkg/speech (the public
// contract of the SDK) and on github.com/ipadroid/voxkite/server/middleware
// (the checks of the layer below). It never reaches a provider, a model or a
// text post-processing step: an endpoint only calls the speech.Runtime.
//
// # The endpoints
//
// The transcription endpoint, POST /v1/audio/transcriptions, is implemented
// in transcriptions.go. It follows Voxkite-design/docs/API.md:
//
//   - The form is multipart/form-data. The fields are file, model, language,
//     response_format, mode and purpose. A field that the contract does not
//     define is refused with 400 INVALID_ARGUMENT, and a field that is
//     longer than 4 KiB is refused as well.
//   - The audio is read as a stream: it is handed to the runtime while it
//     arrives and it never reaches the memory as a whole. It never reaches
//     the disk either.
//   - The header of the WAV stream is checked before the runtime is called:
//     a malformed header is 400 INVALID_ARGUMENT, a format the server cannot
//     decode is 415 UNSUPPORTED and an audio that is longer than
//     server.max_audio_duration is 413 RESOURCE_EXHAUSTED.
//   - The response format is json (the OpenAI subset, the text only), text
//     (the plain text), voxkite_verbose (the whole transcript, optionally with
//     word times) or verbose_json (the OpenAI verbose transcript with requested
//     segment and/or word times). A format that the contract does not define
//     is 400 INVALID_ARGUMENT. Timed requests default to raw/general and only
//     accept raw/general; timestamp_granularities[] and its bracketless form
//     are validated strictly.
//   - The purpose assessment forces the raw mode: a request that names
//     another mode is 422 ASSESSMENT_POLICY. The server never raises the
//     mode of the client, it never calls the normalizer nor the rewriter
//     for an assessment request and it never returns a post-processed text
//     for one.
//   - The errors of the runtime are mapped to the HTTP status of the
//     contract. The body of every failed request is written by
//     middleware.WriteError: it holds the identifier of the request and a
//     fixed message that never echoes the value that the server refused.
//
// The alignment endpoint, POST /v1/audio/alignments, is implemented in
// alignments.go. It streams the audio like the transcription endpoint, accepts
// only the model, text and language fields with file last, validates the
// English reference before decoding audio, and aligns the reference locally
// without ever passing it to a model.
//
// The other endpoints of the contract (the administration, the health and
// the text ones) are not implemented yet.
//
// # The layer below
//
// The endpoints do not implement the checks of the middleware layer: the Host
// allowlist, the Origin policy, the bearer scopes, the body limit and the
// request identifier belong to server/middleware. The chain of
// Voxkite-design/docs/API.md is the one of the middleware package:
//
//	Chain(handler,
//	    RequestID(),
//	    RequestLogger(logger, redactor),
//	    HostAllowlist(allowedHosts),
//	    RequireScopes(authenticator, scope),
//	    RequireOrigin(policy),
//	    LimitBody(maxUploadBytes),
//	)
//
// The body limit of the chain (server.max_upload_bytes) is the only limit of
// the size of a request: an endpoint never implements it a second time. The
// duration of the audio is a different limit: it is checked against the
// header of the WAV stream, as Voxkite-design/docs/API.md requires.
//
// # The scope of the transcription form
//
// The text fields of the form must come before the file: the runtime needs
// the model before it consumes the audio, and a streamed request body cannot
// be read twice. A form whose file is not the last part is refused with 400
// INVALID_ARGUMENT. The endpoint therefore keeps the whole upload out of
// the memory and out of the disk.
package httpapi
