package cronexpr

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/robfig/cron/v3"
)

var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

func Normalize(expression string) (string, error) {
	if strings.ContainsAny(expression, "\r\n\x00") {
		return "", errors.New("cron expression contains an invalid character")
	}
	expression = expandAlias(strings.TrimSpace(expression))
	fields := strings.Fields(expression)
	if len(fields) != 5 {
		return "", errors.New("schedule must be a five-field cron expression")
	}
	for index, field := range fields {
		// The parser accepts Quartz '?', which crontab rejects.
		if field == "?" {
			fields[index] = "*"
		}
	}
	fields[4] = portableSunday(fields[4])
	normalized := strings.Join(fields, " ")
	schedule, err := parser.Parse(normalized)
	if err != nil {
		return "", fmt.Errorf("invalid cron expression: %w", err)
	}
	if schedule.Next(neverFiresReference).IsZero() {
		return "", errors.New("cron expression never fires")
	}
	return normalized, nil
}

// The parser searches five years ahead, which covers every leap day.
var neverFiresReference = time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)

// portableSunday rewrites day-of-week 7, which cron and launchd accept as
// Sunday, to 0, the only form the parser accepts.
func portableSunday(field string) string {
	items := strings.Split(field, ",")
	for index, item := range items {
		switch {
		case item == "7":
			items[index] = "0"
		case strings.HasSuffix(item, "-7") && !strings.Contains(item, "/"):
			start := strings.TrimSuffix(item, "-7")
			if start == "7" {
				items[index] = "0"
			} else {
				items[index] = start + "-6,0"
			}
		}
	}
	return strings.Join(items, ",")
}

func expandAlias(expression string) string {
	alias := strings.TrimPrefix(strings.ToLower(expression), "@")
	switch alias {
	case "hourly":
		return "0 * * * *"
	case "daily":
		return "0 0 * * *"
	case "weekly":
		return "0 0 * * 0"
	case "monthly":
		return "0 0 1 * *"
	case "yearly", "annually":
		return "0 0 1 1 *"
	default:
		return expression
	}
}

func Fields(expression string) ([]string, error) {
	normalized, err := Normalize(expression)
	if err != nil {
		return nil, err
	}
	return strings.Fields(normalized), nil
}

// HasRestrictedDayFields reports cron expressions whose day-of-month and
// day-of-week restrictions require standard cron OR semantics.
func HasRestrictedDayFields(expression string) (bool, error) {
	normalized, err := Normalize(expression)
	if err != nil {
		return false, err
	}
	schedule, err := parser.Parse(normalized)
	if err != nil {
		return false, err
	}
	// The parser marks wildcard day fields with the highest bit, including
	// equivalent forms such as ? and */1. Their day restrictions are ANDed.
	const wildcardBit = uint64(1) << 63
	calendar := schedule.(*cron.SpecSchedule)
	return calendar.Dom&wildcardBit == 0 && calendar.Dow&wildcardBit == 0, nil
}

func Due(expression string, lastSuccess *time.Time, now time.Time) (bool, error) {
	normalized, err := Normalize(expression)
	if err != nil {
		return false, err
	}
	if lastSuccess == nil {
		return true, nil
	}
	schedule, err := parser.Parse(normalized)
	if err != nil {
		return false, fmt.Errorf("invalid cron expression: %w", err)
	}
	previous := lastSuccess.In(now.Location())
	next := schedule.Next(previous)
	return !next.IsZero() && !next.After(now), nil
}
