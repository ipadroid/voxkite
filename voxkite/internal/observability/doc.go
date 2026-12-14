// Package observability provides Voxkite's metric registry, the Prometheus
// text export and a low-overhead process sampler.
//
// The package enforces the low-cardinality rules of the Voxkite design:
// metric names carry the "voxkite_" prefix, label keys are lower-case
// snake_case and a fixed set of high-cardinality or sensitive keys
// (session_id, request_id, user, text, transcript, ticket, token, ip, path)
// is rejected outright. The number of series per metric name is bounded;
// label combinations beyond the bound are folded into a single
// "overflow=true" series and counted.
//
// Rejected requests never fail loudly: they return a shared no-op metric and
// increment voxkite_metrics_invalid_total, voxkite_metrics_forbidden_label_total
// or voxkite_metrics_series_overflow_total, which are exported like any other
// metric.
//
// The package is pure Go. It imports only the standard library, the internal
// clock and the public speech contract, and it never performs network I/O.
package observability
