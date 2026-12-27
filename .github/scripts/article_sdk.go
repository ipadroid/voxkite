// Command article_sdk checks the Go client against the local test server.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ipadroid/voxkite/pkg/client"
	"github.com/ipadroid/voxkite/pkg/speech"
)

func check() error {
	dir, port, article := os.Args[1], os.Args[2], os.Args[3]
	raw, err := os.ReadFile(filepath.Join(dir, os.Args[4]+".json"))
	if err != nil {
		return err
	}
	var tokens struct{ Inference string }
	if json.Unmarshal(raw, &tokens) != nil || tokens.Inference == "" {
		return errors.New("missing inference credentials")
	}
	c, err := client.New(client.Options{
		Endpoint: "http://127.0.0.1:" + port,
		Token:    func(context.Context) (string, error) { return tokens.Inference, nil },
	})
	if err != nil {
		return err
	}
	data, err := os.ReadFile(filepath.Join(dir, "article.wav"))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	req := speech.TranscribeRequest{Model: speech.WordTimestampModel, Language: "en", Audio: bytes.NewReader(data), WordTimestamps: true}
	tr, err := c.Transcribe(ctx, req)
	if err != nil {
		return err
	}
	if len(tr.Words) != 15 || len(tr.Segments) != 2 {
		return errors.New("unexpected transcript dimensions")
	}
	req.Audio = bytes.NewReader(data)
	req.WordTimestamps = false
	a, err := c.Align(ctx, req, article)
	if err != nil {
		return err
	}
	if a.MatchedWords != 15 || a.Coverage != 1 || len(a.Sentences) != 2 {
		return errors.New("incomplete article")
	}
	for i, w := range a.Words {
		if w.Start == nil || w.End == nil || *w.Start != tr.Words[i].Start || *w.End != tr.Words[i].End {
			return fmt.Errorf("inconsistent anchor at word %d", i)
		}
	}
	return nil
}

func main() {
	if len(os.Args) != 5 {
		os.Exit(2)
	}
	if err := check(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("Go SDK passed")
}
