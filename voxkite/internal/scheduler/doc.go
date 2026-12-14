// Package scheduler implements the Voxkite three-lane execution scheduler.
//
// The scheduler owns three independent execution lanes:
//
//   - heavy: inference work (ASR decode, TTS synthesis, LLM rewrite, model
//     load and warmup). v1 runs at most one heavy task at a time; the slot
//     is released only after the task function actually returns.
//   - light: cheap CPU work (VAD, segmentation, resampling). It runs on a
//     fixed number of workers and never competes with the heavy slot.
//   - control: control operations (cancel, unload, status, heartbeat,
//     shutdown). Control tasks never queue; they start immediately unless the
//     control concurrency limit is reached.
//
// Heavy tasks are selected with a three step rule: the effective priority of
// a session is the priority of its head-of-line task plus an aging bonus, the
// session with the highest effective priority wins, and ties are broken by
// the session that started least recently (round robin). Inside a session
// tasks run in submission order.
//
// The package is pure Go and depends only on the standard library, the
// internal clock abstraction and the public speech contract.
package scheduler
