package speech

// PunctuationModelID identifies the local bilingual CT-Transformer.
const PunctuationModelID = "ct-transformer-zh-en-int8"

// MaxPunctuationRunes bounds a single confirmed caption segment.
const MaxPunctuationRunes = 2048

// PunctuationRequest contains a confirmed text segment. Assessment is prohibited.
type PunctuationRequest struct {
	Text    string  `json:"text"`
	Purpose Purpose `json:"purpose,omitempty"`
}

// PunctuationResponse preserves the source text and adds only safe punctuation.
type PunctuationResponse struct {
	Text string `json:"text"`
}
