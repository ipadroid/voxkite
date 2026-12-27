// Package wake defines the local, private keyword worker protocol and its pinned assets.
package wake

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	ModelID       = "kws-zipformer-zh-en-int8"
	Version       = "2025-12-20"
	Model         = "sherpa-onnx-kws-zipformer-zh-en-3M-2025-12-20"
	ArchiveSHA256 = "68447f4fbc67e70eee3a93961f36e81e98f47aef73ce7e7ca00885c6cd3616a6"
	ArchiveSize   = 32885699
	Encoder       = "encoder-epoch-13-avg-2-chunk-8-left-64.int8.onnx"
	Decoder       = "decoder-epoch-13-avg-2-chunk-8-left-64.onnx"
	Joiner        = "joiner-epoch-13-avg-2-chunk-8-left-64.int8.onnx"
	Lexicon       = "en.phone"
	Tokens        = "tokens.txt"
	Chinese       = "小助手开始听写"
	English       = "Hello voice assistant"
	FrameBytes    = 1280
	Ready         = 'R'
	Miss          = '0'
	Hit           = '1'
)

// Sizes is the allowlist for extraction. No other archive members are installed.
func Sizes() map[string]int64 {
	return map[string]int64{Encoder: 4600657, Decoder: 759829, Joiner: 86629, Tokens: 1928, Lexicon: 3330061}
}

var hashes = map[string]string{
	Lexicon: "f7000ec3a90544c0c7c16090d8951779c2b322e14dad5006290f498567d439ea",
	Encoder: "2ca84d6bfe73e1ea3c9c49f600f7cad1c9ddd423c53c906b8bfe802444dd78d5",
	Decoder: "63a22dd60f40fff082ac3e09afa507f6787da36df76ded2fbe145fa233e22c21",
	Joiner:  "190d4067b4cc20b72a42a1916e69d92052000fb7051a427ebb1bc72a69207dc1",
	Tokens:  "2d3f32311f9b692b964da3c90e830258d3e78e013cb0c992dbfb15cd5a1a71b0",
}

// FileHash exposes only the digest of an allowlisted release file.
func FileHash(name string) string { return hashes[name] }

// Valid checks every file before native code is allowed to open the model.
func Valid(dir string) bool {
	if dir == "" {
		return false
	}
	for name, n := range Sizes() {
		path := filepath.Join(dir, name)
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Size() != n {
			return false
		}
		f, err := os.Open(path)
		if err != nil {
			return false
		}
		h := sha256.New()
		count, err := io.Copy(h, io.LimitReader(f, n+1))
		if closeErr := f.Close(); err != nil || closeErr != nil || count != n || hex.EncodeToString(h.Sum(nil)) != hashes[name] {
			return false
		}
	}
	return true
}

// ValidPhones prevents unknown phonemes and custom keyword syntax from
// reaching the native parser. Only plain sequences from the pinned token set pass.
func ValidPhones(dir, phones string) bool {
	if len(phones) == 0 || len(phones) > 1024 || strings.Join(strings.Fields(phones), " ") != phones {
		return false
	}
	data, err := os.ReadFile(filepath.Join(dir, Tokens))
	if err != nil {
		return false
	}
	vocab := map[string]bool{}
	for _, line := range strings.Split(string(data), "\n") {
		if tok, _, ok := strings.Cut(line, " "); ok && !strings.HasPrefix(tok, "<") {
			vocab[tok] = true
		}
	}
	for _, phone := range strings.Fields(phones) {
		if !vocab[phone] {
			return false
		}
	}
	return true
}
