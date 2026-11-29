package render

import (
	"encoding/json"
	"io"

	"github.com/arinjaysaxena/git-why/internal/evidence"
	"github.com/arinjaysaxena/git-why/internal/history"
	"github.com/arinjaysaxena/git-why/internal/pipeline"
	"github.com/arinjaysaxena/git-why/internal/rank"
)

// SchemaVersion is the version of the --json document; see docs/json.md.
const SchemaVersion = 1

// Document is the machine-readable result of one analysis.
type Document struct {
	SchemaVersion int        `json:"schemaVersion"`
	Target        TargetInfo `json:"target"`
	// Stop says why the history walk ended: introduced, depth, since or empty.
	Stop history.StopReason `json:"stop"`
	// Online is false when no forge was consulted (--no-network, no remote).
	Online  bool            `json:"online"`
	Notices []string        `json:"notices"`
	Graph   *evidence.Graph `json:"graph"`
	// Ranking is present only with --explain.
	Ranking []*rank.Score `json:"ranking,omitempty"`
}

// TargetInfo is the resolved target.
type TargetInfo struct {
	File   string   `json:"file"`
	Start  int      `json:"start"`
	End    int      `json:"end"`
	Symbol string   `json:"symbol,omitempty"`
	Rev    string   `json:"rev"`
	Code   []string `json:"code"`
}

// NewDocument builds the JSON document for res. With explain the full ranking,
// including pruned nodes, is attached.
func NewDocument(res *pipeline.Result, explain bool) Document {
	d := Document{
		SchemaVersion: SchemaVersion,
		Target: TargetInfo{
			File: res.Resolved.Path, Start: res.Resolved.Start, End: res.Resolved.End,
			Symbol: res.Resolved.Symbol, Rev: res.Rev, Code: nonNil(res.Code),
		},
		Stop:    res.Stop,
		Online:  res.Online,
		Notices: nonNil(res.Notices),
		Graph:   res.Graph,
	}
	if d.Graph.Nodes == nil {
		d.Graph.Nodes = []*evidence.Node{}
	}
	if d.Graph.Edges == nil {
		d.Graph.Edges = []evidence.Edge{}
	}
	if explain {
		d.Ranking = res.Ranking.Ordered()
	}
	return d
}

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// JSON writes the document as indented JSON followed by a newline.
func JSON(w io.Writer, res *pipeline.Result, explain bool) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(NewDocument(res, explain))
}
