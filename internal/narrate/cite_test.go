package narrate

import (
	"reflect"
	"strings"
	"testing"
)

func has(ids ...string) func(string) bool {
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	return func(id string) bool { return set[id] }
}

func TestCheckDropsUncitedSentencesAndKeepsStructure(t *testing.T) {
	in := `## Why it looks like this
The cap exists because of the outage [PR1][I1]. It is also what everyone expects. Three matches the timeout [R1].

## Constraints still in force
- Changing it affects the load balancer budget [R1].
- Nobody likes it.

## Tried before
Everything is fine.
`
	got := Check(in, has("PR1", "I1", "R1"), Drop)
	want := `## Why it looks like this

The cap exists because of the outage [PR1][I1]. Three matches the timeout [R1].

## Constraints still in force

- Changing it affects the load balancer budget [R1].

## Tried before

_No cited evidence._
`
	if got.Text != want {
		t.Errorf("text:\n%s\nwant:\n%s", got.Text, want)
	}
	if got.Kept != 3 || !reflect.DeepEqual(got.Cited, []string{"PR1", "I1", "R1"}) {
		t.Errorf("kept=%d cited=%v", got.Kept, got.Cited)
	}
	wantDropped := []string{"It is also what everyone expects.", "Nobody likes it.", "Everything is fine."}
	if !reflect.DeepEqual(got.Dropped, wantDropped) {
		t.Errorf("dropped = %q", got.Dropped)
	}
}

func TestCheckStripsInventedCitationsAndDropsWhatRemainsUngrounded(t *testing.T) {
	got := Check("Real claim [C1]. Invented claim [C9]. Mixed claim [C1][PR7].", has("C1"), Drop)
	if got.Text != "Real claim [C1]. Mixed claim [C1].\n" {
		t.Errorf("text = %q", got.Text)
	}
	if len(got.Dropped) != 1 || got.Dropped[0] != "Invented claim ." && got.Dropped[0] != "Invented claim" {
		t.Errorf("dropped = %q", got.Dropped)
	}
	if strings.Contains(got.Text, "C9") || strings.Contains(got.Text, "PR7") {
		t.Error("unknown ids must not survive")
	}
}

func TestCheckFlagModeKeepsButMarksUncited(t *testing.T) {
	got := Check("Grounded [C1]. Ungrounded.", has("C1"), Flag)
	if got.Text != "Grounded [C1]. Ungrounded."+UncitedMarker+"\n" {
		t.Errorf("text = %q", got.Text)
	}
	if got.Kept != 1 || len(got.Dropped) != 1 {
		t.Errorf("kept=%d dropped=%q", got.Kept, got.Dropped)
	}
}

func TestCheckAcceptsCitationsBeforeOrAfterThePeriod(t *testing.T) {
	got := Check("Before the period [C1]. After the period. [C2] Then more text [C1].", has("C1", "C2"), Drop)
	if got.Kept != 3 || len(got.Dropped) != 0 {
		t.Errorf("kept=%d dropped=%q text=%q", got.Kept, got.Dropped, got.Text)
	}
}

func TestCheckDoesNotSplitOnAbbreviationsOrVersions(t *testing.T) {
	got := Check("Pinned to v1.2 for compatibility, e.g. with older clients [C1].", has("C1"), Drop)
	if got.Kept != 1 || len(got.Dropped) != 0 {
		t.Errorf("kept=%d dropped=%q", got.Kept, got.Dropped)
	}
}

func TestCheckHandlesNumberedListsAndEmptyInput(t *testing.T) {
	got := Check("1. First reason [C1].\n2. Unsupported.\n3) Third reason [C2].", has("C1", "C2"), Drop)
	if got.Text != "1. First reason [C1].\n3) Third reason [C2].\n" {
		t.Errorf("text = %q", got.Text)
	}
	if e := Check("  \n\n", has(), Drop); e.Text != "" || e.Kept != 0 {
		t.Errorf("empty input: %+v", e)
	}
}

func TestCheckNeverReturnsAnUncitedSentenceInDropMode(t *testing.T) {
	// Property-style sweep over mixed inputs: whatever the model says, each output sentence cites an existing id.
	inputs := []string{
		"No citations at all.",
		"[C1] only a citation",
		"Claim [C1]; another claim without one. Final [C2].",
		"- bullet [PR1]\n- bullet two\n  continuation line",
		"Line one [C1]\r\nLine two\r\n",
	}
	exists := has("C1", "C2", "PR1")
	for _, in := range inputs {
		for _, line := range strings.Split(Check(in, exists, Drop).Text, "\n") {
			if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") || line == "_No cited evidence._" {
				continue
			}
			for _, s := range sentences(line) {
				if _, ids := validate(s, exists); len(ids) == 0 {
					t.Errorf("input %q produced uncited sentence %q", in, s)
				}
			}
		}
	}
}
