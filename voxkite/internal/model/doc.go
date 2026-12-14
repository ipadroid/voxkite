// Package model implements the Voxkite model catalog, the local model store
// and the safe extraction of model archives.
//
// The package enforces the rules of Voxkite-design/docs/MODEL-MANAGER.md:
//
//   - A catalog entry carries an explicit manifest: the files of the model
//     with their size and SHA-256 digest, the downloadable artifact, the
//     license, the redistribution and commercial use permissions, the
//     upstream source and the verification state. Unknown checksums are never
//     invented and a placeholder digest is refused.
//   - The verification state gates the automatic download. An unverified
//     entry is refused unless the policy allows it, and a blocked entry is
//     always refused.
//   - The license gates the distribution. An entry whose license, upstream
//     source or compatibility declaration is unknown, or whose
//     redistribution or commercial use is undecided, is refused.
//   - A model version is installed atomically. The content is written into a
//     staging directory, verified against the manifest and renamed into
//     place, so an existing directory is always complete.
//   - An archive is extracted defensively. Absolute paths, paths that
//     contain "..", symbolic links, hard links, device files and archives
//     that exceed the size, count or expansion limits are refused and the
//     partial extraction is removed.
//   - The versions of one model are serialized by a cross process file lock.
//
// The package is pure Go. It imports only the standard library and the
// public speech contract, and it never performs network I/O.
package model
