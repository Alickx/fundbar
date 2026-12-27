package app

import (
	"time"

	"github.com/egoist/mygo/ui"
)

// scrollIdleGap is how long scrolling must pause before the next notch or
// finger movement starts a new gesture and picks its scroll target again.
const scrollIdleGap = 200 * time.Millisecond

// wheelGlideTime matches the framework's own mouse-wheel glide.
const wheelGlideTime = 150 * time.Millisecond

// scrollLock binds one run of scrolling on the fund detail page to a
// single scroll view: the page itself ("page") or the nested box the run
// started over ("nav", "tx", ...). The page sliding under a resting pointer
// no longer hands the rest of the gesture to a nested list that drifted in
// under it, nor does a list started on scroll the page behind it.
type scrollLock struct {
	target   string
	last     time.Time
	momentum bool
	goal     float32
	boxes    map[string]*ui.ScrollState
}

// touch records a scroll event and returns the scroll view key this run is
// bound to ("page" or a box key), plus whether this event is the first of
// a new run. onTarget is where the pointer is right now: "page" when over
// the page outside every nested box, else that box's key.
func (l *scrollLock) touch(now time.Time, onTarget string, momentum bool) (bound string, fresh bool) {
	// A finger-driven run ends when its momentum tail does: the first
	// non-momentum event after momentum belongs to a new touch of the
	// trackpad, never to the fling before it.
	fresh = l.target == "" || now.Sub(l.last) > scrollIdleGap ||
		l.momentum && !momentum
	l.last = now
	l.momentum = momentum
	if fresh {
		l.target = onTarget
	}
	return l.target, fresh
}

// nestedScroll puts a box nested inside the fund detail's outer scroll view
// under the gesture lock. A run that starts over the box stays on the box
// until the box reaches its end, and then continues on the page for the rest
// of that run. A run that started on the page never moves the box midway,
// even when the box slides under the resting pointer.
func (a *App) nestedScroll(e ui.Element, key string, s *ui.ScrollState) ui.Element {
	if a.navLock.boxes == nil {
		a.navLock.boxes = map[string]*ui.ScrollState{}
	}
	a.navLock.boxes[key] = s
	return e.TrackScroll(s).HandleInput(func(ev ui.InputEvent) bool {
		return a.routeScroll(ev, key)
	})
}

// pageScrollInput is HandleInput for the detail page's outer scroll view.
// Events arriving here were not taken by a nested box, so the pointer is
// over the page itself (or a nested box passed the run on to the page).
func (a *App) pageScrollInput(ev ui.InputEvent) bool {
	return a.routeScroll(ev, "page")
}

func (a *App) routeScroll(ev ui.InputEvent, onTarget string) bool {
	if ev.Kind != ui.InputScroll || ev.DY == 0 {
		return false
	}
	bound, fresh := a.navLock.touch(ev.Time, onTarget, ev.Momentum)
	if bound != "page" {
		st := a.navLock.boxes[bound]
		if st == nil {
			bound = "page"
		} else {
			if fresh {
				st.Y = clampY(st)
				a.navLock.goal = st.Y
			}
			if a.scrollViewBy(st, ev.DY, !ev.Precise) {
				return true
			}
			// The box reached its end in this direction: the rest of this
			// run scrolls the page, and stays on the page.
			bound = "page"
			a.navLock.target = "page"
		}
	}
	if fresh {
		a.pageScroll.Y = clampY(&a.pageScroll)
		a.navLock.goal = a.pageScroll.Y
	}
	a.scrollViewBy(&a.pageScroll, ev.DY, !ev.Precise)
	return true
}

func clampY(st *ui.ScrollState) float32 {
	return min(max(0, st.Y), max(float32(0), st.MaxY))
}

// scrollViewBy moves st vertically by dy, gliding for a mouse wheel's notches
// and stepping at once for a touchpad's pixel deltas. Successive wheel
// notches add onto the glide's destination so they add up. It reports
// whether the view can move further in that direction.
func (a *App) scrollViewBy(st *ui.ScrollState, dy float32, glide bool) bool {
	base := st.Y
	if glide {
		base = a.navLock.goal
	}
	to := min(max(float32(0), base+dy), max(float32(0), st.MaxY))
	if !glide {
		a.navLock.goal = to
		moved := to != st.Y
		st.Y = to
		return moved
	}
	a.navLock.goal = to
	if to == st.Y && !st.Scrolling() {
		return false
	}
	st.ScrollTo(st.X, to, ui.Animation{Duration: wheelGlideTime, Ease: ui.EaseOut})
	return true
}
