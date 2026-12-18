package gather

import (
	"errors"
	"regexp"
	"strings"
	"testing"
)

// sample returns a release with adopters a and b: a has a short AC and plan text of aPlan bytes, b plan text
// of bPlan bytes.
func sample(aPlan, bPlan int) *Event {
	e := &Event{Repo: "gavel", Tag: "v1.4.0", Prev: "v1.3.0", Adopters: []string{"a", "b"}}
	e.add("", Release, "gavel/history.md:6 at v1.4.0", "Decisions: - a rule")
	e.add("a", Version, "a/AGENTS.md:3 at HEAD 1", "`gavel` v1.3.0 owns")
	e.add("a", Plan, "a/plan.md:9 at HEAD 1", "- IE2: "+strings.Repeat("p", aPlan))
	e.add("a", AC, "a/gavel/ac3-x.md:1 at HEAD 1", "AC file gavel/ac3-x.md: # AC3 X\nStatus: PENDING")
	e.add("b", Version, "b/AGENTS.md:1 at HEAD 2", "`gavel` v1.2.0 owns")
	e.add("b", Plan, "b/plan.md:5 at HEAD 2", "- IE1: "+strings.Repeat("q", bPlan))
	return e
}

var cut = regexp.MustCompile(`\n\[cut: [0-9]+ bytes\]\n`)

func TestRenderSplitsTheRoomIntoEqualShares(t *testing.T) {
	t.Parallel()
	const limit = 64 << 10
	r, err := sample(40<<10, 40<<10).Render(limit)
	if err != nil {
		t.Fatal(err)
	}
	in := string(r.Input)
	if len(in) > limit {
		t.Fatalf("input is %d bytes", len(in))
	}
	// The AC comes whole and before the plan text in a's share; each plan idea is cut, keeping its ID and source.
	if !strings.Contains(in, "[F4] a/gavel/ac3-x.md:1 at HEAD 1\nAC file gavel/ac3-x.md: # AC3 X\nStatus: PENDING\n\n") ||
		strings.Index(in, "[F4]") > strings.Index(in, "[F3]") {
		t.Errorf("the AC is not whole and first")
	}
	if len(cut.FindAllString(in, -1)) != 2 || !strings.Contains(in, "[F3] a/plan.md:9 at HEAD 1\n- IE2: p") ||
		!strings.Contains(in, "[F6] b/plan.md:5 at HEAD 2\n- IE1: q") {
		t.Errorf("the plan ideas are not both cut with their ID and source")
	}
	aShare := strings.Index(in, "# Adopter b") - strings.Index(in, "[F4]")
	bShare := len(in) - strings.Index(in, "[F6]")
	if d := aShare - bShare; d < -64 || d > 64 {
		t.Errorf("shares differ: a %d, b %d", aShare, bShare)
	}
	// When a needs less than its share, b gets the rest.
	r2, err := sample(1<<10, 80<<10).Render(limit)
	if err != nil {
		t.Fatal(err)
	}
	in2 := string(r2.Input)
	if len(in2) > limit || len(cut.FindAllString(in2, -1)) != 1 || len(in2)-strings.Index(in2, "[F6]") < bShare+20<<10 {
		t.Errorf("b did not get a's spare room: %d bytes", len(in2)-strings.Index(in2, "[F6]"))
	}
	// Each sent fact's text is what the input holds under its header, cut marker and all.
	for _, id := range []string{"F1", "F2", "F3", "F4", "F5", "F6"} {
		text, ok := r.Sent[id]
		at := strings.Index(in, "["+id+"] ")
		if !ok || at < 0 {
			t.Errorf("%s not sent", id)
			continue
		}
		_, under, _ := strings.Cut(in[at:], "\n")
		if !strings.HasPrefix(under, text+"\n\n") {
			t.Errorf("%s not sent as recorded: %.40q", id, text)
		}
	}
	for _, id := range []string{"F3", "F6"} {
		if !cut.MatchString(r.Sent[id]+"\n") || !strings.HasSuffix(r.Sent[id], " bytes]") {
			t.Errorf("cut fact %s lost its marker in its sent text", id)
		}
	}
}

func TestRenderLeavesOutAFactWithNoRoomAndRefusesFirstClaimsPastTheCap(t *testing.T) {
	t.Parallel()
	e := sample(100, 100)
	full, err := e.Render(64 << 10)
	if err != nil || len(full.LeftOut) != 0 {
		t.Fatal(err, full.LeftOut)
	}
	first := len(full.Input) - len(renderFact(e.Facts[2])) - len(renderFact(e.Facts[3])) - len(renderFact(e.Facts[5]))
	r, err := e.Render(first + 20)
	if err != nil {
		t.Fatal(err)
	}
	_, f3 := r.Sent["F3"]
	_, f4 := r.Sent["F4"]
	_, f5 := r.Sent["F5"]
	_, f6 := r.Sent["F6"]
	if len(r.Input) > first+20 || len(r.LeftOut) != 3 || f3 || f4 || f6 || !f5 {
		t.Errorf("left out %v, sent %v, %d bytes", r.LeftOut, r.Sent, len(r.Input))
	}
	if _, err := e.Render(first - 1); !errors.Is(err, ErrTooBig) {
		t.Errorf("first claims past the cap: %v", err)
	}
}

func TestLessOrdersVersionsByNumber(t *testing.T) {
	t.Parallel()
	if !less("v0.9.0", "v0.10.0") || less("v1.0.0", "v1.0.0") || less("v2.0.0", "v1.99.99") {
		t.Error("less")
	}
}
