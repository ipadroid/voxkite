package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"time"
	"unicode/utf8"

	"github.com/ipadroid/voxkite/pkg/client"
	"github.com/ipadroid/voxkite/pkg/speech"
)

const embedInputFileLimit = 128 * 1024

func runEmbed(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return runEmbedContext(ctx, args, stdout, stderr)
}

func runEmbedContext(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("embed", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	endpoint := fs.String("endpoint", "", "service base URL")
	configPath := fs.String("config", "", "local Embedded configuration")
	catalogPath := fs.String("catalog", "", "local model catalog")
	cacheDir := fs.String("model-cache", "", "local model cache")
	model := fs.String("model", "", "model ID")
	profile := fs.String("profile", "", "embedding profile")
	dimensions := fs.Int("dimensions", 0, "output dimensions")
	text := fs.String("text", "", "input text")
	inputFile := fs.String("input-file", "", "JSON string array")
	fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stderr, "Usage: voxkite embed (--endpoint <url> | --config <yaml> [--catalog <path>] [--model-cache <path>]) --model <id> --profile <profile> [--dimensions n] (--text <text> | --input-file <JSON string[]>) [--json]")
			return exitOK
		}
		fmt.Fprintln(stderr, "voxkite embed: invalid arguments")
		return exitUsage
	}
	set := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	local := set["config"]
	if fs.NArg() != 0 || local == set["endpoint"] || (local && *configPath == "") ||
		(!local && (set["catalog"] || set["model-cache"])) || !set["model"] || !set["profile"] || set["text"] == set["input-file"] || *dimensions < 0 {
		fmt.Fprintln(stderr, "voxkite embed: invalid arguments")
		return exitUsage
	}
	var input []string
	if set["text"] {
		input = []string{*text}
	} else {
		f, err := os.Open(*inputFile)
		if err != nil {
			fmt.Fprintln(stderr, "voxkite embed: invalid input file")
			return exitUsage
		}
		data, readErr := io.ReadAll(io.LimitReader(f, embedInputFileLimit+1))
		closeErr := f.Close()
		if readErr != nil || closeErr != nil || len(data) > embedInputFileLimit || !utf8.Valid(data) {
			fmt.Fprintln(stderr, "voxkite embed: invalid input file")
			return exitUsage
		}
		var raw []json.RawMessage
		if json.Unmarshal(data, &raw) != nil || raw == nil {
			fmt.Fprintln(stderr, "voxkite embed: invalid input file")
			return exitUsage
		}
		input = make([]string, len(raw))
		for i, item := range raw {
			if string(item) == "null" || json.Unmarshal(item, &input[i]) != nil {
				fmt.Fprintln(stderr, "voxkite embed: invalid input file")
				return exitUsage
			}
		}
	}
	request := speech.EmbeddingRequest{Model: *model, Input: input, Profile: speech.EmbeddingProfile(*profile), Dimensions: *dimensions}
	var result speech.EmbeddingResponse
	var err error
	if local {
		result, err = embedLocal(ctx, environmentOptions{ConfigPath: *configPath, CatalogPath: *catalogPath, CacheDir: *cacheDir}, request)
	} else {
		var c *client.Client
		c, err = client.New(client.Options{Endpoint: *endpoint, Token: func(context.Context) (string, error) { return os.Getenv("VOXKITE_TOKEN"), nil }})
		if err == nil {
			result, err = c.Embed(ctx, request)
		}
	}
	if err != nil {
		return reportError(stderr, err)
	}
	if err := json.NewEncoder(stdout).Encode(result); err != nil {
		fmt.Fprintln(stderr, "voxkite embed: output failed")
		return exitFailure
	}
	return exitOK
}

func embedLocal(ctx context.Context, env environmentOptions, req speech.EmbeddingRequest) (_ speech.EmbeddingResponse, retErr error) {
	runtime, err := newServeRuntime(serveRuntimeOptions{Mode: "embedded", Environment: env})
	if err != nil {
		return speech.EmbeddingResponse{}, err
	}
	defer func() { retErr = errors.Join(retErr, runtime.Close()) }()
	if runtime.embedding == nil {
		return speech.EmbeddingResponse{}, speech.NewError(speech.CodeUnavailable, "local embedding must be enabled in configuration")
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := runtime.Start(ctx); err != nil {
		return speech.EmbeddingResponse{}, err
	}
	return runtime.embedding.Embed(ctx, req)
}
