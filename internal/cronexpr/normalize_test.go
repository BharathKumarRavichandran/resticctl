package cronexpr

import (
	"testing"
	"time"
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

func TestDueUsesCronDayFieldSemantics(t *testing.T) {
	lastSuccess := time.Date(2026, 11, 1, 0, 30, 0, 0, time.UTC)
	for _, test := range []struct {
		expression string
		now        time.Time
		due        bool
	}{
		// Cron runs */2 with a weekday only on odd days that are Mondays.
		{"0 0 */2 * MON", time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC), false},
		{"0 0 */2 * MON", time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC), true},
		// Two restricted day fields still match either day.
		{"0 0 3 * MON", time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC), true},
	} {
		due, err := Due(test.expression, &lastSuccess, test.now)
		if err != nil || due != test.due {
			t.Errorf("Due(%q, %s) = %t, %v; want %t", test.expression, test.now.Format(time.DateOnly), due, err, test.due)
		}
	}
}
