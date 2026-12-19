package calendar

import (
	"time"

	"github.com/teambition/rrule-go"
)

// maxRecurrenceIterations bounds work spent on one calendar object. A rule
// with a large COUNT is indexed as unbounded so it stays in listing queries.
const maxRecurrenceIterations = 100000

// maxRecurrenceInstances bounds the response size for one calendar object.
const maxRecurrenceInstances = 10000

// fastForwardSteps is the length of one step of the recurrence lattice per
// frequency that fastForwardDTStart can skip. MONTHLY and YEARLY are missing on
// purpose: their DTSTART-derived defaults (BYMONTHDAY, BYMONTH) do not survive a
// shift by whole months (the 31st, 29 February), and 100,000 iterations of them
// span thousands of years unless BY* parts multiply them into the same density.
var fastForwardSteps = map[rrule.Frequency]struct {
	seconds, days int
}{
	rrule.SECONDLY: {seconds: 1},
	rrule.MINUTELY: {seconds: 60},
	rrule.HOURLY:   {seconds: 3600},
	rrule.DAILY:    {days: 1},
	rrule.WEEKLY:   {days: 7},
}

// fastForwardDTStart returns a DTSTART for rule, at or before lower, from which
// the rule's iterator yields exactly the occurrences at or after lower that it
// yields from dtstart. It lets GET /events/upcoming reach `from` within the
// iteration budget however long ago a dense series (hourly, minutely) began;
// counted from the real DTSTART, an hourly series older than about 11 years
// and a minutely one older than about 69 days used to be dropped.
//
// The new start is dtstart moved by a whole number of lattice steps
// (INTERVAL × the frequency's unit) in wall-clock time, which is how rrule-go
// advances (it counts years, months, days, hours, minutes and seconds in
// dtstart's zone and builds each occurrence with time.Date). So the shifted
// start lies on the same lattice, keeps every default rrule-go derives from
// DTSTART (time of day; the weekday for WEEKLY), and every BY* filter, UNTIL,
// EXDATE and RECURRENCE-ID is absolute and unaffected. Occurrences between
// the new start and lower that the original iterator would have produced on
// the same period but before the new start are dropped, which is harmless:
// the caller skips everything before lower anyway.
//
// dtstart is returned unchanged when the rule has a COUNT (it counts from the
// real DTSTART; a COUNT within the budget never needs this), when the
// frequency is not in fastForwardSteps, when lower is not after dtstart, or
// when no valid shifted start is found (a DST gap that the retries do not
// leave): the walk then falls back to the iteration budget and reports
// itself incomplete, as before.
func fastForwardDTStart(rule *rrule.RRule, dtstart, lower time.Time) time.Time {
	opts := rule.OrigOptions
	step, ok := fastForwardSteps[opts.Freq]
	if !ok || opts.Count > 0 || !lower.After(dtstart) {
		return dtstart
	}
	interval := max(opts.Interval, 1)
	stepSeconds, stepDays := step.seconds*interval, step.days*interval
	nominal := time.Duration(stepSeconds)*time.Second + time.Duration(stepDays)*24*time.Hour

	k := int64(lower.Sub(dtstart)/nominal) - 1
	loc := dtstart.Location()
	y, mo, d := dtstart.Date()
	h, mi, s := dtstart.Clock()
	for attempt := 0; attempt < 6 && k > 0; attempt++ {
		civil := func(l *time.Location) time.Time {
			return time.Date(y, mo, d+int(k)*stepDays, h, mi, s+int(k)*stepSeconds, 0, l)
		}
		candidate, want := civil(loc), civil(time.UTC)
		cy, cmo, cd := candidate.Date()
		ch, cmi, cs := candidate.Clock()
		wy, wmo, wd := want.Date()
		wh, wmi, ws := want.Clock()
		if cy != wy || cmo != wmo || cd != wd || ch != wh || cmi != wmi || cs != ws {
			// The wall time falls into a DST gap, so time.Date moved it off
			// the lattice. Step back past any gap (at most a few hours).
			k -= int64(3*time.Hour/nominal) + 1
			continue
		}
		if candidate.After(lower) {
			// A UTC offset change between dtstart and lower makes wall-clock
			// steps differ from absolute ones. Step back by the excess.
			k -= int64(candidate.Sub(lower)/nominal) + 1
			continue
		}
		return candidate
	}
	return dtstart
}
