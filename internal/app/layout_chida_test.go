package app

import (
	"testing"

	ui "github.com/metaspartan/gotui/v5"
)

func TestChidaMonthly(t *testing.T) {
	const d = 86400
	now := ssdSnap{100 * d, 1000}
	cases := []struct {
		name   string
		hist   []ssdSnap
		units  float64
		approx bool
		ok     bool
	}{
		{"vuoto", nil, 0, false, false},
		{"meno di un giorno", []ssdSnap{{100*d - 3600, 900}}, 0, false, false},
		{"esatto 30 giorni", []ssdSnap{{60 * d, 100}, {70 * d, 400}, {85 * d, 700}}, 600, false, true},
		{"buco: 60 giorni", []ssdSnap{{40 * d, 400}}, 300, true, true},
		{"solo 10 giorni", []ssdSnap{{90 * d, 900}}, 300, true, true},
	}
	for _, c := range cases {
		u, a, ok := chidaMonthly(c.hist, now)
		if u != c.units || a != c.approx || ok != c.ok {
			t.Errorf("%s: got %v %v %v, want %v %v %v", c.name, u, a, ok, c.units, c.approx, c.ok)
		}
	}
}

func TestChidaOrangeParses(t *testing.T) {
	cells := ui.ParseStyles("[x](fg:"+chidaOrange+")", ui.NewStyle(ui.ColorWhite))
	if len(cells) != 1 || cells[0].Style.Fg == ui.ColorWhite {
		t.Fatalf("arancione non riconosciuto: %+v", cells)
	}
}
