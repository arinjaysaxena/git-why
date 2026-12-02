package tui

import (
	"context"
	"io"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arinjaysaxena/git-why/internal/pipeline"
	"github.com/arinjaysaxena/git-why/internal/render"
)

// Run opens the browser on res and blocks until the user quits or ctx ends.
// in and out are the terminal; tests pass buffers.
func Run(ctx context.Context, res *pipeline.Result, in io.Reader, out io.Writer) error {
	m := New(res.Graph, render.Location(res), res.Code)
	p := tea.NewProgram(m, tea.WithInput(in), tea.WithOutput(out), tea.WithContext(ctx), tea.WithAltScreen())
	_, err := p.Run()
	return err
}
