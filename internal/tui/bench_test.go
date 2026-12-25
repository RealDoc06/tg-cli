package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/RealDoc06/tg-cli/internal/core"
	"github.com/RealDoc06/tg-cli/internal/demo"
)

// BenchmarkKeystroke types into the composer with a long history loaded, as
// after scrolling back: one update and one frame.
func BenchmarkKeystroke(b *testing.B) {
	for _, n := range []int{50, 1000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			m := newModel(context.Background(), demo.New(), Look{})
			m.width, m.height = 140, 45
			m.chats = []core.Chat{{ID: 7, Kind: core.KindGroup, Title: "Bench"}}
			m.openID, m.focus = 7, focusInput
			m.input.Focus()
			h := &history{loaded: true, done: true}
			start := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
			for i := range n {
				h.msgs = append(h.msgs, core.Message{
					ID: i + 1, ChatID: 7, FromID: int64(i%5 + 1), From: "Someone", Out: i%5 == 0,
					Date: start.Add(time.Duration(i) * time.Minute),
					Text: fmt.Sprint(i, strings.Repeat(" words that wrap across the pane", i%8+1)),
				})
			}
			m.histories[7] = h
			b.ReportAllocs()
			for b.Loop() {
				m.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
				m.View()
				m.input.SetValue("")
			}
		})
	}
}

// A history longer than the cache's usual size must still be remembered
// whole, and resizing must not make the cache grow forever.
func TestWrapsKeepLongHistories(t *testing.T) {
	m := newModel(context.Background(), demo.New(), Look{})
	h := &history{loaded: true}
	n := maxWraps + 500
	for i := range n {
		h.msgs = append(h.msgs, core.Message{ID: i + 1, From: "A", Text: fmt.Sprint("message ", i)})
	}
	for range 3 {
		m.messageLines(h, 80)
		if len(m.wraps) != n {
			t.Fatalf("%d texts remembered, want all %d", len(m.wraps), n)
		}
	}
	for w := 81; w < 100; w++ {
		m.messageLines(h, w)
		if len(m.wraps) > 3*n {
			t.Fatalf("%d texts remembered for %d messages", len(m.wraps), n)
		}
	}
}
