package browserruntime

import (
	"math"
	"testing"
)

const placedPage = `<!doctype html><title>Placed</title>
<style>body { margin: 0 } #go, #name { position: absolute; width: 100px; height: 30px; box-sizing: border-box }</style>
<button id="go" style="left: 40px; top: 60px">Go</button>
<input id="name" aria-label="Name" style="left: 200px; top: 120px">`

func near(got Box, want Box) bool {
	return math.Abs(got.X-want.X) < 1 && math.Abs(got.Y-want.Y) < 1 && math.Abs(got.Width-want.Width) < 1 && math.Abs(got.Height-want.Height) < 1
}

// Click, Type and Press say where on the viewport they acted, in CSS
// pixels, so people watching can see it; a key pressed with nothing focused
// names no place.
func TestActionsReportWhereTheyActed(t *testing.T) {
	launcher := testLauncher(t)
	site := site(t, htmlHandler(placedPage))
	tab := newTab(t, launch(t, launcher, site))
	if err := tab.Navigate(t.Context(), site.url("/")); err != nil {
		t.Fatal(err)
	}
	if box, err := tab.Press(t.Context(), "Shift"); err != nil || !box.Empty() {
		t.Fatalf("a key with nothing focused: %+v, %v", box, err)
	}
	box, err := tab.Click(t.Context(), refOf(t, snapshotOf(t, tab), `button "Go"`))
	if err != nil || !near(box, Box{X: 40, Y: 60, Width: 100, Height: 30}) {
		t.Fatalf("click box %+v, %v", box, err)
	}
	box, err = tab.Type(t.Context(), refOf(t, snapshotOf(t, tab), `textbox "Name"`), "Ada", false)
	if err != nil || !near(box, Box{X: 200, Y: 120, Width: 100, Height: 30}) {
		t.Fatalf("type box %+v, %v", box, err)
	}
	if box, err := tab.Press(t.Context(), "a"); err != nil || !near(box, Box{X: 200, Y: 120, Width: 100, Height: 30}) {
		t.Fatalf("a key in the focused field: %+v, %v", box, err)
	}
}
