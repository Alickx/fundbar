package app

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"fundbar/internal/model"
)

// navPreview opens a detail page in the "历史净值" (list) view with enough
// daily rows for both the page and the nested list to scroll.
func navPreview(t *testing.T, w, h float32) (*App, *ui.Tester) {
	t.Helper()
	a := preview(t)
	a.navView = 1
	day := parseDay(a.funds[0].Navs[len(a.funds[0].Navs)-1].Date)
	navs := make([]model.Nav, 60)
	for i := 0; i < len(navs); i++ {
		navs[i] = model.Nav{
			Date: day.AddDate(0, 0, i-59).Format("2006-01-02"),
			Unit: 1.5, Acc: 2.0, Pct: 0.5,
		}
	}
	a.funds[0].Navs = navs
	tt := ui.NewTester(a.View, int(w), int(h))
	tt.Frame()
	if a.pageScroll.MaxY <= 0 || a.navScroll.MaxY <= 0 {
		t.Fatalf("expected scrollable page and nav list: page MaxY=%v nav MaxY=%v",
			a.pageScroll.MaxY, a.navScroll.MaxY)
	}
	return a, tt
}

// Where a text appears on screen now. A row near the end is identifiable by
// its date; use the header date column text to locate a row instead.
func TestScrollStartingOutsideNavListStaysOnPage(t *testing.T) {
	a, tt := navPreview(t, 960, 560)
	// The "日期" header sits above the nested Scroll; start on the summary
	// text above it, which stays on the page. As the page scrolls down, the
	// list below slides up toward and past the resting pointer's Y only if
	// we start above its final resting place — instead start below the list
	// and scroll UP so the page content moves down over the pointer.
	//
	// Simpler and exact: start above the list and scroll down; the list's
	// rows rise on screen. Track how far the list rose via pageScroll.Y.
	r := requireBox(t, tt, "日期")
	x, y := r.X+r.W/2, r.Y-8
	startPageY := a.pageScroll.Y

	for i := 0; i < 20; i++ {
		tt.Scroll(x, y, 0, 20)
		tt.Advance(16 * time.Millisecond)
	}
	// The page content (including the list) moved up by the page's offset
	// delta, so a point that was below y at the start is now above y.
	movedUp := a.pageScroll.Y - startPageY
	if a.pageScroll.Y == startPageY {
		t.Fatal("page did not scroll")
	}
	if movedUp < float32(y-r.Y)+50 {
		t.Fatalf("page moved up only %v, list did not pass the pointer", movedUp)
	}
	if a.navScroll.Y != 0 {
		t.Fatalf("nav list scrolled during a gesture that started on the page: %v",
			a.navScroll.Y)
	}
}

func TestScrollStartingInsideNavListOnlyScrollsList(t *testing.T) {
	a, tt := navPreview(t, 960, 560)
	r := requireBox(t, tt, "日期")
	// Inside the Scroll rows (below the 日期 header).
	x, y := r.X+r.W/2, r.Y+40
	pageBefore := a.pageScroll.Y

	for i := 0; i < 12; i++ {
		tt.Scroll(x, y, 0, 25)
		tt.Advance(16 * time.Millisecond)
	}
	if a.navScroll.Y <= 0 {
		t.Fatalf("nav list did not scroll: %v", a.navScroll.Y)
	}
	if a.pageScroll.Y != pageBefore {
		t.Fatalf("page scrolled during a gesture on the nav list: %v -> %v",
			pageBefore, a.pageScroll.Y)
	}
}

func TestScrollStartingOutsideNeverEntersNavEvenIfListSlidesUnderPointer(t *testing.T) {
	a, tt := navPreview(t, 960, 420)
	r := requireBox(t, tt, "日期")
	x := r.X + r.W/2
	y := r.Y - 8
	startPageY := a.pageScroll.Y

	for i := 0; i < 5; i++ {
		tt.Scroll(x, y, 0, 16)
		tt.Advance(16 * time.Millisecond)
	}
	delta := a.pageScroll.Y - startPageY
	if delta <= 0 {
		t.Fatal("page never scrolled")
	}
	// The nested list is 300 DIPs tall, directly below the header r. When
	// the page moved up by delta, the list's top moved to r.Y - delta, so
	// the resting pointer at y now lies within the list's rows.
	listTop := r.Y - delta + 27 // header row height
	if !(y > listTop+10 && y < listTop+280) {
		t.Fatalf("test setup did not bring list under pointer: pointer Y=%v, list Y=[%v, %v]",
			y, listTop, listTop+300)
	}
	if a.navScroll.Y != 0 {
		t.Fatalf("nav list was pulled in mid-gesture: nav Y=%v", a.navScroll.Y)
	}

	// After a pause, a fresh gesture starting inside the list scrolls the list.
	tt.Advance(time.Second)
	a.pageScroll.Y = r.Y - 120 // bring the list rows comfortably on screen
	tt.Frame()
	r2 := requireBox(t, tt, "日期")
	insideY := r2.Y + 90
	tt.Scroll(x, insideY, 0, 50)
	tt.Advance(16 * time.Millisecond)
	if a.navScroll.Y <= 0 {
		t.Fatal("a fresh gesture inside the list did not scroll it")
	}
	if a.pageScroll.Y != r.Y-120 {
		t.Fatalf("page moved while scrolling the list: %v", a.pageScroll.Y)
	}
}

func TestScrollWheelOutsideNavListStaysOnPage(t *testing.T) {
	a, tt := navPreview(t, 960, 560)
	r := requireBox(t, tt, "日期")
	x, y := r.X+r.W/2, r.Y-8

	tt.Wheel(x, y, 0, 80)
	tt.Advance(50 * time.Millisecond)
	tt.Wheel(x, y, 0, 80)
	tt.Advance(50 * time.Millisecond)
	tt.Wheel(x, y, 0, 80)
	tt.Advance(300 * time.Millisecond)

	if a.pageScroll.Y == 0 {
		t.Fatal("page did not glide on wheel notches")
	}
	if a.navScroll.Y != 0 {
		t.Fatalf("wheel run starting outside nav scrolled nav: %v", a.navScroll.Y)
	}
}

func TestMomentumTailDoesNotBindNextGesture(t *testing.T) {
	l := &scrollLock{}
	// Finger scroll starts on the nav list.
	bound, fresh := l.touch(time.Unix(100, 0), "nav", false)
	if bound != "nav" || !fresh {
		t.Fatalf("initial touch: bound=%v fresh=%v", bound, fresh)
	}
	// Fingers lift; momentum events keep arriving at small intervals.
	now := time.Unix(100, 0)
	for i := 0; i < 20; i++ {
		now = now.Add(30 * time.Millisecond)
		bound, fresh = l.touch(now, "nav", true)
		if bound != "nav" || fresh {
			t.Fatalf("momentum event %d broke the run: bound=%v fresh=%v", i, bound, fresh)
		}
	}
	// Fingers touch down again 20ms after the last momentum event.
	bound, fresh = l.touch(now.Add(20*time.Millisecond), "page", false)
	if bound != "page" || !fresh {
		t.Fatalf("new gesture right after momentum should rebind: bound=%v fresh=%v", bound, fresh)
	}
}

func TestGestureOnListStaysOnListWhenPointerDriftsOutsideBox(t *testing.T) {
	l := &scrollLock{}
	bound, _ := l.touch(time.Unix(1, 0), "nav", false)
	// Next pixel event lands outside the box ("page"), within the same run.
	bound, fresh := l.touch(time.Unix(1, 0).Add(16*time.Millisecond), "page", false)
	if bound != "nav" || fresh {
		t.Fatalf("run left its box when pointer drifted: bound=%v fresh=%v", bound, fresh)
	}
}

func TestWheelStartingInsideNavListAccumulatesGlide(t *testing.T) {
	a, tt := navPreview(t, 960, 560)
	r := requireBox(t, tt, "日期")
	x, y := r.X+r.W/2, r.Y+60
	pageBefore := a.pageScroll.Y

	tt.Wheel(x, y, 0, 80)
	tt.Advance(30 * time.Millisecond)
	tt.Wheel(x, y, 0, 80)
	tt.Advance(30 * time.Millisecond)
	tt.Wheel(x, y, 0, 80)
	tt.Advance(300 * time.Millisecond)

	if a.navScroll.Y < 230 {
		t.Fatalf("wheel notches on nav list did not accumulate: nav Y=%v", a.navScroll.Y)
	}
	if a.pageScroll.Y != pageBefore {
		t.Fatalf("page scrolled during wheel run on nav list: %v", a.pageScroll.Y)
	}
}
