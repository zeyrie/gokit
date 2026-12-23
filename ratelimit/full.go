package ratelimit

import "time"

// FullReportInterval is the shortest time between two reports to the function set with OnFull.
const FullReportInterval = time.Minute

// fullReports counts the callers refused because the limiter was full, and decides when to report them.
type fullReports struct {
	report     func(refused int) // nil if nobody wants to know
	unreported int
	lastReport time.Time
}

func (r *fullReports) countRefusal() {
	if r.report != nil {
		r.unreported++
	}
}

// takeDue returns how many refusals to report now and starts counting again, or returns zero if there is nothing
// to report yet.
func (r *fullReports) takeDue(now time.Time) (refused int) {
	if r.unreported == 0 {
		return 0
	}
	// A negative time means the clock stepped back; waiting for it to catch up could silence reports for long.
	sinceLast := now.Sub(r.lastReport)
	if sinceLast >= 0 && sinceLast < FullReportInterval {
		return 0
	}
	refused = r.unreported
	r.unreported = 0
	r.lastReport = now
	return refused
}
