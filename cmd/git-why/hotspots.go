package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/arinjaysaxena/git-why/internal/gitx"
	"github.com/arinjaysaxena/git-why/internal/hotspots"
)

const defaultHotspotLimit = 20

// hotspotsJSON is the --hotspots --json document.
type hotspotsJSON struct {
	SchemaVersion int                `json:"schemaVersion"`
	Hotspots      []hotspots.Hotspot `json:"hotspots"`
	Skipped       []string           `json:"skipped"`
}

// runHotspots lists the lines of the repository that were rewritten most often.
// It reads local history only, so it works offline and needs no token.
func runHotspots(ctx context.Context, top, cwd string, out io.Writer, o *options, notice func(string, ...any)) error {
	var paths []string
	for _, p := range o.Targets {
		rel, err := repoPath(top, cwd, p)
		if err != nil {
			return usagef("%v", err)
		}
		paths = append(paths, rel)
	}
	res, err := hotspots.Find(ctx, gitx.New(top), hotspots.Options{Paths: paths, Since: o.SinceTime, Limit: o.Limit})
	if err != nil {
		return err
	}
	if len(res.Skipped) > 0 {
		notice("skipped %d file(s) whose history could not be replayed reliably: %s", len(res.Skipped), strings.Join(res.Skipped, ", "))
	}
	if o.JSON {
		doc := hotspotsJSON{SchemaVersion: 1, Hotspots: res.Hotspots, Skipped: res.Skipped}
		if doc.Hotspots == nil {
			doc.Hotspots = []hotspots.Hotspot{}
		}
		if doc.Skipped == nil {
			doc.Skipped = []string{}
		}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	if len(res.Hotspots) == 0 {
		_, err = fmt.Fprintln(out, "No line has been rewritten more than once.")
		return err
	}
	width := 0
	for _, h := range res.Hotspots {
		width = max(width, len(h.Describe()))
	}
	for _, h := range res.Hotspots {
		text := h.Text
		if r := []rune(text); len(r) > 72 {
			text = string(r[:71]) + "…"
		}
		if _, err := fmt.Fprintf(out, "%3d×  %-*s  %s\n", h.Changes, width, h.Describe(), text); err != nil {
			return err
		}
	}
	return nil
}
