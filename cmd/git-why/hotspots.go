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
	git := gitx.New(top)
	threads := mirrorThreads(ctx, git, o.hooks)
	res, err := hotspots.Find(ctx, git, hotspots.Options{Paths: paths, Since: o.SinceTime, Limit: o.Limit, Threads: threads})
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
		note := ""
		if h.ReviewThreads > 0 {
			note = fmt.Sprintf("  [%s]", count(h.ReviewThreads, "review thread", "review threads"))
		}
		if _, err := fmt.Fprintf(out, "%3d×  %-*s  %s%s\n", h.Changes, width, h.Describe(), text, note); err != nil {
			return err
		}
	}
	return nil
}

// mirrorThreads returns the review threads of the offline mirror, if one was synced, as hotspot weights.
func mirrorThreads(ctx context.Context, g *gitx.Client, hooks *forgeHooks) []hotspots.Thread {
	var getenv func(string) string
	if hooks != nil {
		getenv = hooks.getenv
	}
	om, err := openMirrorStore(ctx, g, getenv)
	if err != nil {
		return nil
	}
	if _, ok, err := om.store.Meta(); err != nil || !ok {
		return nil
	}
	stored, err := om.store.ReviewThreads()
	if err != nil {
		return nil
	}
	out := make([]hotspots.Thread, len(stored))
	for i, t := range stored {
		out[i] = hotspots.Thread{File: t.Path, Start: t.Start, End: t.End}
	}
	return out
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
