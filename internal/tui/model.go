package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/arinjaysaxena/git-why/internal/evidence"
	"github.com/arinjaysaxena/git-why/internal/render"
)

const (
	minWidth  = 60
	minHeight = 8
	reverse   = "\x1b[7m"
	bold      = "\x1b[1m"
	dim       = "\x1b[2m"
	reset     = "\x1b[0m"
)

// Model is the bubbletea model. All state changes go through Update, so tests
// drive it with synthetic key messages and read View.
type Model struct {
	graph  *evidence.Graph
	title  string
	code   []string
	items  []Item
	cursor int
	// link is the highlighted entry of the selected node's link list.
	link int
	// scroll is the first visible line of the detail pane.
	scroll int
	// trail holds the cursor positions visited before the last jump, for back.
	trail         []int
	width, height int
}

// New returns a model browsing g. title is shown in the header; code holds the
// traced lines.
func New(g *evidence.Graph, title string, code []string) *Model {
	return &Model{graph: g, title: title, code: code, items: Tree(g), width: 100, height: 30}
}

// Selected returns the highlighted node, or nil for an empty graph.
func (m *Model) Selected() *evidence.Node {
	if len(m.items) == 0 {
		return nil
	}
	return m.items[m.cursor].Node
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd { return nil }

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "down", "j":
			m.moveCursor(1)
		case "up", "k":
			m.moveCursor(-1)
		case "g", "home":
			m.setCursor(0)
		case "G", "end":
			m.setCursor(len(m.items) - 1)
		case "pgdown", "ctrl+d":
			m.scroll += m.bodyHeight() / 2
			m.clampScroll()
		case "pgup", "ctrl+u":
			m.scroll -= m.bodyHeight() / 2
			m.clampScroll()
		case "tab", "]":
			m.moveLink(1)
		case "shift+tab", "[":
			m.moveLink(-1)
		case "enter", "l", "right":
			m.follow()
		case "esc", "backspace", "h", "left":
			m.back()
		}
	}
	return m, nil
}

func (m *Model) moveCursor(d int) { m.setCursor(m.cursor + d) }

func (m *Model) setCursor(i int) {
	if len(m.items) == 0 {
		return
	}
	i = max(0, min(i, len(m.items)-1))
	if i != m.cursor {
		m.cursor, m.link, m.scroll = i, 0, 0
	}
}

func (m *Model) moveLink(d int) {
	n := len(m.links())
	if n == 0 {
		return
	}
	m.link = ((m.link+d)%n + n) % n
}

func (m *Model) links() []Link {
	sel := m.Selected()
	if sel == nil {
		return nil
	}
	return Links(m.graph, sel.ID)
}

// follow jumps to the highlighted linked node.
func (m *Model) follow() {
	links := m.links()
	if len(links) == 0 {
		return
	}
	target := links[min(m.link, len(links)-1)].Node
	for i, it := range m.items {
		if it.Node.ID == target.ID {
			m.trail = append(m.trail, m.cursor)
			m.cursor, m.link, m.scroll = i, 0, 0
			return
		}
	}
}

func (m *Model) back() {
	if len(m.trail) == 0 {
		return
	}
	m.cursor = m.trail[len(m.trail)-1]
	m.trail = m.trail[:len(m.trail)-1]
	m.link, m.scroll = 0, 0
}

func (m *Model) bodyHeight() int { return max(m.height, minHeight) - 3 }

func (m *Model) clampScroll() {
	lines := m.detailLines(m.detailWidth())
	m.scroll = max(0, min(m.scroll, len(lines)-m.bodyHeight()))
}

func (m *Model) listWidth() int   { return max(m.width, minWidth) * 2 / 5 }
func (m *Model) detailWidth() int { return max(m.width, minWidth) - m.listWidth() - 3 }

// View implements tea.Model.
func (m *Model) View() string {
	var b strings.Builder
	w := max(m.width, minWidth)
	b.WriteString(bold + clip(m.title, w) + reset + "\n")
	if len(m.items) == 0 {
		b.WriteString("\nNo evidence was found for this target.\n\nq quit\n")
		return b.String()
	}
	body := m.bodyHeight()
	list := m.listLines(body)
	detail := m.detailLines(m.detailWidth())
	m.clampScroll()
	for i := 0; i < body; i++ {
		l, d := "", ""
		if i < len(list) {
			l = list[i]
		}
		if j := m.scroll + i; j < len(detail) {
			d = detail[j]
		}
		b.WriteString(pad(l, m.listWidth()) + " │ " + clip(d, m.detailWidth()) + "\n")
	}
	b.WriteString(dim + clip(fmt.Sprintf("%d/%d  j/k move · tab links · enter follow · esc back · pgup/pgdn scroll · q quit", m.cursor+1, len(m.items)), w) + reset)
	return b.String()
}

// listLines renders the visible window of the tree, keeping the cursor in view.
func (m *Model) listLines(height int) []string {
	start := 0
	if m.cursor >= height {
		start = m.cursor - height + 1
	}
	end := min(start+height, len(m.items))
	out := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		text := strings.Repeat("  ", m.items[i].Depth) + Label(m.items[i].Node)
		text = pad(text, m.listWidth())
		if i == m.cursor {
			text = reverse + text + reset
		}
		out = append(out, text)
	}
	return out
}

// detailLines renders the selected node: its facts, text, the lines it touched
// and the nodes it links to.
func (m *Model) detailLines(width int) []string {
	n := m.Selected()
	if n == nil {
		return nil
	}
	var out []string
	add := func(s string) { out = append(out, s) }
	para := func(text string) {
		for _, raw := range strings.Split(strings.TrimSpace(text), "\n") {
			if strings.TrimSpace(raw) == "" {
				add("")
				continue
			}
			out = append(out, render.Wrap(raw, width)...)
		}
	}
	add(bold + clip(Label(n), width) + reset)
	add(facts(n))
	if n.URL != "" {
		add(n.URL)
	}
	add("")
	if n.Body != "" {
		para(n.Body)
		add("")
	}
	if len(n.Removed)+len(n.Added) > 0 {
		add("Changed lines in the traced range:")
		for _, l := range n.Removed {
			add("- " + l)
		}
		for _, l := range n.Added {
			add("+ " + l)
		}
		add("")
	}
	if links := m.links(); len(links) > 0 {
		add("Links (tab to select, enter to follow):")
		for i, l := range links {
			text := clip(fmt.Sprintf("  %s: %s", l.Label, Label(l.Node)), width)
			if i == m.link {
				text = reverse + text + reset
			}
			add(text)
		}
	}
	return out
}

func facts(n *evidence.Node) string {
	var parts []string
	if n.Author != "" {
		parts = append(parts, "@"+n.Author)
	}
	if !n.Time.IsZero() {
		parts = append(parts, n.Time.UTC().Format("2006-01-02"))
	}
	switch n.Kind {
	case evidence.KindPullRequest:
		if n.Merged {
			parts = append(parts, "merged")
		} else {
			parts = append(parts, "open")
		}
	case evidence.KindIssue:
		if n.State != "" {
			parts = append(parts, n.State)
		}
		if len(n.Labels) > 0 {
			parts = append(parts, strings.Join(n.Labels, ", "))
		}
	case evidence.KindCommit:
		if n.Introduced {
			parts = append(parts, "introduced these lines")
		}
		if n.Renamed {
			parts = append(parts, "file moved")
		}
	case evidence.KindReviewComment:
		if n.Outdated {
			parts = append(parts, "outdated")
		} else if n.Resolved {
			parts = append(parts, "resolved")
		}
	}
	return strings.Join(parts, " · ")
}

// clip cuts s to at most width runes. Escape sequences in s are not counted
// specially, so only plain text is clipped; styled lines go through pad.
func clip(s string, width int) string {
	if utf8.RuneCountInString(s) <= width || strings.Contains(s, "\x1b") {
		return s
	}
	r := []rune(s)
	return string(r[:max(width-1, 0)]) + "…"
}

// pad truncates or space-pads plain text to exactly width runes.
func pad(s string, width int) string {
	n := utf8.RuneCountInString(s)
	switch {
	case strings.Contains(s, "\x1b"):
		return s
	case n > width:
		return string([]rune(s)[:max(width-1, 0)]) + "…"
	default:
		return s + strings.Repeat(" ", width-n)
	}
}
