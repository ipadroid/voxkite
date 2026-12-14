package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/ipadroid/voxkite/pkg/speech"
)

// doctorReport is the JSON output of the doctor command.
type doctorReport struct {
	// SchemaVersion is the version of the output format.
	SchemaVersion int `json:"schema_version"`
	// Version is the version of the binary.
	Version string `json:"version"`
	// Runtime is the topology of the runtime.
	Runtime string `json:"runtime"`
	// CacheDir is the root of the model cache.
	CacheDir string `json:"cache_dir"`
	// CatalogPath is the path of the model catalog.
	CatalogPath string `json:"catalog_path"`
	// Models holds one entry per model the command needs.
	Models []doctorModel `json:"models"`
	// Problems holds the problems the command found.
	Problems []string `json:"problems"`
}

// doctorModel describes one model of the doctor report.
type doctorModel struct {
	// Task is the task of the model: asr or vad.
	Task string `json:"task"`
	// Provider is the name of the provider that loads the model.
	Provider string `json:"provider"`
	// ID is the identifier of the model.
	ID string `json:"id"`
	// Installed reports whether the model is in the local store.
	Installed bool `json:"installed"`
	// Verification is the verification state of the catalog entry.
	Verification string `json:"verification,omitempty"`
	// License is the license of the model.
	License string `json:"license,omitempty"`
	// Available reports whether the model can be used right now.
	Available bool `json:"available"`
	// Reason explains why the model is not available.
	Reason string `json:"reason,omitempty"`
	// Code is the error code of the reason.
	Code speech.Code `json:"code,omitempty"`
	// Capabilities are the capabilities the provider declares.
	Capabilities speech.ModelCapabilities `json:"capabilities"`
}

// runDoctor runs the doctor command.
func runDoctor(args []string, stdout, stderr io.Writer) int {
	positional, flagArgs := splitArgs(args)
	fs := newFlagSet("doctor", stderr)
	var (
		configPath  = fs.String("config", "", "read the configuration from a YAML file")
		catalogPath = fs.String("catalog", "", "the path of the model catalog")
		cacheDir    = fs.String("model-cache", "", "the root of the model cache")
		asrProvider = fs.String("asr-provider", "", "the recognition provider")
		vadProvider = fs.String("vad-provider", "", "the detection provider")
		format      = fs.String("format", formatText, "text|json")
	)
	fs.Usage = func() {
		fmt.Fprint(stderr, `Usage: voxkite doctor [flags]

Reports what this build and this machine can do: the providers, the models
of the catalog, whether they are installed and whether they can be loaded.

Flags:
`)
		fs.PrintDefaults()
	}
	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fs.Usage()
			return exitOK
		}
		return exitUsage
	}
	if len(positional) != 0 {
		fmt.Fprintf(stderr, "voxkite doctor: no argument is needed\n")
		fs.Usage()
		return exitUsage
	}
	if *format != formatText && *format != formatJSON {
		fmt.Fprintf(stderr, "voxkite doctor: unknown output format %q\n", *format)
		return exitUsage
	}

	env, err := newEnvironment(environmentOptions{
		ConfigPath:  *configPath,
		CatalogPath: *catalogPath,
		CacheDir:    *cacheDir,
		ASRProvider: *asrProvider,
		VADProvider: *vadProvider,
	})
	if err != nil {
		return reportError(stderr, err)
	}

	report := doctorReport{
		SchemaVersion: 1,
		Version:       version,
		Runtime:       "embedded",
		CacheDir:      env.cacheDir(),
		CatalogPath:   env.catalogPath(),
		Problems:      []string{},
	}
	if env.configErr != nil {
		report.Problems = append(report.Problems, env.configErr.Error())
	}
	if env.catalogErr != nil {
		report.Problems = append(report.Problems, env.catalogErr.Error())
	}
	if env.storeErr != nil {
		report.Problems = append(report.Problems, env.storeErr.Error())
	}

	ctx := context.Background()
	report.Models = append(report.Models, env.describeASR(ctx))
	report.Models = append(report.Models, env.describeVAD(ctx))

	unsupported := false
	problems := 0
	for _, m := range report.Models {
		if m.Available {
			continue
		}
		problems++
		report.Problems = append(report.Problems, fmt.Sprintf("%s: %s", m.ID, m.Reason))
		if m.Code == speech.CodeUnsupported {
			unsupported = true
		}
	}

	if *format == formatJSON {
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(report); err != nil {
			return reportError(stderr, err)
		}
	} else {
		writeDoctorText(stdout, report)
	}
	if problems == 0 && len(report.Problems) == 0 {
		return exitOK
	}
	if problems > 0 && unsupported && problems == len(report.Models) {
		// Nothing works because the build does not have the native runtime.
		return exitUnsupported
	}
	return exitFailure
}

// describeASR describes the recognition model.
func (e *environment) describeASR(ctx context.Context) doctorModel {
	entry := doctorModel{
		Task:     "asr",
		Provider: e.asrProviderName,
		ID:       e.asrModelID,
	}
	if e.asrProvider == nil {
		entry.Reason = e.asrProviderErr.Error()
		entry.Code = speech.CodeOf(e.asrProviderErr)
		return entry
	}
	entry.Capabilities = e.asrProvider.Capabilities()
	e.describeEntry(&entry)
	spec := e.specFor(ctx, entry.ID)
	model, err := e.asrProvider.Load(ctx, spec)
	if err != nil {
		entry.Reason = err.Error()
		entry.Code = speech.CodeOf(err)
		return entry
	}
	_ = model.Close()
	entry.Available = true
	return entry
}

// describeVAD describes the detection model.
func (e *environment) describeVAD(ctx context.Context) doctorModel {
	entry := doctorModel{
		Task:     "vad",
		Provider: e.vadProviderName,
		ID:       e.vadModelID,
	}
	if e.vadProvider == nil {
		entry.Reason = e.vadProviderErr.Error()
		entry.Code = speech.CodeOf(e.vadProviderErr)
		return entry
	}
	entry.Capabilities = speech.ModelCapabilities{
		ID:      e.vadModelID,
		Task:    "vad",
		Devices: []string{"cpu"},
	}
	e.describeEntry(&entry)
	spec := e.specFor(ctx, entry.ID)
	model, err := e.vadProvider.Load(ctx, spec)
	if err != nil {
		entry.Reason = err.Error()
		entry.Code = speech.CodeOf(err)
		return entry
	}
	_ = model.Close()
	entry.Available = true
	return entry
}

// describeEntry fills the fields of the entry that come from the catalog.
func (e *environment) describeEntry(entry *doctorModel) {
	if e.catalog == nil {
		return
	}
	catalogEntry, ok := e.catalog.Find(entry.ID, "")
	if !ok {
		return
	}
	entry.Verification = string(catalogEntry.Verification)
	entry.License = catalogEntry.License
	if e.store != nil {
		entry.Installed = e.store.Exists(catalogEntry)
	}
}

// specFor builds the specification of a model for a load attempt.
//
// The resolver is asked first. When it fails — the model is not installed,
// say — a best effort specification is built from the catalog, so that the
// provider can still tell whether it is able to load a model at all. The
// answer of that question is the load error, never the capability table
// (ADR 0001-M).
func (e *environment) specFor(ctx context.Context, modelID string) speech.ModelSpec {
	if resolver := e.resolver(); resolver != nil {
		if spec, err := resolver.Resolve(ctx, modelID); err == nil {
			return spec
		}
	}
	spec := speech.ModelSpec{ID: modelID}
	if e.catalog == nil {
		return spec
	}
	catalogEntry, ok := e.catalog.Find(modelID, "")
	if !ok {
		return spec
	}
	spec.Version = catalogEntry.Version
	if e.store != nil {
		spec.Path = e.store.Dir(catalogEntry.ID, catalogEntry.Version)
	}
	return spec
}

// writeDoctorText writes the doctor report in the plain format.
func writeDoctorText(w io.Writer, report doctorReport) {
	fmt.Fprintf(w, "voxkite doctor\n")
	fmt.Fprintf(w, "  version:     %s\n", report.Version)
	fmt.Fprintf(w, "  runtime:     %s\n", report.Runtime)
	fmt.Fprintf(w, "  model cache: %s\n", report.CacheDir)
	fmt.Fprintf(w, "  catalog:     %s\n", report.CatalogPath)
	for _, m := range report.Models {
		fmt.Fprintf(w, "\n  %s %s\n", m.Task, m.ID)
		fmt.Fprintf(w, "      provider:     %s\n", m.Provider)
		fmt.Fprintf(w, "      installed:    %s\n", yesNo(m.Installed))
		if m.Verification != "" {
			fmt.Fprintf(w, "      verification: %s\n", m.Verification)
		}
		if m.License != "" {
			fmt.Fprintf(w, "      license:      %s\n", m.License)
		}
		fmt.Fprintf(w, "      available:    %s\n", yesNo(m.Available))
		if m.Reason != "" {
			fmt.Fprintf(w, "      reason:       %s\n", m.Reason)
		}
		fmt.Fprintf(w, "      capabilities: streaming=%s languages=%s\n",
			m.Capabilities.Streaming, strings.Join(m.Capabilities.Languages, ","))
	}
	if len(report.Problems) > 0 {
		fmt.Fprintf(w, "\n  problems:\n")
		for _, problem := range report.Problems {
			fmt.Fprintf(w, "    - %s\n", problem)
		}
	}
}

// yesNo renders a boolean for the plain output.
func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

// cacheDir returns the root of the model cache.
func (e *environment) cacheDir() string {
	if e.store != nil {
		return e.store.Root()
	}
	return ""
}

// catalogPath returns the path of the model catalog.
func (e *environment) catalogPath() string {
	return e.catalogPathUsed
}
