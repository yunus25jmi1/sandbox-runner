package ids_test

import (
	"strings"
	"testing"

	"sandbox-runner/internal/ids"
)

func TestValidUUID(t *testing.T) {
	tests := []struct {
		name string
		id   string
		want bool
	}{
		{name: "canonical", id: "00000000-0000-4000-8000-0000000000ab", want: true},
		{name: "all hex letters", id: "abcdefab-1234-4abc-8def-abcdefabcdef", want: true},
		{name: "uppercase rejected", id: "ABCDEFAB-1234-4ABC-8DEF-ABCDEFABCDEF", want: false},
		{name: "empty", id: "", want: false},
		{name: "short", id: "1234", want: false},
		{name: "no hyphens", id: "00000000000040008000000000000000", want: false},
		{name: "non hex", id: "00000000-0000-4000-8000-00000000000g", want: false},
		{name: "hyphen misplaced", id: "000000000-000-4000-8000-0000000000ab", want: false},
		{name: "too long", id: "00000000-0000-4000-8000-0000000000ab0", want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ids.ValidUUID(tt.id); got != tt.want {
				t.Fatalf("ValidUUID(%q) = %v, want %v", tt.id, got, tt.want)
			}
		})
	}
	if ids.ValidUUID(strings.Repeat("a", 36)) {
		t.Fatal("ValidUUID accepted 36 unseparated characters")
	}
}
