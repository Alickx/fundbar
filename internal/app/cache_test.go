package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"fundbar/internal/model"
	"fundbar/internal/source"
	"fundbar/internal/store"
)

func TestConcurrentCacheQueue(test *testing.T) {
	app := New(test.TempDir())
	const count = 16
	start := make(chan struct{})
	var writers sync.WaitGroup
	for index := range count {
		writers.Go(func() {
			<-start
			app.queueCache([]cacheUpdate{{
				code: fmt.Sprintf("%06d", index), archive: true,
				snap: store.Snapshot{Fund: &source.Fund{Navs: []model.Nav{{Date: "2026-10-08", Unit: 1}}}},
			}})
			app.FlushCache()
		})
	}
	close(start)
	writers.Wait()
	app.FlushCache()
	for index := range count {
		if _, ok := store.LoadSnapshot(app.dir, fmt.Sprintf("%06d", index)); !ok {
			test.Fatalf("missing archive %d", index)
		}
	}
}

func TestArchiveRoundTrip(test *testing.T) {
	dir := test.TempDir()
	const code = "123456"
	start := time.Date(2010, 1, 1, 0, 0, 0, 0, cst)
	navs := make([]model.Nav, 4000)
	for index := range navs {
		navs[index] = model.Nav{
			Date: start.AddDate(0, 0, index).Format(time.DateOnly),
			Unit: float64(9000+(index*193)%7001) / 10000,
			Acc:  float64(12000+(index*751)%9001) / 10000,
			Pct:  float64((index*293)%601-300) / 100,
		}
	}
	snap := &store.Snapshot{Fund: &source.Fund{Code: code, Navs: navs}}
	plain, err := json.Marshal(snap)
	if err != nil {
		test.Fatal(err)
	}
	if err := store.SaveArchive(dir, code, snap); err != nil {
		test.Fatal(err)
	}
	loaded, ok := store.LoadSnapshot(dir, code)
	if !ok || !slices.Equal(loaded.Fund.Navs, navs) {
		test.Fatal("NAV history did not round trip")
	}
	path := filepath.Join(dir, "cache", code+".json.gz")
	info, err := os.Stat(path)
	if err != nil {
		test.Fatal(err)
	}
	test.Logf("archive bytes: %d -> %d", len(plain), info.Size())
	if err := os.Truncate(path, info.Size()-1); err != nil {
		test.Fatal(err)
	}
	if _, ok := store.LoadSnapshot(dir, code); ok {
		test.Fatal("truncated archive accepted")
	}
}

func TestProfileIsolationAndRotation(test *testing.T) {
	old := &store.Snapshot{
		Holdings: []model.Holding{{Symbol: "new"}},
		Profiles: map[string]model.StockProfile{"old": {Industry: "old"}, "gone": {}, "new": {Industry: "before"}},
	}
	history := []source.Report{{Date: "2026-03-31", Holdings: []model.Holding{{Symbol: "old"}}}}
	next := *old
	if !mergeProfiles(&next, history, map[string]model.StockProfile{"new": {Industry: "after"}}) || len(next.Profiles) != 2 || next.Profiles["old"].Industry != "old" {
		test.Fatal("missing current or historical profile")
	}
	if len(old.Profiles) != 3 || old.Profiles["new"].Industry != "before" || next.Profiles["new"].Industry != "after" {
		test.Fatal("profile merge mutated its input")
	}
	next.Reports = []source.Report{{Date: "2026-06-30", Holdings: next.Holdings}}
	if !mergeProfiles(&next, history, nil) || len(next.Profiles) != 1 || mergeProfiles(&next, history, nil) {
		test.Fatal("quarter rotation must prune once even without new profiles")
	}
}

func TestCacheRefreshFailureAndRecovery(test *testing.T) {
	app := New(test.TempDir())
	fund := &Fund{Code: "000001", Shares: 100, Cost: 1, TakeProfit: 1}
	app.all = []*Fund{fund}
	at := time.Date(2026, 10, 12, 16, 30, 0, 0, cst)
	snap := &store.Snapshot{
		Fund:     &source.Fund{Navs: []model.Nav{{Date: "2026-10-08", Unit: 1}}},
		Holdings: []model.Holding{{Symbol: "one", Weight: 25}, {Symbol: "two", Weight: 25}},
	}
	quotes := map[string]model.Quote{"one": {Pct: 4, At: at}, "two": {Pct: 6, At: at}}
	input := cacheInput{quotes: quotes}
	first := app.applySnapshot(fund, snap, input)
	app.queueCache([]cacheUpdate{first})
	if update := app.applySnapshot(fund, fund.snapshot, input); update.archive || update.quotes {
		test.Fatal("identical refresh requested a write")
	}
	partial := map[string]model.Quote{"one": {Pct: -3, At: at.AddDate(0, 0, 1)}}
	for _, result := range []map[string]model.Quote{{}, partial} {
		update := app.applySnapshot(fund, fund.snapshot, cacheInput{quotes: result, quotesFailed: true})
		if update.quotes || update.archive || !fund.quotesFallback || fund.Est.Pct != 5 || !fund.QuoteAt.Equal(at) {
			test.Fatal("failure replaced a complete quote set")
		}
		if _, ok := estimateRecord(fund, at); ok {
			test.Fatal("fallback became a closing estimate")
		}
		if notes, _ := evaluate(AlertConfig{Move: true}, store.AlertState{}, app.all, at); len(notes) != 0 {
			test.Fatalf("fallback triggered alerts: %v", notes)
		}
	}
	published := *fund.snapshot
	published.Fund = &source.Fund{Navs: []model.Nav{{Date: "2026-10-12", Unit: 1.02}}}
	failed := cacheInput{quotes: partial, quotesFailed: true}
	update := app.applySnapshot(fund, &published, failed)
	if !update.archive || update.quotes || fund.UsingEstimate() {
		test.Fatal("published NAV must update independently of failed quotes")
	}
	app.queueCache([]cacheUpdate{update})
	app.FlushCache()
	loaded, ok := store.LoadSnapshot(app.dir, fund.Code)
	if !ok || loaded.Fund.Navs[0].Unit != 1.02 || loaded.Quotes["one"].Pct != 4 || len(loaded.Quotes) != 2 {
		test.Fatal("restart lost valid quotes or the published NAV")
	}
	partial["two"] = model.Quote{Pct: 1, At: at.AddDate(0, 0, 1)}
	update = app.applySnapshot(fund, fund.snapshot, failed)
	if update.archive || !update.quotes || fund.quotesFallback || fund.Est.Pct != -1 {
		test.Fatal("another fund's failure blocked complete quotes")
	}
	app.queueCache([]cacheUpdate{update})
	app.queueCache([]cacheUpdate{app.applySnapshot(fund, fund.snapshot, input)})
	app.FlushCache()
	loaded, ok = store.LoadSnapshot(app.dir, fund.Code)
	if !ok || loaded.Quotes["one"].Pct != 4 {
		test.Fatal("out-of-order writes")
	}
	app.queueCache([]cacheUpdate{update})
	fund.quotesFallback = true
	app.clearCache()
	if fund.quotesFallback {
		test.Fatal("clearing the cache must reset quote fallback")
	}
	files, err := os.ReadDir(filepath.Join(app.dir, "cache"))
	if err != nil || len(files) != 0 {
		test.Fatalf("late writes after clearing: %v %v", files, err)
	}
}

func TestLegacySnapshotMigrationAndRetry(test *testing.T) {
	app := New(test.TempDir())
	fund := &Fund{Code: "000001"}
	legacy := &store.Snapshot{
		Fund:     &source.Fund{Navs: []model.Nav{{Date: "2026-10-08", Unit: 1}}},
		Holdings: []model.Holding{{Symbol: "one"}},
		Quotes:   map[string]model.Quote{"one": {Price: 9}, "other": {Price: 42}},
	}
	body, err := json.Marshal(legacy)
	if err != nil {
		test.Fatal(err)
	}
	path := filepath.Join(app.dir, "cache", fund.Code+".json")
	blocked := path + ".gz.tmp"
	if err := os.MkdirAll(blocked, 0o700); err != nil {
		test.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		test.Fatal(err)
	}
	snap, ok := store.LoadSnapshot(app.dir, fund.Code)
	if !ok || !snap.Legacy || len(snap.Quotes) != 1 {
		test.Fatal("legacy cache must be readable and restricted to local holdings")
	}
	app.fill(fund, snap)
	refresh := func() {
		app.queueCache([]cacheUpdate{app.applySnapshot(fund, fund.snapshot, cacheInput{quotesFailed: true})})
		app.FlushCache()
	}
	refresh()
	if _, err := os.Stat(path); err != nil {
		test.Fatal("lost legacy file after write failure")
	}
	if err := os.Remove(blocked); err != nil {
		test.Fatal(err)
	}
	refresh()
	loaded, ok := store.LoadSnapshot(app.dir, fund.Code)
	if _, err := os.Stat(path); !os.IsNotExist(err) || !ok || loaded.Legacy || loaded.Quotes["one"].Price != 9 {
		test.Fatal("migration retry did not preserve quotes and remove the old file")
	}
}
