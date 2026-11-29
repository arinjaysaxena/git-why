package narrate

import (
	"regexp"
	"strings"
)

// Mode says what happens to a sentence that cites nothing valid.
type Mode int

const (
	// Drop removes uncited sentences from the write-up.
	Drop Mode = iota
	// Flag keeps them, marked with UncitedMarker, so a reader can see what was not grounded.
	Flag
)

// UncitedMarker is appended to flagged sentences.
const UncitedMarker = " [uncited]"

// Checked is a write-up after citation checking.
type Checked struct {
	// Text is the write-up with unsupported sentences dropped (or flagged) and unknown citations removed.
	Text string
	// Kept counts sentences that cite at least one existing evidence id.
	Kept int
	// Dropped lists the sentences that cited nothing valid, in order (also when Mode is Flag).
	Dropped []string
	// Cited lists the evidence ids the kept sentences cite, in order of first use.
	Cited []string
}

var (
	citation  = regexp.MustCompile(`\[((?:C|PR|I|R)\d+)\]`)
	heading   = regexp.MustCompile(`^\s{0,3}#{1,6}\s`)
	listStart = regexp.MustCompile(`^(\s*(?:[-*+]|\d+[.)])\s+)`)
	// A sentence ends at . ! or ? followed by optional citations, then whitespace or the end of the line.
	boundary = regexp.MustCompile(`[.!?]+(?:\s*\[(?:C|PR|I|R)\d+\])*(?:\s+|$)`)
	// Abbreviations whose trailing dot does not end a sentence.
	abbreviations = map[string]bool{"e.g.": true, "i.e.": true, "vs.": true, "etc.": true, "cf.": true}
)

// Check enforces the grounding rule: every sentence must cite at least one
// evidence id for which exists returns true. Citations of unknown ids are
// removed from the text (a model must not invent sources); a sentence left
// with no valid citation is dropped or flagged according to mode. Headings are
// kept, and a section that ends up empty gets a one-line note so the
// structure survives.
func Check(answer string, exists func(id string) bool, mode Mode) Checked {
	var out Checked
	seenCited := map[string]bool{}
	var lines []string
	pendingHeading := -1 // index in lines of a heading with no content yet
	flushEmpty := func() {
		if pendingHeading >= 0 {
			lines = append(lines, "_No cited evidence._")
			pendingHeading = -1
		}
	}
	for _, raw := range strings.Split(strings.ReplaceAll(answer, "\r\n", "\n"), "\n") {
		line := strings.TrimRight(raw, " \t")
		switch {
		case strings.TrimSpace(line) == "":
			continue
		case heading.MatchString(line):
			flushEmpty()
			lines = append(lines, "", line, "")
			pendingHeading = len(lines) - 2
			continue
		}
		prefix := ""
		if m := listStart.FindString(line); m != "" {
			prefix, line = m, line[len(m):]
		}
		var kept []string
		for _, s := range sentences(line) {
			clean, ids := validate(s, exists)
			if len(ids) == 0 {
				out.Dropped = append(out.Dropped, strings.TrimSpace(citation.ReplaceAllString(s, "")))
				if mode == Flag && strings.TrimSpace(clean) != "" {
					kept = append(kept, clean+UncitedMarker)
				}
				continue
			}
			out.Kept++
			for _, id := range ids {
				if !seenCited[id] {
					seenCited[id] = true
					out.Cited = append(out.Cited, id)
				}
			}
			kept = append(kept, clean)
		}
		if len(kept) == 0 {
			continue
		}
		pendingHeading = -1
		lines = append(lines, prefix+strings.Join(kept, " "))
	}
	flushEmpty()
	out.Text = strings.TrimSpace(strings.Join(lines, "\n")) + "\n"
	if out.Text == "\n" {
		out.Text = ""
	}
	return out
}

// validate removes citations of unknown ids from s and returns the cleaned
// sentence with the distinct valid ids it cites.
func validate(s string, exists func(string) bool) (string, []string) {
	var ids []string
	seen := map[string]bool{}
	clean := citation.ReplaceAllStringFunc(s, func(m string) string {
		id := citation.FindStringSubmatch(m)[1]
		if !exists(id) {
			return ""
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
		return m
	})
	clean = strings.Join(strings.Fields(clean), " ")
	clean = strings.ReplaceAll(clean, " .", ".")
	return clean, ids
}

// sentences splits one line of text into sentences, keeping trailing citations with their sentence.
func sentences(line string) []string {
	var out []string
	start := 0
	for _, loc := range boundary.FindAllStringIndex(line, -1) {
		end := loc[1]
		piece := strings.TrimSpace(line[start:end])
		if abbreviated(piece) && end < len(line) {
			continue // keep scanning: "e.g. foo" is not a boundary
		}
		if piece != "" {
			out = append(out, piece)
		}
		start = end
	}
	if rest := strings.TrimSpace(line[start:]); rest != "" {
		out = append(out, rest)
	}
	return out
}

func abbreviated(piece string) bool {
	fields := strings.Fields(piece)
	if len(fields) == 0 {
		return false
	}
	return abbreviations[strings.ToLower(fields[len(fields)-1])]
}
