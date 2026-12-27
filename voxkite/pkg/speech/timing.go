package speech

// WordTimestampModel is the offline English model with measured token durations.
const WordTimestampModel = "parakeet-tdt-0.6b-v3-int8"

const (
	// MaxTimedWords bounds both sides of the article alignment.
	MaxTimedWords = 4096
	// MaxReferenceBytes limits the UTF-8 reference before tokenization.
	MaxReferenceBytes = 64 << 10
)

// Word is a spoken word on the original audio timeline, in seconds [Start, End).
type Word struct {
	Word  string  `json:"word"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
}

// ReferenceSpan indexes Unicode code points in the original article.
// Both character offsets and seconds use half-open intervals.
// Unknown times are encoded as null, including on silent audio.
type ReferenceSpan struct {
	StartChar int      `json:"start_char"`
	EndChar   int      `json:"end_char"`
	Start     *float64 `json:"start"`
	End       *float64 `json:"end"`
}

// AlignedWord preserves the original spelling, even without a time match.
type AlignedWord struct {
	ReferenceSpan
	Word string `json:"word"`
}

// AlignedSentence spans the first through last matched word in a sentence.
// WordCount includes unmatched words, while MatchedWords counts timed words.
type AlignedSentence struct {
	ReferenceSpan
	Text         string `json:"text"`
	MatchedWords int    `json:"matched_words"`
	WordCount    int    `json:"word_count"`
}

// Alignment keeps reference text and speech recognition output separate.
type Alignment struct {
	Text         string            `json:"text"`
	RawText      string            `json:"raw_text"`
	Words        []AlignedWord     `json:"words"`
	Sentences    []AlignedSentence `json:"sentences"`
	MatchedWords int               `json:"matched_words"`
	Coverage     float64           `json:"coverage"`
}
