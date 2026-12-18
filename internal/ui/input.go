package ui

import (
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// lineInput is a minimal single-line editor for the filter prompt. (The
// bubbles textinput pulls in a clipboard package whose init probes PATH,
// which costs ~120 ms at startup on WSL.)
type lineInput struct {
	value  []rune
	cursor int
	focus  bool
}

func (l *lineInput) Value() string { return string(l.value) }

func (l *lineInput) SetValue(s string) {
	l.value = []rune(s)
	l.cursor = len(l.value)
}

func (l *lineInput) Focus() { l.focus = true }
func (l *lineInput) Blur()  { l.focus = false }

// Update edits the value for one key.
func (l *lineInput) Update(k tea.KeyMsg) {
	switch k.Type {
	case tea.KeyRunes, tea.KeySpace:
		r := k.Runes
		if k.Type == tea.KeySpace {
			r = []rune{' '}
		}
		var clean []rune
		for _, c := range r {
			if !unicode.IsControl(c) {
				clean = append(clean, c)
			}
		}
		l.value = append(l.value[:l.cursor], append(clean, l.value[l.cursor:]...)...)
		l.cursor += len(clean)
	case tea.KeyBackspace:
		if l.cursor > 0 {
			l.value = append(l.value[:l.cursor-1], l.value[l.cursor:]...)
			l.cursor--
		}
	case tea.KeyDelete:
		if l.cursor < len(l.value) {
			l.value = append(l.value[:l.cursor], l.value[l.cursor+1:]...)
		}
	case tea.KeyLeft:
		if l.cursor > 0 {
			l.cursor--
		}
	case tea.KeyRight:
		if l.cursor < len(l.value) {
			l.cursor++
		}
	case tea.KeyHome, tea.KeyCtrlA:
		l.cursor = 0
	case tea.KeyEnd, tea.KeyCtrlE:
		l.cursor = len(l.value)
	case tea.KeyCtrlU:
		l.value = l.value[l.cursor:]
		l.cursor = 0
	case tea.KeyCtrlW:
		i := l.cursor
		for i > 0 && l.value[i-1] == ' ' {
			i--
		}
		for i > 0 && l.value[i-1] != ' ' {
			i--
		}
		l.value = append(l.value[:i], l.value[l.cursor:]...)
		l.cursor = i
	}
}

var styleCursor = lipgloss.NewStyle().Reverse(true)

// View renders "/value" with a block cursor.
func (l *lineInput) View() string {
	var b strings.Builder
	b.WriteString("/")
	before := string(l.value[:l.cursor])
	b.WriteString(before)
	if l.cursor < len(l.value) {
		b.WriteString(styleCursor.Render(string(l.value[l.cursor])))
		b.WriteString(string(l.value[l.cursor+1:]))
	} else {
		b.WriteString(styleCursor.Render(" "))
	}
	return b.String()
}
