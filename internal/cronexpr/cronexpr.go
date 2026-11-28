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
	schedule, err := parse(normalized)
	if err != nil {
		return "", err
	}
	if schedule.Next(neverFiresReference).IsZero() {
		return "", errors.New("cron expression never fires")
	}
	return normalized, nil
}

const wildcardBit = uint64(1) << 63

// parse matches Vixie cron and cronie, which treat a day field starting with
// '*' (including */2) as unrestricted and then require both day fields to
// match. The parser only does that for a bare '*'.
func parse(normalized string) (*cron.SpecSchedule, error) {
	parsed, err := parser.Parse(normalized)
	if err != nil {
		return nil, fmt.Errorf("invalid cron expression: %w", err)
	}
	schedule := parsed.(*cron.SpecSchedule)
	fields := strings.Fields(normalized)
	schedule.Dom = withWildcard(schedule.Dom, strings.HasPrefix(fields[2], "*"))
	schedule.Dow = withWildcard(schedule.Dow, strings.HasPrefix(fields[4], "*"))
	return schedule, nil
}

func withWildcard(bits uint64, wildcard bool) uint64 {
	if wildcard {
		return bits | wildcardBit
	}
	return bits &^ wildcardBit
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
	calendar, err := parse(normalized)
	if err != nil {
		return false, err
	}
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
	schedule, err := parse(normalized)
	if err != nil {
		return false, err
	}
	previous := lastSuccess.In(now.Location())
	next := schedule.Next(previous)
	return !next.IsZero() && !next.After(now), nil
}
