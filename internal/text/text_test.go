package text

import "testing"

func TestReveal(t *testing.T) {
	for in, want := range map[string]string{
		"plain é 日本\n\ttext": "plain é 日本\n\ttext",
		"a\U000E0041b":       `a\u{E0041}b`,
		"x y ":               `x\u{2028}y\u{2029}`,
		"‮abc​":              `\u{202E}abc\u{200B}`,
		"\x1b[2K\r":          `\u{001B}[2K\u{000D}`,
		"v️ㅤ":                `v\u{FE0F}\u{3164}`,
	} {
		if got := Reveal(in); got != want {
			t.Errorf("Reveal(%q) = %q, want %q", in, got, want)
		}
	}
}
