// Package resource implements the global audio budget of Voxkite.
//
// Audio memory is admitted through a byte-granular, atomic reservation:
// every buffer that holds audio holds a lease on the budget for as long as
// the buffer exists. A reservation either succeeds for the exact number of
// bytes or fails without reserving anything, so a rejected request never
// consumes audio and never reserves partially.
//
// The budget has two levels: a global budget shared by every session and a
// per session budget. Both are checked under the same lock, so concurrent
// reservations can never oversell the global budget.
//
// The accounting categories mirror the ones of the design document: the
// session ring, the queued segments, the audio being decoded and the copies
// a provider makes on its own.
package resource
