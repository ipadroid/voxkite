package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strings"
	"time"

	"github.com/ipadroid/voxkite/internal/config"
	"github.com/ipadroid/voxkite/internal/model"
	"github.com/ipadroid/voxkite/pkg/speech"
)

type modelListEntry struct {
	ID           string             `json:"id"`
	Version      string             `json:"version"`
	Task         string             `json:"task"`
	Provider     string             `json:"provider"`
	Verification model.Verification `json:"verification"`
	Installed    bool               `json:"installed"`
}

func runModels(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || (args[0] != "pull" && args[0] != "import" && args[0] != "load" && args[0] != "unload" && args[0] != "remove") {
		return runModelsWith(context.Background(), nil, args, stdout, stderr)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return runModelsWith(ctx, nil, args, stdout, stderr)
}

func runModelsWith(ctx context.Context, client *http.Client, args []string, stdout, stderr io.Writer) int {
	usage := func(w io.Writer) {
		fmt.Fprint(w, "Usage: voxkite models list [flags]\n       voxkite models verify <id> [--version <version>] [flags]\n       voxkite models pull <id> [--version <version>] [flags]\n       voxkite models import <path> --model <id> [--version <version>] [flags]\n       voxkite models load <id> [flags]\n       voxkite models unload <id> [flags]\n       voxkite models remove <id> [--version <version>] [flags]\n")
	}
	if len(args) == 0 {
		usage(stderr)
		return exitUsage
	}
	if args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		if len(args) != 1 {
			usage(stderr)
			return exitUsage
		}
		usage(stdout)
		return exitOK
	}
	command := args[0]
	if command == "load" || command == "unload" {
		return runModelsManage(ctx, client, command, args[1:], stdout, stderr)
	}
	if command != "list" && command != "verify" && command != "pull" && command != "import" && command != "remove" {
		fmt.Fprintf(stderr, "voxkite models: unknown command %q\n", command)
		usage(stderr)
		return exitUsage
	}
	positional, flagArgs := splitArgs(args[1:])
	fs := newFlagSet("models "+command, stderr)
	configPath := fs.String("config", "", "read the configuration from a YAML file")
	catalogPath := fs.String("catalog", "", "the path of the model catalog")
	cacheDir := fs.String("model-cache", "", "the root of the model cache")
	format := fs.String("format", formatText, "text|json")
	var version *string
	if command == "verify" || command == "pull" || command == "import" || command == "remove" {
		version = fs.String("version", "", "the model version")
	}
	var modelID *string
	if command == "import" {
		modelID = fs.String("model", "", "the catalog model ID")
	}
	fs.Usage = func() { usage(stderr); fmt.Fprintln(stderr, "\nFlags:"); fs.PrintDefaults() }
	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	if (command == "list" && len(positional) != 0) || (command != "list" && len(positional) != 1) {
		fs.Usage()
		return exitUsage
	}
	if command == "import" && strings.TrimSpace(*modelID) == "" {
		fmt.Fprintln(stderr, "voxkite models import: --model is required")
		return exitUsage
	}
	if *format != formatText && *format != formatJSON {
		fmt.Fprintf(stderr, "voxkite models %s: unknown output format %q\n", command, *format)
		return exitUsage
	}
	cfg := config.Default()
	if *configPath != "" {
		loaded, err := config.Load(*configPath)
		if err != nil {
			return reportError(stderr, err)
		}
		cfg = loaded
	}
	catalog, err := model.Load(resolveCatalogPath(*catalogPath, cfg.Models.Catalog))
	if err != nil {
		return reportError(stderr, err)
	}
	storeOptions := model.StoreOptions{Root: firstNonEmpty(*cacheDir, defaultCacheDir())}
	if command == "remove" {
		storeOptions.LockTimeout = 250 * time.Millisecond
	}
	store, err := model.NewStore(storeOptions)
	if err != nil {
		return reportError(stderr, err)
	}
	if command == "list" {
		entries := append([]model.Entry(nil), catalog.Entries...)
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].ID == entries[j].ID {
				return entries[i].Version < entries[j].Version
			}
			return entries[i].ID < entries[j].ID
		})
		result := struct {
			Models []modelListEntry `json:"models"`
		}{Models: make([]modelListEntry, 0, len(entries))}
		for _, e := range entries {
			if e.Version == "." || e.Version == ".." || strings.ContainsAny(e.Version, "/\\\x00") {
				return reportError(stderr, speech.NewError(speech.CodeInvalidArgument, "model %q has an unsafe version", e.ID))
			}
			result.Models = append(result.Models, modelListEntry{e.ID, e.Version, e.Task, e.Provider, e.Verification, store.Exists(e)})
		}
		if *format == formatJSON {
			enc := json.NewEncoder(stdout)
			enc.SetIndent("", "  ")
			if err := enc.Encode(result); err != nil {
				return reportError(stderr, err)
			}
		} else {
			for _, e := range result.Models {
				if _, err := fmt.Fprintf(stdout, "%s %s  task=%s provider=%s verification=%s installed=%s\n", e.ID, e.Version, e.Task, e.Provider, e.Verification, yesNo(e.Installed)); err != nil {
					return reportError(stderr, err)
				}
			}
		}
		return exitOK
	}
	id := positional[0]
	if command == "import" {
		id = *modelID
	}
	entry, ok := catalog.Find(id, *version)
	if !ok {
		if *version == "" {
			count := 0
			for _, e := range catalog.Entries {
				if e.ID == id {
					count++
				}
			}
			if count > 1 {
				return reportError(stderr, speech.NewError(speech.CodeInvalidArgument, "model %q has multiple versions; specify --version", id))
			}
		}
		return reportError(stderr, speech.NewError(speech.CodeModelNotFound, "model %q version %q is not in the catalog", id, *version))
	}
	if command == "remove" {
		return removeModel(ctx, store, entry, *format, stdout, stderr)
	}
	if command == "import" {
		return importModel(ctx, store, entry, positional[0], *format, stdout, stderr)
	}
	if command == "pull" {
		return pullModel(ctx, client, store, entry, cfg.Models.AllowUnverified, *format, stdout, stderr)
	}
	if err := store.Verify(context.Background(), entry); err != nil {
		return reportError(stderr, err)
	}
	if *format == formatJSON {
		result := struct {
			ID       string `json:"id"`
			Version  string `json:"version"`
			Verified bool   `json:"verified"`
		}{entry.ID, entry.Version, true}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(result); err != nil {
			return reportError(stderr, err)
		}
	} else {
		if _, err := fmt.Fprintf(stdout, "%s %s  verified=yes\n", entry.ID, entry.Version); err != nil {
			return reportError(stderr, err)
		}
	}
	return exitOK
}

func writeModelInstalled(stdout io.Writer, entry model.Entry, format string) error {
	if format == formatJSON {
		result := struct {
			ID        string `json:"id"`
			Version   string `json:"version"`
			Installed bool   `json:"installed"`
		}{entry.ID, entry.Version, true}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(result)
	}
	_, err := fmt.Fprintf(stdout, "%s %s  installed=yes\n", entry.ID, entry.Version)
	return err
}
