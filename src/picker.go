package ishuman

import (
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/term"
)

type choice struct {
	name, detail, path string
	on                 bool
}

// picker is a checklist. It only collects a decision; it changes nothing.
type picker struct {
	title, hint string
	verb        string // what enter does
	items       []choice
	cursor      int
	single      bool // choose one item instead of ticking several
	done, ok    bool
}

func interactive() bool {
	return term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
}

// pick shows the checklist. ok is false if the user backed out.
func pick(p picker) (items []choice, ok bool, err error) {
	m, err := tea.NewProgram(p).Run()
	if err != nil {
		return nil, false, err
	}
	p = m.(picker)
	return p.items, p.ok, nil
}

func (p picker) Init() tea.Cmd { return nil }

func (p picker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return p, nil
	}
	switch key.String() {
	case "up", "k":
		p.cursor = (p.cursor + len(p.items) - 1) % len(p.items)
	case "down", "j":
		p.cursor = (p.cursor + 1) % len(p.items)
	case "space", "x":
		if p.single {
			return p, nil
		}
		p.items = append([]choice(nil), p.items...)
		p.items[p.cursor].on = !p.items[p.cursor].on
	case "enter":
		p.done, p.ok = true, true
		if p.single {
			p.items = append([]choice(nil), p.items...)
			p.items[p.cursor].on = true
		}
		return p, tea.Quit
	case "esc", "q", "ctrl+c":
		p.done = true
		return p, tea.Quit
	}
	return p, nil
}

var (
	bold   = lipgloss.NewStyle().Bold(true)
	faint  = lipgloss.NewStyle().Faint(true)
	accent = lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true)
)

func (p picker) View() tea.View {
	if p.done { // clear the list; the caller prints what happened
		return tea.NewView("")
	}
	wName, wDetail := 0, 0
	for _, it := range p.items {
		wName = max(wName, lipgloss.Width(it.name))
		wDetail = max(wDetail, lipgloss.Width(it.detail))
	}
	pad := func(s string, w int) string { return s + strings.Repeat(" ", w-lipgloss.Width(s)) }
	var b strings.Builder
	fmt.Fprintf(&b, "\n%s\n%s\n\n", bold.Render(p.title), faint.Render(p.hint))
	for i, it := range p.items {
		box, name, pointer := "[ ]", pad(it.name, wName), "  "
		if it.on {
			box = accent.Render("[x]")
		}
		if i == p.cursor {
			pointer, name = accent.Render("> "), bold.Render(name)
		}
		if box += " "; p.single {
			box = ""
		}
		fmt.Fprintf(&b, "%s%s%s  %s  %s\n", pointer, box, name, pad(it.detail, wDetail), faint.Render(it.path))
	}
	keys := "space select · enter " + p.verb + " · esc cancel"
	if p.single {
		keys = "enter " + p.verb + " · esc cancel"
	}
	fmt.Fprintf(&b, "\n%s\n", faint.Render(keys))
	return tea.NewView(b.String())
}

// question asks for one line of text.
type question struct {
	title, example, text string
	valid                func(string) bool
	done, ok             bool
}

func prompt(title, example string, valid func(string) bool) (string, bool, error) {
	m, err := tea.NewProgram(question{title: title, example: example, valid: valid}).Run()
	if err != nil {
		return "", false, err
	}
	q := m.(question)
	return q.text, q.ok, nil
}

func (q question) Init() tea.Cmd { return nil }

func (q question) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.PasteMsg:
		q.text += strings.TrimSpace(msg.Content)
	case tea.KeyPressMsg:
		switch msg.String() {
		case "enter":
			if q.valid(q.text) {
				q.done, q.ok = true, true
				return q, tea.Quit
			}
		case "esc", "ctrl+c":
			q.done = true
			return q, tea.Quit
		case "backspace":
			if r := []rune(q.text); len(r) > 0 {
				q.text = string(r[:len(r)-1])
			}
		default:
			q.text += strings.TrimSpace(msg.Text)
		}
	}
	return q, nil
}

func (q question) View() tea.View {
	if q.done {
		return tea.NewView("")
	}
	text := q.text
	if text == "" {
		text = faint.Render(q.example)
	}
	return tea.NewView(fmt.Sprintf("\n%s\n\n%s%s\n\n%s\n", bold.Render(q.title), accent.Render("> "), text,
		faint.Render("enter save · esc cancel")))
}
