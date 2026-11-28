package cronexpr

import (
	"testing"
)

func TestNormalizeRewritesNonPortableFields(t *testing.T) {
	for expression, want := range map[string]string{
		"0 3 * * 7":   "0 3 * * 0",
		"0 3 * * 5-7": "0 3 * * 5-6,0",
		"0 3 * * 1,7": "0 3 * * 1,0",
		"0 2 ? * ?":   "0 2 * * *",
		"0 3 * * 1-5": "0 3 * * 1-5",
		"0 0 29 2 *":  "0 0 29 2 *",
	} {
		got, err := Normalize(expression)
		if err != nil || got != want {
			t.Errorf("Normalize(%q) = %q, %v; want %q", expression, got, err, want)
		}
	}
}

func TestNormalizeRejectsExpressionThatNeverFires(t *testing.T) {
	if got, err := Normalize("0 0 31 2 *"); err == nil {
		t.Fatalf("Normalize accepted February 31 as %q", got)
	}
}
