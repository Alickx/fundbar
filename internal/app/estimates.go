package app

import (
	"fmt"
	"math"
	"sort"
	"time"

	"fundbar/internal/model"
	"fundbar/internal/store"
)

// estimateFinalAt is when a day's estimate is taken as final, in minutes
// after midnight: the exchanges have closed by then (Hong Kong's last, at
// 16:10), so the quotes of a refresh at this hour are the day's last. A
// refresh on a later date is as final, because its quotes are still the
// quote day's closing prices.
const estimateFinalAt = 16*60 + 15

// estimateRecord captures a closing estimate while it is still the value
// shown for the fund. Its published change will be matched later.
func estimateRecord(f *Fund, at time.Time) (store.EstimateRecord, bool) {
	if f.quotesFallback || !f.UsingEstimate() {
		return store.EstimateRecord{}, false
	}
	quote := f.QuoteAt.In(cst)
	day := quote.Format("2006-01-02")
	at = at.In(cst)
	after := at.Format("2006-01-02") > day
	sameEvening := at.Format("2006-01-02") == day &&
		at.Hour()*60+at.Minute() >= estimateFinalAt
	if !after && !sameEvening {
		return store.EstimateRecord{}, false
	}
	raw := f.Est.Pct
	record := store.EstimateRecord{Date: day, Est: f.Est.Pct, Cover: f.Est.Cover, RawEst: &raw}
	if cal := f.calibration; cal != nil {
		raw = cal.raw
		record.Candidates = &cal.candidates
	}
	return record, true
}

// recordEstimates keeps the day's final estimates and drops the funds the
// user no longer follows. It reports whether anything changed.
func (a *App) recordEstimates(at time.Time) bool {
	keep := make(map[string]bool, len(a.all))
	for _, f := range a.all {
		keep[f.Code] = true
	}
	changed := a.estimates.Prune(keep)
	for _, f := range a.all {
		if r, ok := estimateRecord(f, at); ok && a.estimates.AddRecord(f.Code, r) {
			changed = true
		}
	}
	a.estimatesDirty = a.estimatesDirty || changed
	return changed
}

// pruneEstimates forgets the funds the user no longer follows, so that
// removing the last fund does not leave their records behind for good.
func (a *App) pruneEstimates() {
	keep := make(map[string]bool, len(a.all))
	for _, f := range a.all {
		keep[f.Code] = true
	}
	if a.estimates.Prune(keep) {
		a.estimatesDirty = true
		a.saveEstimates()
	}
}

// saveEstimates keeps a failed write pending for the next refresh.
func (a *App) saveEstimates() {
	if !a.estimatesDirty {
		return
	}
	if err := store.SaveEstimates(a.dir, a.estimates); err != nil {
		if a.failure == "" {
			a.failure = "保存估值记录失败：" + err.Error()
		}
		return
	}
	a.estimatesDirty = false
}

// fillActuals matches the records still waiting with the fund's published
// values: a record's day that now has a net asset value takes that day's
// true change, so a distribution compares with the published one rather
// than the unit values' ratio. It reports whether anything changed.
func (a *App) fillActuals(f *Fund) bool {
	recs := a.estimates[f.Code]
	if len(recs) == 0 || len(f.Navs) < 2 {
		return false
	}
	changed := false
	for i := range recs {
		if recs[i].Actual != nil {
			continue
		}
		day := recs[i].Date
		j := sort.Search(len(f.Navs), func(index int) bool { return f.Navs[index].Date > day }) - 1
		if j < 1 || f.Navs[j].Date != day {
			// A value can lag its date, as a QDII's does: the record stays
			// open and is counted if the value ever arrives.
			continue
		}
		actual := model.DayReturn(f.Navs[j-1], f.Navs[j])
		if math.IsNaN(actual) || math.IsInf(actual, 0) {
			continue
		}
		recs[i].Actual = &actual
		changed = true
	}
	return changed
}

const (
	estimateTrainingWindow = 20
	estimateTrainingMin    = 5
	estimateValidationDays = 5
	estimateMaxCorrection  = 0.50 // percentage points
)

type estimateMethod int

const (
	estimateRaw estimateMethod = iota
	estimateOffset
	estimateScale
)

type estimateCalibration struct {
	raw        float64
	candidates store.EstimateCandidates
	method     estimateMethod
}

func (c *estimateCalibration) pct() float64 {
	switch c.method {
	case estimateOffset:
		return c.candidates.OffsetPct
	case estimateScale:
		return c.candidates.ScaledPct
	default:
		return c.raw
	}
}

func (c *estimateCalibration) tip() string {
	if c == nil {
		return ""
	}
	adjustment := c.pct() - c.raw
	if adjustment == 0 {
		return ""
	}
	method := "固定偏差修正"
	if c.method == estimateScale {
		method = "幅度缩放"
	}
	return fmt.Sprintf("原始涨跌幅 %s，%s %+.2f 个百分点。", pct(c.raw), method, adjustment)
}

// calibrateEstimate uses only settled dates before the quoted market day.
func calibrateEstimate(raw float64, day string, recs []store.EstimateRecord) *estimateCalibration {
	settled := make([]store.EstimateRecord, 0, len(recs))
	for _, r := range recs {
		if r.Date >= day {
			break
		}
		if r.Actual != nil && r.Date != "" {
			settled = append(settled, r)
		}
	}
	if len(settled) < estimateTrainingMin {
		return nil
	}
	return &estimateCalibration{
		raw:        raw,
		candidates: fitEstimateCandidates(raw, settled),
		method:     bestEstimateMethod(settled),
	}
}

// fitEstimateCandidates fits an additive correction and a regression through
// zero on the latest settled raw estimates.
func fitEstimateCandidates(raw float64, settled []store.EstimateRecord) store.EstimateCandidates {
	settled = settled[max(0, len(settled)-estimateTrainingWindow):]
	var residual, cross, squared float64
	for _, r := range settled {
		x, y := r.RawPct(), *r.Actual
		residual += y - x
		cross += x * y
		squared += x * x
	}
	scale := 1.0
	if squared > 0 {
		scale = min(1.5, max(0.5, cross/squared))
	}
	limit := func(delta float64) float64 {
		return min(estimateMaxCorrection, max(-estimateMaxCorrection, delta))
	}
	return store.EstimateCandidates{
		OffsetPct: raw + limit(residual/float64(len(settled))),
		ScaledPct: raw + limit((scale-1)*raw),
	}
}

// bestEstimateMethod compares the same five settled days for all methods.
// New records carry each forecast as it was made. The legacy file only has
// NAV dates, so replay those forecasts using records with earlier dates.
func bestEstimateMethod(settled []store.EstimateRecord) estimateMethod {
	if len(settled) < estimateTrainingMin+estimateValidationDays {
		return estimateRaw
	}
	var rawError, offsetError, scaleError float64
	days := 0
	for i := len(settled) - 1; i >= 0 && days < estimateValidationDays; i-- {
		r := settled[i]
		raw, actual := r.RawPct(), *r.Actual
		var candidates store.EstimateCandidates
		switch {
		case r.Candidates != nil:
			candidates = *r.Candidates
		case r.RawEst == nil && i >= estimateTrainingMin:
			candidates = fitEstimateCandidates(raw, settled[:i])
		default:
			continue
		}
		rawError += math.Abs(raw - actual)
		offsetError += math.Abs(candidates.OffsetPct - actual)
		scaleError += math.Abs(candidates.ScaledPct - actual)
		days++
	}
	// The days are identical, so comparing sums also ranks the mean errors.
	const roundoff = 1e-9
	switch {
	case days < estimateValidationDays || rawError <= min(offsetError, scaleError)+roundoff:
		return estimateRaw
	case offsetError <= scaleError+roundoff:
		return estimateOffset
	default:
		return estimateScale
	}
}

// estimateAccuracy says how far the app's estimates have been from the
// values the funds published. It is a value of its own so that the window
// and its tests can ask without the app around them.
type estimateAccuracy struct {
	// Mean is the average absolute difference, in percentage points, over
	// the recent finished records.
	Mean float64
	// Days is how many finished records the mean covers, up to 20.
	Days int
	// Aligned counts those whose direction agreed, among records whose
	// published move was larger than a rounding wobble.
	Aligned int
	// Finished is how many records have a published value at all.
	Finished int
}

// estimateAccuracyWindow is how many of the newest finished records the
// figure looks at: recent enough to describe the estimate as it is now.
const estimateAccuracyWindow = 20

// summarizeEstimateAccuracy reads the finished records. Direction agreement
// only counts a day whose published move was plainly a move, so that a fund
// that barely budged cannot flatter the estimate.
func summarizeEstimateAccuracy(recs []store.EstimateRecord) estimateAccuracy {
	finished := make([]store.EstimateRecord, 0, len(recs))
	for _, r := range recs {
		if r.Actual != nil {
			finished = append(finished, r)
		}
	}
	out := estimateAccuracy{Finished: len(finished)}
	if len(finished) > estimateAccuracyWindow {
		finished = finished[len(finished)-estimateAccuracyWindow:]
	}
	out.Days = len(finished)
	var sum float64
	for _, r := range finished {
		actual := *r.Actual
		sum += math.Abs(r.Est - actual)
		if actual > 0.01 || actual < -0.01 {
			if (r.Est > 0 && actual > 0) || (r.Est < 0 && actual < 0) {
				out.Aligned++
			}
		}
	}
	if out.Days > 0 {
		out.Mean = sum / float64(out.Days)
	}
	return out
}

// tip is the longer story the figure tells: what it measured, over how many
// days, and how often the two moved the same way.
func (acc estimateAccuracy) tip() string {
	return fmt.Sprintf("最近 %d 个交易日，盘中估值与当晚公布净值平均差 %.2f 个百分点，方向一致 %d 天。偏差越小，盘中估值越可信。",
		acc.Days, acc.Mean, acc.Aligned)
}
