package moderation

import "testing"

func TestFilter(t *testing.T) {
	f := NewFilter([]string{"homework"})
	cases := map[string]bool{
		"Our science project":    false,
		"what the SHIT":          true,
		"sh1t happens":           true,
		"no more homework!":      true,  // extra word from config
		"Scunthorpe and classic": false, // whole words only
		"":                       false,
	}
	for text, blocked := range cases {
		if got := f.Blocked(text) != ""; got != blocked {
			t.Errorf("Blocked(%q) = %v, want %v", text, got, blocked)
		}
	}
}
