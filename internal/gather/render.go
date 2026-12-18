package gather

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// ErrTooBig means the facts that claim the input first do not fit it.
var ErrTooBig = errors.New("the release facts and each adopter's version, pin, tag, stack and file names do not fit the input")

// Rendered is the input for one call.
type Rendered struct {
	Input   []byte
	Sent    map[string]string // each fact in Input, by ID: its text as sent, with the cut marker when cut
	LeftOut []string          // each fact left out for want of room, as "ID source"
}

func renderFact(f Fact) string { return "[" + f.ID + "] " + f.Source + "\n" + f.Text + "\n\n" }

// Render returns the facts as the call's input, at most limit bytes. Every first-claim fact is whole. The
// room left is split into equal shares, one per adopter, and a share an adopter does not use goes to the
// others. Within a share, ACs come first, then plan ideas, then closed notes. A fact cut to fit keeps its
// ID and source and ends with a cut marker; a fact with no room for its ID and source is left out.
func (e *Event) Render(limit int) (Rendered, error) {
	r := Rendered{Sent: map[string]string{}}
	head := fmt.Sprintf("Release: %s %s (previous release: %s)\nAdopters: %s\n\n# Release %s %s\n\n",
		e.Repo, e.Tag, orNone(e.Prev), orNone(strings.Join(e.Adopters, ", ")), e.Repo, e.Tag)
	first := map[string]*strings.Builder{"": {}}
	optional := map[string][]Fact{}
	for _, a := range e.Adopters {
		first[a] = &strings.Builder{}
		first[a].WriteString("# Adopter " + a + "\n\n")
	}
	size := len(head)
	for _, f := range e.Facts {
		if f.Kind.FirstClaim() {
			first[f.Owner].WriteString(renderFact(f))
			r.Sent[f.ID] = f.Text
			continue
		}
		optional[f.Owner] = append(optional[f.Owner], f)
	}
	for _, b := range first {
		size += b.Len()
	}
	if size > limit {
		return Rendered{}, fmt.Errorf("%w: they take %d bytes of %d", ErrTooBig, size, limit)
	}
	shares := e.shares(optional, limit-size)
	var out strings.Builder
	out.WriteString(head)
	out.WriteString(first[""].String())
	for _, a := range e.Adopters {
		out.WriteString(first[a].String())
		room := shares[a]
		for _, f := range optional[a] {
			text := renderFact(f)
			if len(text) <= room {
				out.WriteString(text)
				room -= len(text)
				r.Sent[f.ID] = f.Text
				continue
			}
			// The marker's number is at most as long as the text's length.
			cutTo := room - len("["+f.ID+"] "+f.Source+"\n") - len(fmt.Sprintf("\n[cut: %d bytes]\n\n", len(f.Text)))
			if cutTo <= 0 {
				r.LeftOut = append(r.LeftOut, f.ID+" "+f.Source)
				continue
			}
			for cutTo > 0 && !utf8.RuneStart(f.Text[cutTo]) {
				cutTo--
			}
			kept := f.Text[:cutTo] + fmt.Sprintf("\n[cut: %d bytes]", len(f.Text)-cutTo)
			text = "[" + f.ID + "] " + f.Source + "\n" + kept + "\n\n"
			out.WriteString(text)
			room -= len(text)
			r.Sent[f.ID] = kept
		}
	}
	r.Input = []byte(out.String())
	return r, nil
}

// shares splits room among the adopters: equal shares, and an adopter that needs less than its share
// leaves the rest to the others. Within an adopter, its facts are put in their order of claim.
func (e *Event) shares(optional map[string][]Fact, room int) map[string]int {
	need := map[string]int{}
	for a, fs := range optional {
		sort.SliceStable(fs, func(i, j int) bool { return fs[i].Kind < fs[j].Kind })
		for _, f := range fs {
			need[a] += len(renderFact(f))
		}
	}
	order := append([]string{}, e.Adopters...)
	sort.SliceStable(order, func(i, j int) bool { return need[order[i]] < need[order[j]] })
	out := map[string]int{}
	for i, a := range order {
		share := room / (len(order) - i)
		out[a] = min(need[a], share)
		room -= out[a]
	}
	return out
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
