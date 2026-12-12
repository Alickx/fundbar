package app

import (
	"maps"
	"slices"

	"fundbar/internal/model"
	"fundbar/internal/source"
	"fundbar/internal/store"
)

type cacheInput struct {
	quotes       map[string]model.Quote
	profiles     map[string]model.StockProfile
	quotesFailed bool
}

// A cacheUpdate keeps both halves immutable so a retry can write the whole pair.
type cacheUpdate struct {
	code            string
	snap            store.Snapshot
	archive, quotes bool
}

// applySnapshot updates the displayed fund on the UI thread, without touching disk.
func (a *App) applySnapshot(fund *Fund, incoming *store.Snapshot, input cacheInput) cacheUpdate {
	snap := *incoming
	previous := fund.snapshot
	migrate := previous == nil || previous.Legacy
	archive := migrate || previous.Fund != snap.Fund || previous.Report != snap.Report || !slices.Equal(previous.Holdings, snap.Holdings)
	if incoming != previous || len(input.profiles) > 0 {
		if mergeProfiles(&snap, fund.History, input.profiles) {
			archive = true
		}
	}
	snap.Legacy = false
	var changed bool
	snap.Quotes, changed, fund.quotesFallback = refreshQuotes(snap.Holdings, fund.Quotes, input.quotes, input.quotesFailed)
	a.fill(fund, &snap)
	snap.Reports = nil
	return cacheUpdate{code: fund.Code, snap: snap, archive: archive, quotes: migrate || changed}
}

// refreshQuotes returns the fund's prices, whether to save them and whether they
// are a fallback. A failed batch can leave other funds fully priced.
func refreshQuotes(holdings []model.Holding, old, received map[string]model.Quote, failed bool) (map[string]model.Quote, bool, bool) {
	found, missing := 0, false
	changed := false
	for _, holding := range holdings {
		if holding.Symbol == "" {
			continue
		}
		quote, ok := received[holding.Symbol]
		if !ok {
			missing = true
			continue
		}
		found++
		prior, exists := old[holding.Symbol]
		if !exists || prior.Price != quote.Price || prior.Pct != quote.Pct || !prior.At.Equal(quote.At) {
			changed = true
		}
	}
	if missing && (failed || found == 0) {
		// Preserve the entire previous set and its timestamps, never a mixture.
		return old, false, true
	}
	// Matching values alone would miss a symbol removed from the holdings.
	if !changed && found == len(old) {
		return old, false, false
	}
	local := make(map[string]model.Quote, found)
	for _, holding := range holdings {
		if quote, ok := received[holding.Symbol]; ok {
			local[holding.Symbol] = quote
		}
	}
	return local, true, false
}

// mergeProfiles replaces the shared map only on change. Keep old profiles until
// the first history fetch tells us which quarters are still visible.
func mergeProfiles(snap *store.Snapshot, history []source.Report, profiles map[string]model.StockProfile) bool {
	if len(snap.Reports) > 0 && (len(history) == 0 || history[0].Date != snap.Reports[0].Date) {
		history = snap.Reports
	}
	if len(profiles) == 0 && (len(snap.Profiles) == 0 || len(history) == 0) {
		return false
	}
	local := make(map[string]model.StockProfile, len(snap.Holdings))
	if len(history) == 0 {
		maps.Copy(local, snap.Profiles)
	}
	merge := func(holdings []model.Holding) {
		for _, holding := range holdings {
			if profile, ok := profiles[holding.Symbol]; ok {
				local[holding.Symbol] = profile
			} else if profile, ok := snap.Profiles[holding.Symbol]; ok {
				local[holding.Symbol] = profile
			}
		}
	}
	merge(snap.Holdings)
	for _, report := range history {
		merge(report.Holdings)
	}
	if maps.EqualFunc(local, snap.Profiles, func(left, right model.StockProfile) bool {
		return left.Industry == right.Industry && slices.Equal(left.Concepts, right.Concepts)
	}) {
		return false
	}
	snap.Profiles = local
	return true
}

// queueCache serializes submissions under cacheMu. Workers never take that lock:
// waiting for the previous batch gives each sole access to cacheRetry in turn.
func (a *App) queueCache(batch []cacheUpdate) {
	a.cacheMu.Lock()
	defer a.cacheMu.Unlock()
	previous := a.cacheDone
	done := make(chan struct{})
	a.cacheDone = done
	dir := a.dir
	go func() {
		defer close(done)
		if previous != nil {
			<-previous
		}
		for _, update := range batch {
			var err error
			switch {
			// The UI has already cleared Legacy, even if migration failed on disk.
			case update.archive && update.quotes || a.cacheRetry[update.code]:
				err = store.SaveSnapshot(dir, update.code, &update.snap)
			case update.archive:
				err = store.SaveArchive(dir, update.code, &update.snap)
			case update.quotes:
				err = store.SaveQuotes(dir, update.code, &update.snap)
			default:
				continue
			}
			if err == nil {
				delete(a.cacheRetry, update.code)
			} else {
				if a.cacheRetry == nil {
					a.cacheRetry = make(map[string]bool)
				}
				a.cacheRetry[update.code] = true
			}
		}
	}()
}

// FlushCache waits for all accepted batches before reload or quit.
func (a *App) FlushCache() {
	a.cacheMu.Lock()
	defer a.cacheMu.Unlock()
	a.waitCacheLocked()
}

func (a *App) waitCacheLocked() {
	if a.cacheDone != nil {
		<-a.cacheDone
		a.cacheDone = nil
	}
}

// dropSnapshot excludes new submissions between draining the queue and deletion.
func (a *App) dropSnapshot(code string) {
	a.cacheMu.Lock()
	defer a.cacheMu.Unlock()
	a.waitCacheLocked()
	delete(a.cacheRetry, code)
	store.DropSnapshot(a.dir, code)
}
