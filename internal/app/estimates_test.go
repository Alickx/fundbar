package app

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"fundbar/internal/model"
	"fundbar/internal/source"
	"fundbar/internal/store"
)

// estimatedFund is a fund whose estimate was made from prices of the given
// day.
func estimatedFund(quoteAt time.Time) *Fund {
	return &Fund{
		Code: "007760", HasEst: true, QuoteAt: quoteAt,
		Est:  model.Estimate{Pct: 0.42, Cover: 63.4},
		Navs: []model.Nav{{Date: quoteAt.AddDate(0, 0, -1).Format("2006-01-02"), Unit: 1}},
	}
}

func TestEstimateRecordWaitsForTheEvening(t *testing.T) {
	f := estimatedFund(time.Date(2026, 11, 11, 10, 0, 0, 0, cst))
	at := func(day, hour, minute int) time.Time {
		return time.Date(2026, 11, day, hour, minute, 0, 0, cst)
	}
	for _, before := range []time.Time{
		at(11, 9, 0), at(11, 16, 14), at(10, 17, 0),
	} {
		if _, ok := estimateRecord(f, before); ok {
			t.Fatalf("recorded a provisional estimate at %v", before)
		}
	}
	r, ok := estimateRecord(f, at(11, 16, 15))
	if !ok {
		t.Fatal("expected the estimate to be final at 16:15")
	}
	if r.Date != "2026-11-11" || r.Est != 0.42 || r.Cover != 63.4 || r.Actual != nil ||
		r.RawEst == nil || *r.RawEst != 0.42 || r.Candidates != nil {
		t.Fatalf("record = %+v", r)
	}
	// The next morning the quotes are still yesterday's, and the estimate is
	// final because its day is over.
	if r, ok := estimateRecord(f, at(12, 9, 0)); !ok || r.Date != "2026-11-11" {
		t.Fatalf("next morning record = %+v, %v", r, ok)
	}
	f.Navs = append(f.Navs, model.Nav{Date: "2026-11-11", Unit: 1.02})
	if _, ok := estimateRecord(f, at(12, 9, 0)); ok {
		t.Fatal("recorded a forecast after the fund published its NAV")
	}
	// A fund without an estimate, or without prices, has nothing to record.
	if _, ok := estimateRecord(&Fund{HasEst: true}, at(12, 9, 0)); ok {
		t.Fatal("expected no record without prices")
	}
	if _, ok := estimateRecord(&Fund{QuoteAt: f.QuoteAt}, at(12, 9, 0)); ok {
		t.Fatal("expected no record without an estimate")
	}
}

func TestRecordEstimatesKeepsTheFirstKnownActual(t *testing.T) {
	a := New(t.TempDir())
	f := estimatedFund(time.Date(2026, 11, 11, 10, 0, 0, 0, cst))
	a.all = []*Fund{f}

	before := time.Date(2026, 11, 11, 16, 14, 0, 0, cst)
	if a.recordEstimates(before) {
		t.Fatal("expected no record before the evening")
	}
	after := time.Date(2026, 11, 11, 16, 15, 0, 0, cst)
	if !a.recordEstimates(after) {
		t.Fatal("expected the evening's record")
	}
	if recs := a.estimates[f.Code]; len(recs) != 1 || recs[0].Est != 0.42 {
		t.Fatalf("records = %+v", recs)
	}

	// Once the published value is known, a later refresh must not replace
	// what the app estimated before it came out.
	actual := 0.30
	a.estimates[f.Code][0].Actual = &actual
	f.Est.Pct = 9
	if a.recordEstimates(after) {
		t.Fatal("expected a known actual to be left alone")
	}
	rec := a.estimates[f.Code][0]
	if rec.Est != 0.42 || rec.Actual == nil || *rec.Actual != actual {
		t.Fatalf("record was rewritten: %+v", rec)
	}
}

func TestRecordEstimatesPrunesUnfollowedFunds(t *testing.T) {
	a := New(t.TempDir())
	a.all = []*Fund{estimatedFund(time.Date(2026, 11, 11, 10, 0, 0, 0, cst))}
	a.estimates = store.Estimates{
		"000000": {{Date: "2026-11-10", Est: 1}},
	}
	if !a.recordEstimates(time.Date(2026, 11, 12, 9, 0, 0, 0, cst)) {
		t.Fatal("expected the record to change")
	}
	if _, ok := a.estimates["000000"]; ok {
		t.Fatal("expected the unfollowed fund to be pruned")
	}
}

func TestFillActualsUsesThePublishedChange(t *testing.T) {
	a := New(t.TempDir())
	f := &Fund{Code: "007760", Navs: []model.Nav{
		{Date: "2026-10-09", Unit: 1.2356},
		// A dividend day: the unit value dipped while the fund published +1.00%.
		{Date: "2026-10-12", Unit: 1.2352, Pct: 1.00},
	}}
	a.estimates = store.Estimates{f.Code: {
		{Date: "2026-10-12", Est: 0.8},
		{Date: "2026-10-13", Est: 0.1}, // not published yet, as a QDII's can lag
	}}
	if !a.fillActuals(f) {
		t.Fatal("expected the published day to settle")
	}
	rec := a.estimates[f.Code]
	if rec[0].Actual == nil || *rec[0].Actual != 1.00 {
		t.Fatalf("actual = %v, want the published 1.00", rec[0].Actual)
	}
	if rec[1].Actual != nil {
		t.Fatal("expected a day without a value to stay open")
	}
	if a.fillActuals(f) {
		// The second pass still has one open record, but no value for it.
		t.Fatal("expected no change once the known day is settled")
	}
	f.Navs = append(f.Navs, model.Nav{Date: "2026-10-13", Unit: math.NaN()})
	if a.fillActuals(f) || rec[1].Actual != nil {
		t.Fatal("a malformed NAV should leave the prediction open")
	}
}

func legacyEstimateHistory(n int, actualFor func(float64) float64) []store.EstimateRecord {
	start := time.Date(2026, 10, 1, 0, 0, 0, 0, cst)
	recs := make([]store.EstimateRecord, n)
	for i := range recs {
		raw := 1.0
		if i%2 != 0 {
			raw = -1
		}
		actual := actualFor(raw)
		recs[i] = store.EstimateRecord{Date: start.AddDate(0, 0, i).Format("2006-01-02"), Est: raw, Actual: &actual}
	}
	return recs
}

func TestCalibrationSelectsTheLowestError(t *testing.T) {
	for _, tc := range []struct {
		name   string
		actual func(float64) float64
		method estimateMethod
		want   float64
	}{
		{"fixed bias", func(raw float64) float64 { return raw + .20 }, estimateOffset, .95},
		{"overstated moves", func(raw float64) float64 { return raw * .70 }, estimateScale, .525},
		{"raw tracks NAV", func(raw float64) float64 { return raw }, estimateRaw, .75},
		{"published zero", func(float64) float64 { return 0 }, estimateScale, .375},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recs := legacyEstimateHistory(10, tc.actual)
			cal := calibrateEstimate(.75, "2026-10-11", recs)
			if cal == nil || cal.method != tc.method || !closeTo(cal.pct(), tc.want) {
				t.Fatalf("calibration = %+v, want method %v and %.3f%%", cal, tc.method, tc.want)
			}
		})
	}
}

func TestCalibrationRespectsTheQuoteDateAndWindow(t *testing.T) {
	recs := legacyEstimateHistory(29, func(raw float64) float64 { return raw + .20 })
	if cal := calibrateEstimate(1, "2026-10-05", recs); cal != nil {
		t.Fatalf("fit candidates with fewer than five earlier days: %+v", cal)
	}
	if cal := calibrateEstimate(1, "2026-10-10", recs); cal == nil || cal.method != estimateRaw {
		t.Fatalf("used the quote day or later to validate a candidate: %+v", cal)
	}
	if cal := calibrateEstimate(1, "2026-10-11", recs); cal == nil || cal.method != estimateOffset {
		t.Fatalf("expected ten earlier days to be enough: %+v", cal)
	}

	for i := range recs {
		r := &recs[i]
		raw := r.Est
		r.RawEst = &raw
		r.Est = *r.Actual
		r.Candidates = &store.EstimateCandidates{OffsetPct: *r.Actual, ScaledPct: raw}
	}
	// Six older outliers, an open day and two days at or after the quote date.
	// The latest twenty settled raw estimates each undershoot by 0.20 points.
	outlier := 10.0
	for i := range recs[:6] {
		recs[i].Actual = &outlier
	}
	recs[26].Actual = nil
	recs[27].Actual, recs[28].Actual = &outlier, &outlier
	cal := calibrateEstimate(1, recs[27].Date, recs)
	if cal == nil || cal.method != estimateOffset || !closeTo(cal.pct(), 1.20) {
		t.Fatalf("calibration = %+v, want a 0.20-point offset", cal)
	}
}

func TestCalibrationValidatesPredictionsSavedBeforeNAVArrived(t *testing.T) {
	recs := legacyEstimateHistory(15, func(raw float64) float64 { return raw + .20 })
	for i := 5; i < len(recs); i++ {
		r := &recs[i]
		raw := r.Est
		r.RawEst = &raw
		if i < 10 {
			// These NAVs arrived too late to train before these estimates.
			continue
		}
		r.Candidates = &store.EstimateCandidates{OffsetPct: raw, ScaledPct: *r.Actual}
	}
	if cal := calibrateEstimate(1, recs[14].Date, recs); cal == nil || cal.method != estimateRaw {
		t.Fatalf("retroactively counted forecasts without saved candidates: %+v", cal)
	}
	if cal := calibrateEstimate(1, "2026-10-16", recs); cal == nil || cal.method != estimateScale {
		t.Fatalf("did not use the five saved candidate pairs: %+v", cal)
	}
	// The displayed value wins again if a more recent set favors the raw data.
	for i := 10; i < len(recs); i++ {
		*recs[i].Actual = recs[i].RawPct()
	}
	if cal := calibrateEstimate(1, "2026-10-16", recs); cal == nil || cal.method != estimateRaw {
		t.Fatalf("did not fall back to raw when the recent forecasts favored it: %+v", cal)
	}
}

func TestEstimateCandidateBounds(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		past, actual, raw, offset, scale float64
	}{
		{"zero denominator", 0, 2, .4, .9, .4},
		{"upper coefficient", 1, 3, -.4, .1, -.6},
		{"lower coefficient", 1, -3, .4, -.1, .2},
		{"maximum scale correction", 1, .1, -3, -3.5, -2.5},
		{"minimum scale correction", 1, 4, -3, -2.5, -3.5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recs := make([]store.EstimateRecord, 5)
			for i := range recs {
				recs[i] = store.EstimateRecord{Est: tc.past, Actual: &tc.actual}
			}
			got := fitEstimateCandidates(tc.raw, recs)
			if !closeTo(got.OffsetPct, tc.offset) || !closeTo(got.ScaledPct, tc.scale) {
				t.Fatalf("candidates = %+v, want offset %v and scaled %v", got, tc.offset, tc.scale)
			}
		})
	}
}

func TestCalibratedEstimateThroughLoadAndNAVPublication(t *testing.T) {
	a := New(t.TempDir())
	const code = "007760"
	recs := legacyEstimateHistory(10, func(raw float64) float64 { return raw + .20 })
	recs[9].Actual = nil
	if err := store.SaveEstimates(a.dir, store.Estimates{code: recs}); err != nil {
		t.Fatal(err)
	}
	data := store.Data{Funds: []store.Entry{{Code: code, Shares: 100, Cost: 1}}}
	if err := data.Save(a.config); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 10, 12, 10, 0, 0, 0, cst)
	snap := &store.Snapshot{
		Fund: &source.Fund{Name: "测试基金", StockPosition: 50, Navs: []model.Nav{
			{Date: recs[8].Date, Unit: 1},
			{Date: recs[9].Date, Unit: .992, Pct: -.80},
		}},
		Holdings: []model.Holding{{Symbol: "sh600519", Weight: 63.4}},
		Quotes:   map[string]model.Quote{"sh600519": {Pct: 3.8, At: at}},
	}
	store.SaveSnapshot(a.dir, code, snap)
	a.Load()
	f := a.Selected()
	if f == nil || !f.UsingEstimate() || !closeTo(f.ChangePct(), 2.10) {
		t.Fatalf("loaded fund = %+v, want a 2.10%% estimate", f)
	}
	if !a.estimatesDirty || store.LoadEstimates(a.dir)[code][9].Actual != nil {
		t.Fatal("load should settle the previous NAV in memory before estimating")
	}
	if want := .992 * 1.021; !closeTo(f.EstNav(), want) || !closeTo(f.TodayProfit(), (want-.992)*100) {
		t.Fatalf("NAV = %.4f, profit = %.4f, want the calibrated NAV of %.4f", f.EstNav(), f.TodayProfit(), want)
	}
	if notes, _ := evaluate(AlertConfig{Move: true, MovePct: 2}, store.AlertState{}, a.all, at); len(notes) != 1 || !strings.Contains(notes[0].Body, "测试基金 +2.10%") {
		t.Fatalf("alerts = %+v, want the move above 2%%", notes)
	}
	a.trayText = trayPct
	if !strings.Contains(a.trayTitle(), "+2.10%") {
		t.Fatalf("menu bar title = %q", a.trayTitle())
	}
	const tip = "原始涨跌幅 +1.90%，固定偏差修正 +0.20 个百分点。"
	for _, dark := range []bool{false, true} {
		tt := ui.NewTesterWith(a.View, 900, 600, ui.TesterOptions{Dark: dark})
		tt.Frame()
		badge, ok := tt.Find("盘中估算")
		if !ok || !tt.HasText("+2.10%") {
			t.Fatalf("missing the calibrated estimate in dark=%v: %v", dark, tt.Texts())
		}
		tt.Move(badge.X+badge.W/2, badge.Y+badge.H/2)
		tt.Advance(time.Second)
		if !tt.HasText(tip) {
			t.Fatalf("calibration tooltip missing in dark=%v: %v", dark, tt.Texts())
		}
	}

	after := at.Add(7 * time.Hour)
	if !a.recordEstimates(after) {
		t.Fatal("expected a closing record")
	}
	a.estimate(f, nil)
	if a.recordEstimates(after) {
		t.Fatal("repeated refresh changed a forecast with the same inputs")
	}
	a.saveEstimates()
	a.Load()
	f = a.Selected()
	if f == nil || !closeTo(f.ChangePct(), 2.10) {
		t.Fatalf("reloaded fund = %+v, want the same calibrated estimate", f)
	}
	prediction := a.estimates[code][10]
	if prediction.RawEst == nil || !closeTo(*prediction.RawEst, 1.90) ||
		!closeTo(prediction.Est, 2.10) || prediction.Candidates == nil ||
		!closeTo(prediction.Candidates.OffsetPct, 2.10) || !closeTo(prediction.Candidates.ScaledPct, 1.90) {
		t.Fatalf("closing record = %+v, want the raw, displayed and candidate values", prediction)
	}

	snap.Fund.Navs = append(snap.Fund.Navs, model.Nav{Date: "2026-10-12", Unit: .997, Pct: .50})
	a.fill(f, snap)
	if f.UsingEstimate() || f.ChangePct() != .50 || f.EstNav() != .997 || f.calibration.tip() != "" {
		t.Fatalf("fund = %+v, want the published values", f)
	}
	if a.recordEstimates(after) {
		t.Fatal("publication replaced a closing forecast")
	}
	settled := a.estimates[code][10]
	if settled.Actual == nil || !closeTo(*settled.Actual, .5040322580645) || settled.Est != prediction.Est ||
		*settled.RawEst != *prediction.RawEst || *settled.Candidates != *prediction.Candidates {
		t.Fatalf("settled record = %+v, want only the actual to have changed", settled)
	}
}

func TestSaveEstimatesRetriesPendingRecords(t *testing.T) {
	a := New(t.TempDir())
	f := estimatedFund(alertAt(10))
	a.all = []*Fund{f}
	a.recordEstimates(alertAt(17))
	blocked := filepath.Join(a.dir, "estimates.json.tmp")
	if err := os.Mkdir(blocked, 0o755); err != nil {
		t.Fatal(err)
	}
	a.saveEstimates()
	if !a.estimatesDirty || !strings.HasPrefix(a.failure, "保存估值记录失败：") {
		t.Fatalf("the failed record should remain pending, dirty=%v error=%q", a.estimatesDirty, a.failure)
	}
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	a.saveEstimates()
	if a.estimatesDirty || len(store.LoadEstimates(a.dir)[f.Code]) != 1 {
		t.Fatal("the next save should persist the pending record")
	}
}

func TestSummarizeEstimateAccuracy(t *testing.T) {
	actual := func(v float64) *float64 { return &v }
	recs := []store.EstimateRecord{
		{Est: 0.20, Actual: actual(0.30)},   // off 0.10, agrees
		{Est: -0.10, Actual: actual(0.005)}, // off 0.105, too small to count
		{Est: -0.20, Actual: actual(-0.25)}, // off 0.05, agrees
		{Est: 0.05, Actual: actual(-0.10)},  // off 0.15, disagrees
		{Est: 0.40},                         // still open, not counted
	}
	acc := summarizeEstimateAccuracy(recs)
	if acc.Finished != 4 || acc.Days != 4 {
		t.Fatalf("finished = %d, days = %d, want 4 and 4", acc.Finished, acc.Days)
	}
	if want := (0.10 + 0.105 + 0.05 + 0.15) / 4; abs(acc.Mean-want) > 1e-9 {
		t.Fatalf("mean = %v, want %v", acc.Mean, want)
	}
	if acc.Aligned != 2 {
		t.Fatalf("aligned = %d, want 2", acc.Aligned)
	}
	if tip := acc.tip(); tip != "最近 4 个交易日，盘中估值与当晚公布净值平均差 0.10 个百分点，方向一致 2 天。偏差越小，盘中估值越可信。" {
		t.Fatalf("tip = %q", tip)
	}

	// Only the newest 20 finished records count.
	recs = nil
	for i := 0; i < 25; i++ {
		recs = append(recs, store.EstimateRecord{Est: 0, Actual: actual(0.2)})
	}
	if acc := summarizeEstimateAccuracy(recs); acc.Finished != 25 || acc.Days != 20 {
		t.Fatalf("finished = %d, days = %d, want 25 and 20", acc.Finished, acc.Days)
	}
}

func TestAccuracyShowsOnlyOnceThreeRecordsAreFinished(t *testing.T) {
	a := preview(t)
	f := a.funds[0]
	f.Industries = nil
	actual := func(v float64) *float64 { return &v }
	two := []store.EstimateRecord{
		{Date: "2026-11-10", Est: 0.2, Actual: actual(0.1)},
		{Date: "2026-11-11", Est: 0.2, Actual: actual(0.1)},
	}
	a.estimates = store.Estimates{f.Code: two}
	tt := ui.NewTester(a.View, 900, 600)
	tt.Frame()
	if !tt.HasText("估值偏差记录中") || tt.HasText("估值偏差 ±") {
		t.Fatalf("expected the pending state, got %v", tt.Texts())
	}

	a.estimates[f.Code] = append(a.estimates[f.Code],
		store.EstimateRecord{Date: "2026-11-12", Est: 0.2, Actual: actual(0.1)})
	tt.Frame()
	if !tt.HasText("估值偏差 ±0.10%") {
		t.Fatalf("expected the accuracy figure, got %v", tt.Texts())
	}
}
