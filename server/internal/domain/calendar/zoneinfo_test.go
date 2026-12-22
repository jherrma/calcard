package calendar

// The tests load zones by name; production gets them from the time/tzdata
// that cmd/server imports. Embedding the same database here makes the tests
// independent of the machine's zoneinfo, so they fail on a missing zone
// instead of skipping silently (#277, finding 15).
import _ "time/tzdata"
