package fnv1a

import (
	"hash/fnv"
	"strconv"
	"strings"
	"testing"
)

func TestFNV1aHexString(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"", "cbf29ce484222325"},
		{"a", "af63dc4c8601ec8c"},
		{"hello", "a430d84680aabd0b"},
		{"foobar", "85944171f73967e8"},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			if got := FNV1aHexString(tt.input); got != tt.want {
				t.Errorf("FNV1aHexString(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
}

func TestFNV1aHexStringMatchesStandardLibrary(t *testing.T) {
	inputs := []string{"\x00\xff\x80", "é世🙂", strings.Repeat("long input", 1000)}
	for i := 0; i < 256; i++ {
		inputs = append(inputs, string([]byte{byte(i)}))
		inputs = append(inputs, strconv.Itoa(i))
	}
	shortHashSeen := false
	for _, input := range inputs {
		h := fnv.New64a()
		_, _ = h.Write([]byte(input))
		want := strconv.FormatUint(h.Sum64(), 16)
		got := FNV1aHexString(input)
		if got != want {
			t.Errorf("FNV1aHexString(%q) = %q, want %q", input, got, want)
		}
		shortHashSeen = shortHashSeen || len(want) < 16
	}
	if !shortHashSeen {
		t.Fatal("test inputs did not exercise a hash with leading zeroes")
	}
}