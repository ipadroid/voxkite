package worker

import (
	"strings"
	"sync"
	"testing"
)

func TestLogSinkCompleteLines(t *testing.T) {
	home := "/private/" + strings.Repeat("secret", 70)
	t.Setenv("HOME", home)
	for _, chunk := range []int{1, 127, 256, 511, 8192} {
		sink := newLogSink()
		input := "prefix " + home + "/model\n" + strings.Repeat("z", 8193) + home + "\nnext " + home
		for i := 0; i < len(input); i += chunk {
			end := i + chunk
			if end > len(input) {
				end = len(input)
			}
			if _, err := sink.Write([]byte(input[i:end])); err != nil {
				t.Fatal(err)
			}
		}
		if err := sink.Close(); err != nil {
			t.Fatal(err)
		}
		if err := sink.Close(); err != nil {
			t.Fatal(err)
		}
		if got := sink.String(); got != "prefix $HOME/model\nnext $HOME" {
			t.Fatalf("chunk %d: got %q", chunk, got)
		}
		if sink.Dropped() != int64(8193+len(home)+1) {
			t.Fatalf("chunk %d: dropped %d", chunk, sink.Dropped())
		}
	}
}

func TestLogSinkLimitAndConcurrentWriters(t *testing.T) {
	sink := newLogSink()
	sink.limit = 4
	if _, err := sink.Write([]byte("abcd\n")); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_, _ = sink.Write([]byte("more\n"))
				_ = sink.String()
				_ = sink.Dropped()
			}
		}()
	}
	wg.Wait()
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	if got := sink.String(); got != "abcd" {
		t.Fatalf("got %q", got)
	}
	if got := sink.Dropped(); got != 1+8*100*5 {
		t.Fatalf("dropped %d", got)
	}
}

func TestLogSinkLineBoundaries(t *testing.T) {
	t.Setenv("HOME", "/private/example-user")
	for _, terminated := range []bool{false, true} {
		for _, size := range []int{8192, 8193} {
			sink := newLogSink()
			input := strings.Repeat("a", size)
			if terminated {
				input += "\n"
			}
			if _, err := sink.Write([]byte(input)); err != nil {
				t.Fatal(err)
			}
			if len(sink.line) > 8192 {
				t.Fatalf("buffered %d bytes", len(sink.line))
			}
			if size > 8192 && len(sink.line) != 0 {
				t.Fatal("oversized raw line retained")
			}
			if err := sink.Close(); err != nil {
				t.Fatal(err)
			}
			want := input
			if size > 8192 {
				want = ""
			}
			if got := sink.String(); got != want {
				t.Fatalf("size %d terminated %v: output length %d", size, terminated, len(got))
			}
			if size > 8192 && sink.Dropped() != int64(len(input)) {
				t.Fatalf("dropped %d", sink.Dropped())
			}
		}
	}
}
