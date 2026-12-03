package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/arinjaysaxena/git-why/internal/lsp"
)

// newLSPCmd serves hover requests over stdio: the editor-neutral way to show the --hover card on any line.
func newLSPCmd() *cobra.Command {
	o := &options{}
	cmd := &cobra.Command{
		Use:   "lsp",
		Short: "Run a language server that shows why a line looks the way it does on hover",
		Long: "lsp speaks the Language Server Protocol over stdin and stdout and answers textDocument/hover with the\n" +
			"same compact card as --hover. Point any editor with generic LSP support at `git-why lsp`; it works for\n" +
			"every file type because it reads the file and its git history from disk, not the editor's buffer.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o.Err = cmd.ErrOrStderr()
			o.DepthSet = cmd.Flags().Changed("depth")
			if o.Depth < 1 {
				return usagef("--depth must be at least 1, got %d", o.Depth)
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			return serveLSP(ctx, cmd.InOrStdin(), cmd.OutOrStdout(), o)
		},
	}
	f := cmd.Flags()
	f.IntVar(&o.Depth, "depth", defaultDepth, "maximum number of commits to walk per hover")
	f.BoolVar(&o.NoNetwork, "no-network", false, "use local git history only (faster hovers)")
	f.BoolVar(&o.NoCache, "no-cache", false, "do not read or write the on-disk response cache")
	return cmd
}

// serveLSP runs the language server until the client exits.
func serveLSP(ctx context.Context, in io.Reader, out io.Writer, o *options) error {
	srv := &lsp.Server{
		Name:    "git-why",
		Version: version,
		Log:     o.Err,
		Hover:   lspHover(o),
	}
	return srv.Serve(ctx, in, out)
}

// lspHover builds the HoverFunc: it runs the --hover analysis for one line of a file inside that file's repository.
// Notices (no token, no remote) are dropped, because an editor cannot show them next to a hover.
func lspHover(base *options) lsp.HoverFunc {
	return func(ctx context.Context, file string, line int) (string, error) {
		o := *base
		o.Hover, o.Err = true, io.Discard
		// The command runs inside the file's directory, so the bare file name resolves to the right repository path
		// on every platform (an absolute Windows path would collide with the file:line separator).
		o.Targets = []string{fmt.Sprintf("%s:%d", filepath.Base(file), line)}
		var buf bytes.Buffer
		if err := analyzeIn(ctx, filepath.Dir(file), &buf, &o); err != nil {
			return "", err
		}
		return buf.String(), nil
	}
}
