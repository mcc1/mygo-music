package speech

import "testing"

// Qwen3-ASR's header is dropped from what is written down. Regression:
// sherpa-onnx 2.0.1 left "language Chinese<asr_text>" in front of some
// 1.7B results (about one in fourteen short clips), and it showed in the
// captions.
func TestSpokenTextDropsQwenHeader(t *testing.T) {
	for in, want := range map[string]string{
		"language Chinese<asr_text>一心一路。":   "一心一路。",
		"language English<asr_text> Hello.": "Hello.",
		"language None<asr_text>":           "",
		"在國小的教材裡就有提到。":                      "在國小的教材裡就有提到。",
		" 他說 language 這個字。":                 "他說 language 這個字。",
	} {
		if got := spokenText(in); got != want {
			t.Errorf("spokenText(%q) = %q, want %q", in, got, want)
		}
	}
}
