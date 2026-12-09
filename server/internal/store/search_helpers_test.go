package store

import (
	"testing"
)

func TestFulltextPhraseSanitizesOperators(t *testing.T) {
	got := fulltextPhrase(`+foo -bar* (baz) ~qux @x`)
	if got != `"foo bar baz qux x"` {
		t.Fatalf("unexpected phrase: %q", got)
	}
}

func TestFulltextPhraseFallsBackForShortOrOperatorOnly(t *testing.T) {
	for _, kw := range []string{"a", "++", `""`, " * "} {
		if got := fulltextPhrase(kw); got != "" {
			t.Fatalf("kw %q: want empty phrase, got %q", kw, got)
		}
	}
}
