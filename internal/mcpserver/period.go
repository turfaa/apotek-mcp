package mcpserver

import (
	"fmt"
	"regexp"
	"time"
)

// Jakarta is the pharmacy's time zone (WIB, no daylight saving). Fixed, so
// the image needs no time zone database.
var Jakarta = time.FixedZone("WIB", 7*60*60)

// Today is the date in Jakarta.
func Today(now time.Time) time.Time {
	y, m, d := now.In(Jakarta).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, Jakarta)
}

// Period is the dates a result covers, both included (FR-15).
type Period struct {
	From  string `json:"from"`
	Until string `json:"until"`
}

// PeriodInput is the period of a tool's input.
type PeriodInput struct {
	From  string `json:"from,omitempty" jsonschema:"First date, YYYY-MM-DD (Asia/Jakarta)."`
	Until string `json:"until,omitempty" jsonschema:"Last date, included, YYYY-MM-DD. Default: from, or today."`
}

// Resolve checks the dates. With neither given, the period is the last
// defaultDays days up to today; with only from, it ends today when
// defaultDays > 1, or on from itself. maxDays bounds it.
func (p PeriodInput) Resolve(now time.Time, defaultDays, maxDays int) (Period, error) {
	today := Today(now)
	parse := func(name, s string) (time.Time, error) {
		t, err := time.ParseInLocation(time.DateOnly, s, Jakarta)
		if err != nil {
			return time.Time{}, UserError{Message: fmt.Sprintf("%s must be a date such as %s.", name, today.Format(time.DateOnly))}
		}
		return t, nil
	}
	var from, until time.Time
	var err error
	switch {
	case p.From == "" && p.Until == "":
		until = today
		from = today.AddDate(0, 0, -(defaultDays - 1))
	case p.From == "":
		if until, err = parse("until", p.Until); err != nil {
			return Period{}, err
		}
		from = until.AddDate(0, 0, -(defaultDays - 1))
	default:
		if from, err = parse("from", p.From); err != nil {
			return Period{}, err
		}
		switch {
		case p.Until != "":
			if until, err = parse("until", p.Until); err != nil {
				return Period{}, err
			}
		case defaultDays > 1 && !from.After(today):
			until = today
		default:
			until = from
		}
	}
	if until.Before(from) {
		return Period{}, UserError{Message: "until must not be before from."}
	}
	if days := int(until.Sub(from).Hours()/24) + 1; days > maxDays {
		return Period{}, UserError{Message: fmt.Sprintf("The period can be at most %d days; this one is %d. Ask for a shorter one.", maxDays, days)}
	}
	return Period{From: from.Format(time.DateOnly), Until: until.Format(time.DateOnly)}, nil
}

var monthPattern = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)

// Month checks a YYYY-MM month; empty is this month in Jakarta.
func Month(s string, now time.Time) (string, error) {
	if s == "" {
		return Today(now).Format("2006-01"), nil
	}
	if !monthPattern.MatchString(s) {
		return "", UserError{Message: "month must look like 2026-12."}
	}
	return s, nil
}
