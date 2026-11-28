// Package rank scores the nodes of an evidence graph by how much they explain
// the target lines, and prunes the graph so the write-up stays focused.
//
// Scoring is deterministic and additive: every contribution is recorded as a
// named Part, so `--explain` can show exactly why a node ranked where it did.
package rank

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/arinjaysaxena/git-why/internal/evidence"
	"github.com/arinjaysaxena/git-why/internal/forge"
)

// Weights of the scoring signals. They are exported as constants so tests and
// documentation refer to one source of truth.
const (
	// WeightOverlap scales the share of the target range a commit's hunks cover.
	WeightOverlap = 3.0
	// WeightIntroduced is added to the commit that created the lines.
	WeightIntroduced = 2.0
	// WeightRecency is the most a node gains from being recent.
	WeightRecency = 1.0
	// WeightExactAnchor is added to review comments anchored on the exact target lines.
	WeightExactAnchor = 3.0
	// WeightNearAnchor is added to comments that were anchored on the lines when written but have since drifted.
	WeightNearAnchor = 1.5
	// WeightKeyword is added per identifier of the target line found in a node's text, up to MaxKeywordHits.
	WeightKeyword = 0.5
	// MaxKeywordHits caps the keyword contribution.
	MaxKeywordHits = 3
	// WeightMaintainer is added when the author is a known maintainer.
	WeightMaintainer = 0.5
	// PenaltyRenameOnly is subtracted from commits that only moved the file.
	PenaltyRenameOnly = 1.0
	// PenaltyTrivialComment is subtracted from review comments with almost no content ("lgtm").
	PenaltyTrivialComment = 4.5
	// PrInheritance is the share of its best commit or comment a pull request inherits.
	PrInheritance = 0.8
	// IssueClosesShare and IssueMentionsShare are the shares an issue inherits from a PR or node that closes or mentions it.
	IssueClosesShare   = 0.7
	IssueMentionsShare = 0.4
)

// HalfLife is how long it takes the recency signal to halve.
const HalfLife = 2 * 365 * 24 * time.Hour

// Options configures scoring and pruning.
type Options struct {
	// Now is the reference time for recency; zero means time.Now().
	Now time.Time
	// Range is the target line range, used to decide whether a review comment is anchored on it.
	Range forge.Range
	// Code is the text of the target lines; its identifiers are the keywords that relate nodes to the code.
	Code []string
	// MinScore drops nodes scoring below it (default 1.0 when zero; use a negative value to keep everything).
	MinScore float64
	// Max caps how many nodes of each kind survive; zero means the defaults in DefaultMax.
	Max map[evidence.Kind]int
}

// DefaultMax is the per-kind cap used when Options.Max leaves a kind unset.
var DefaultMax = map[evidence.Kind]int{
	evidence.KindCommit:        12,
	evidence.KindPullRequest:   6,
	evidence.KindIssue:         6,
	evidence.KindReviewComment: 10,
}

// DefaultMinScore is the pruning threshold when Options.MinScore is zero.
const DefaultMinScore = 1.0

// Part is one named contribution to a score.
type Part struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
	Note  string  `json:"note,omitempty"`
}

// Score is the total for one node with its breakdown.
type Score struct {
	ID    string  `json:"id"`
	Total float64 `json:"total"`
	Parts []Part  `json:"parts"`
	// Kept is set by Prune: whether the node survived.
	Kept bool `json:"kept"`
	// Reason says why a pruned node was dropped; empty for kept nodes.
	Reason string `json:"reason,omitempty"`
}

// Ranking holds a score for every node of the graph it was computed from.
type Ranking struct {
	Scores map[string]*Score
	order  []string
}

// Ordered returns the scores best first; ties keep graph order.
func (r *Ranking) Ordered() []*Score {
	out := make([]*Score, 0, len(r.order))
	for _, id := range r.order {
		out = append(out, r.Scores[id])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Total > out[j].Total })
	return out
}

func (s *Score) add(name string, v float64, note string) {
	if v == 0 {
		return
	}
	s.Parts = append(s.Parts, Part{Name: name, Value: round(v), Note: note})
	s.Total = round(s.Total + v)
}

func round(v float64) float64 { return math.Round(v*1000) / 1000 }

// Compute scores every node of g.
func Compute(g *evidence.Graph, opts Options) *Ranking {
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}
	keywords := Keywords(opts.Code)
	r := &Ranking{Scores: map[string]*Score{}}
	for _, n := range g.Nodes {
		r.Scores[n.ID] = &Score{ID: n.ID}
		r.order = append(r.order, n.ID)
	}

	// Pass 1: intrinsic signals.
	for _, n := range g.Nodes {
		s := r.Scores[n.ID]
		switch n.Kind {
		case evidence.KindCommit:
			scoreCommit(s, n, now)
		case evidence.KindReviewComment:
			scoreComment(s, n, opts.Range, now)
		case evidence.KindPullRequest:
			if n.Merged {
				s.add("merged", 0.5, "")
			}
			s.add("recency", recency(n.Time, now), "")
		case evidence.KindIssue:
			s.add("recency", recency(n.Time, now), "")
		}
		hits := keywordHits(n, keywords)
		s.add("keywords", WeightKeyword*float64(min(len(hits), MaxKeywordHits)), strings.Join(hits, ", "))
		if n.Maintainer {
			s.add("maintainer", WeightMaintainer, n.Author)
		}
	}

	// Pass 2: pull requests inherit from what they introduced and what was said on them,
	// then issues inherit from the pull requests that close or mention them.
	for _, pr := range g.OfKind(evidence.KindPullRequest) {
		best, from := 0.0, ""
		for _, c := range g.In(pr.ID, evidence.EdgeIntroducedBy) {
			if t := r.Scores[c.ID].Total; t > best {
				best, from = t, c.ID
			}
		}
		for _, c := range g.In(pr.ID, evidence.EdgeDiscussedIn) {
			if t := r.Scores[c.ID].Total; t > best {
				best, from = t, c.ID
			}
		}
		if from != "" {
			r.Scores[pr.ID].add("inherited", PrInheritance*best, "from "+from)
		}
	}
	for _, is := range g.OfKind(evidence.KindIssue) {
		s := r.Scores[is.ID]
		best, from, share := 0.0, "", 0.0
		for _, e := range g.Edges {
			if e.To != is.ID || (e.Type != evidence.EdgeCloses && e.Type != evidence.EdgeMentions) {
				continue
			}
			sh := IssueMentionsShare
			if e.Type == evidence.EdgeCloses {
				sh = IssueClosesShare
			}
			if v := sh * r.Scores[e.From].Total; v > best {
				best, from, share = v, e.From, sh
			}
		}
		if from != "" {
			s.add("linked", best, "from "+from+" x"+strconv.FormatFloat(share, 'f', -1, 64))
		}
	}
	return r
}

func scoreCommit(s *Score, n *evidence.Node, now time.Time) {
	s.add("overlap", WeightOverlap*n.LineOverlap, "")
	if n.Introduced {
		s.add("introduced", WeightIntroduced, "created these lines")
	}
	s.add("recency", recency(n.Time, now), "")
	if n.Renamed && n.LineOverlap == 0 {
		s.add("rename-only", -PenaltyRenameOnly, "moved the file without touching the lines")
	}
}

func scoreComment(s *Score, n *evidence.Node, target forge.Range, now time.Time) {
	s.add("base", 1.0, "")
	onTarget := target.Start > 0 && n.Line >= target.Start && n.Line <= target.End
	switch {
	case onTarget && !n.Outdated:
		s.add("exact-anchor", WeightExactAnchor, "on the target lines")
	case n.Outdated || target.Start > 0:
		s.add("near-anchor", WeightNearAnchor, "anchored on these lines before they moved")
	}
	s.add("recency", recency(n.Time, now), "")
	if trivial(n.Body) {
		s.add("trivial", -PenaltyTrivialComment, "almost no content")
	}
}

// trivial reports whether a comment has too little text to carry a reason.
func trivial(body string) bool {
	words := 0
	for _, f := range strings.Fields(body) {
		if strings.ContainsFunc(f, unicode.IsLetter) {
			words++
		}
	}
	return words < 3
}

// recency decays from WeightRecency (now) towards 0 with HalfLife.
func recency(t, now time.Time) float64 {
	if t.IsZero() {
		return 0
	}
	age := now.Sub(t)
	if age < 0 {
		age = 0
	}
	return WeightRecency * math.Pow(0.5, float64(age)/float64(HalfLife))
}

var wordRE = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// stop lists words too common in code or prose to relate a node to a line.
var stop = map[string]bool{
	"func": true, "return": true, "const": true, "let": true, "var": true, "int": true, "string": true, "bool": true,
	"true": true, "false": true, "nil": true, "null": true, "this": true, "that": true, "with": true, "from": true,
	"for": true, "the": true, "and": true, "not": true, "else": true, "elif": true, "def": true, "class": true,
	"public": true, "private": true, "static": true, "void": true, "new": true, "err": true, "error": true,
	"none": true, "self": true, "import": true, "range": true, "len": true, "type": true, "struct": true,
}

// tokens splits text into lowercase identifier words, adding the parts of
// camelCase and snake_case names so "maxAttempts" relates to "attempts".
func tokens(text string) map[string]bool {
	out := map[string]bool{}
	for _, w := range wordRE.FindAllString(text, -1) {
		add := func(t string) {
			t = strings.ToLower(t)
			if len(t) >= 4 && !stop[t] {
				out[t] = true
			}
		}
		add(w)
		for _, part := range splitIdent(w) {
			add(part)
		}
	}
	return out
}

func splitIdent(w string) []string {
	var parts []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			parts = append(parts, string(cur))
			cur = cur[:0]
		}
	}
	runes := []rune(w)
	for i, c := range runes {
		switch {
		case c == '_':
			flush()
		case unicode.IsUpper(c) && i > 0 && (unicode.IsLower(runes[i-1]) || unicode.IsDigit(runes[i-1])):
			flush()
			cur = append(cur, c)
		default:
			cur = append(cur, c)
		}
	}
	flush()
	if len(parts) == 1 {
		return nil
	}
	return parts
}

// Keywords extracts the identifier words of the target lines, sorted.
func Keywords(code []string) []string {
	set := tokens(strings.Join(code, "\n"))
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// keywordHits lists the keywords that occur in a node's own text.
func keywordHits(n *evidence.Node, keywords []string) []string {
	if len(keywords) == 0 {
		return nil
	}
	text := tokens(n.Title + "\n" + n.Body + "\n" + strings.Join(n.Added, "\n") + "\n" + strings.Join(n.Removed, "\n"))
	var hits []string
	for _, k := range keywords {
		if text[k] {
			hits = append(hits, k)
		}
	}
	return hits
}
