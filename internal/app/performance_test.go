package app

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fundbar/internal/model"
	"fundbar/internal/source"
	"fundbar/internal/store"
)

func TestRefreshSnapshotScope(test *testing.T) {
	dir := test.TempDir()
	fund := &Fund{Code: "000001"}
	app := &App{dir: dir, all: []*Fund{fund}}
	snap := &store.Snapshot{
		Fund:     &source.Fund{Navs: []model.Nav{{Date: "2026-01-01", Unit: 1}}},
		Holdings: []model.Holding{{Symbol: "current"}},
		Quotes:   map[string]model.Quote{"current": {Price: 10}, "other": {Price: 20}},
		Reports:  []source.Report{{Holdings: []model.Holding{{Symbol: "past"}}}},
	}
	mergeProfiles(snap, nil, map[string]model.StockProfile{"current": {}, "past": {}, "other": {}})
	app.fill(fund, snap)
	store.SaveSnapshot(dir, fund.Code, snap)
	loaded, ok := store.LoadSnapshot(dir, fund.Code)
	if !ok || len(loaded.Quotes) != 1 || loaded.Quotes["current"].Price != 10 || len(snap.Quotes) != 2 {
		test.Fatal("snapshot must isolate holdings without changing shared quotes")
	}
	if _, ok := loaded.Profiles["past"]; !ok || len(loaded.Profiles) != 2 {
		test.Fatal("expected current and historical profiles only")
	}
	if fund.snapshot.Reports != nil || fund.snapshot.Quotes != nil || len(fund.History) != 1 || &fund.snapshot.Fund.Navs[0] != &fund.Navs[0] {
		test.Fatal("refresh should share NAVs without retaining quotes or replaying reports")
	}
	app.clearCache()
	if _, ok := store.LoadSnapshot(dir, fund.Code); ok || fund.snapshot != nil {
		test.Fatal("cleared cache must not be reused")
	}
}

func TestHistoryBoundaries(test *testing.T) {
	fund := &Fund{Navs: []model.Nav{{Date: "2026-01-02"}, {Date: "2026-01-05"}, {Date: "2026-01-06"}}}
	for day, want := range map[string]int{"2026-01-01": 3, "2026-01-03": 2, "2026-01-05": 2, "2026-01-07": 0} {
		if got := len(valuesFrom(fund, parseDay(day))); got != want {
			test.Errorf("from %s: got %d, want %d", day, got, want)
		}
	}
}

func BenchmarkFundHistory(bench *testing.B) {
	fund := &Fund{Code: "000001"}
	start := time.Date(2010, 1, 1, 0, 0, 0, 0, cst)
	for day := range 4000 {
		fund.Navs = append(fund.Navs, model.Nav{Date: start.AddDate(0, 0, day).Format(time.DateOnly), Unit: 1.23})
	}
	app := &App{estimates: store.Estimates{fund.Code: {{Date: "2026-01-01"}}}}
	bench.Run("Month", func(bench *testing.B) {
		for bench.Loop() {
			chartWindow(fund, 0, time.Time{})
		}
	})
	bench.Run("Pending", func(bench *testing.B) {
		for bench.Loop() {
			app.fillActuals(fund)
		}
	})
	bench.Run("Snapshot", func(bench *testing.B) {
		dir := bench.TempDir()
		snap := &store.Snapshot{Fund: &source.Fund{Navs: fund.Navs}, Quotes: make(map[string]model.Quote)}
		for index := range 500 {
			symbol := fmt.Sprintf("sh%06d", index)
			snap.Quotes[symbol] = model.Quote{Symbol: symbol, Price: 12.34, At: start}
			if index < 10 {
				snap.Holdings = append(snap.Holdings, model.Holding{Symbol: symbol})
			}
		}
		for _, mode := range []string{"Full", "Quotes"} {
			bench.Run(mode, func(bench *testing.B) {
				save := store.SaveSnapshot
				files := []string{".quotes.json"}
				if mode == "Quotes" {
					save = store.SaveQuotes
				} else {
					files = append(files, ".json.gz")
				}
				for bench.Loop() {
					if err := save(dir, fund.Code, snap); err != nil {
						bench.Fatal(err)
					}
				}
				var size int64
				for _, suffix := range files {
					info, err := os.Stat(filepath.Join(dir, "cache", fund.Code+suffix))
					if err != nil {
						bench.Fatal(err)
					}
					size += info.Size()
				}
				bench.ReportMetric(float64(size), "file-bytes")
			})
		}
	})
}
