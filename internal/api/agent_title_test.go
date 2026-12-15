package api

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateTitleKeepsValidUTF8(t *testing.T) {
	t.Run("short chinese unchanged", func(t *testing.T) {
		prompt := "  现在这个故障说明了什么？  "
		if got := truncateTitle(prompt); got != "现在这个故障说明了什么？" {
			t.Fatalf("truncateTitle() = %q", got)
		}
	})

	t.Run("long chinese truncated by rune", func(t *testing.T) {
		got := truncateTitle(strings.Repeat("诊", 100))
		if !utf8.ValidString(got) {
			t.Fatalf("truncateTitle() returned invalid UTF-8: %q", got)
		}
		if runes := utf8.RuneCountInString(got); runes != 80 {
			t.Fatalf("truncateTitle() rune count = %d, want 80", runes)
		}
	})
}
