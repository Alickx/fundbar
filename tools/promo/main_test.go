package main

import (
	"os"
	"path/filepath"
	"testing"

	"fundbar/internal/model"
	"fundbar/internal/source"
	"fundbar/internal/store"
)

func TestReuseFixture(test *testing.T) {
	src, tmp, dst := test.TempDir(), test.TempDir(), test.TempDir()
	const code = "000001"
	snap := &store.Snapshot{
		Fund:     &source.Fund{Code: code, Navs: []model.Nav{{Date: "2026-10-09", Unit: 1}}},
		Holdings: []model.Holding{{Symbol: "one"}},
		Quotes:   map[string]model.Quote{"one": {Price: 12}},
	}
	if err := store.SaveSnapshot(dst, code, snap); err != nil {
		test.Fatal(err)
	}
	snap.Fund.Navs[0].Unit = 2
	snap.Quotes = nil
	if err := store.SaveSnapshot(src, code, snap); err != nil {
		test.Fatal(err)
	}
	info, err := prepare(src, tmp, []string{code})
	if err != nil {
		test.Fatal(err)
	}
	if err := copyFixture(tmp, dst, info); err != nil {
		test.Fatal(err)
	}
	loaded, ok := store.LoadSnapshot(dst, code)
	if !ok || loaded.Fund.Navs[0].Unit != 2 || len(loaded.Quotes) != 0 {
		test.Fatal("fixture still uses an older archive or quotes")
	}
	snap.Quotes = map[string]model.Quote{"one": {Price: 24}}
	if err := store.SaveSnapshot(src, code, snap); err != nil {
		test.Fatal(err)
	}
	info, err = prepare(src, tmp, []string{code})
	if err != nil {
		test.Fatal(err)
	}
	if err := copyFixture(tmp, dst, info); err != nil {
		test.Fatal(err)
	}
	for suffix, digest := range map[string]string{".json.gz": info[0].SHA256, ".quotes.json": info[0].QuotesSHA256} {
		body, err := os.ReadFile(filepath.Join(dst, "cache", code+suffix))
		if err != nil || hash(body) != digest {
			test.Fatalf("wrong digest for %s: %v", suffix, err)
		}
	}
}
