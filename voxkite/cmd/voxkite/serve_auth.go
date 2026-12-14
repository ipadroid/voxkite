package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/ipadroid/voxkite/pkg/speech"
	"github.com/ipadroid/voxkite/server/middleware"
)

var errServeAuth = errors.New("credentials unavailable")

func loadServeAuth(path string) (middleware.Authenticator, error) {
	data, err := readServeCredentials(path)
	if errors.Is(err, os.ErrNotExist) {
		if err = createServeCredentials(path, rand.Reader); err == nil {
			data, err = readServeCredentials(path)
		}
	}
	if err != nil {
		return nil, errServeAuth
	}
	tokens, err := parseServeCredentials(data)
	if err != nil {
		return nil, errServeAuth
	}
	inference := sha256.Sum256([]byte(tokens["inference"]))
	admin := sha256.Sum256([]byte(tokens["admin"]))
	return func(_ context.Context, token string) (middleware.Scopes, error) {
		digest := sha256.Sum256([]byte(token))
		inf := subtle.ConstantTimeCompare(digest[:], inference[:])
		adm := subtle.ConstantTimeCompare(digest[:], admin[:])
		if inf == 1 {
			return middleware.NewScopes(middleware.ScopeInference), nil
		}
		if adm == 1 {
			return middleware.NewScopes(middleware.ScopeAdmin), nil
		}
		return nil, speech.ErrUnauthenticated
	}, nil
}

func readServeCredentials(path string) ([]byte, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || before.Mode().Perm()&0077 != 0 {
		return nil, errServeAuth
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errServeAuth
	}
	after, err := f.Stat()
	if err != nil || !after.Mode().IsRegular() || after.Mode().Perm()&0077 != 0 || !os.SameFile(before, after) {
		if closeErr := f.Close(); closeErr != nil {
			return nil, errServeAuth
		}
		return nil, errServeAuth
	}
	data, err := io.ReadAll(io.LimitReader(f, 4097))
	closeErr := f.Close()
	if err != nil || closeErr != nil || len(data) > 4096 {
		return nil, errServeAuth
	}
	return data, nil
}

func createServeCredentials(path string, random io.Reader) (err error) {
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return errServeAuth
	}
	var a, b [32]byte
	if _, err = io.ReadFull(random, a[:]); err != nil {
		return errServeAuth
	}
	if _, err = io.ReadFull(random, b[:]); err != nil || a == b {
		return errServeAuth
	}
	data, err := json.Marshal(map[string]string{"inference": base64.RawURLEncoding.EncodeToString(a[:]), "admin": base64.RawURLEncoding.EncodeToString(b[:])})
	if err != nil {
		return errServeAuth
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".voxkite-credentials-*")
	if err != nil {
		return errServeAuth
	}
	name := f.Name()
	defer func() {
		if removeErr := os.Remove(name); removeErr != nil {
			err = errServeAuth
		}
	}()
	if _, err = f.Write(data); err != nil {
		if closeErr := f.Close(); closeErr != nil {
			return errServeAuth
		}
		return errServeAuth
	}
	if err = f.Sync(); err != nil {
		if closeErr := f.Close(); closeErr != nil {
			return errServeAuth
		}
		return errServeAuth
	}
	if err = f.Close(); err != nil {
		return errServeAuth
	}
	if err = os.Link(name, path); err != nil && !errors.Is(err, os.ErrExist) {
		return errServeAuth
	}
	return nil
}

func parseServeCredentials(data []byte) (map[string]string, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, errServeAuth
	}
	values := make(map[string]string, 2)
	for dec.More() {
		keyToken, err := dec.Token()
		if err != nil {
			return nil, errServeAuth
		}
		key, ok := keyToken.(string)
		if !ok || (key != "inference" && key != "admin") {
			return nil, errServeAuth
		}
		if _, exists := values[key]; exists {
			return nil, errServeAuth
		}
		var value string
		if err = dec.Decode(&value); err != nil {
			return nil, errServeAuth
		}
		raw, err := base64.RawURLEncoding.Strict().DecodeString(value)
		if err != nil || len(raw) != 32 || base64.RawURLEncoding.EncodeToString(raw) != value {
			return nil, errServeAuth
		}
		values[key] = value
	}
	tok, err = dec.Token()
	if err != nil || tok != json.Delim('}') || len(values) != 2 || values["admin"] == values["inference"] {
		return nil, errServeAuth
	}
	if _, err = dec.Token(); err != io.EOF {
		return nil, errServeAuth
	}
	return values, nil
}
