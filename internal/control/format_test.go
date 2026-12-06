package control

import (
	"strings"
	"testing"
	"time"
)

// Each watched folder the daemon isn't summarizing gets its own line, which
// starts as the single pause line did before watched folders had their own
// keys.
func TestFormatPauseLines(t *testing.T) {
	useLocal(t, time.UTC)
	s := Snapshot{
		Started:   started,
		LastCrawl: started,
		Pauses: []Pause{
			{Folder: "/s/a", Until: started.Add(45 * time.Minute), Reason: "overloaded"},
			{Folder: "/s/b", Reason: "no API key loaded from keys.toml"},
		},
	}

	got := Format(s, "0.7.3")

	want := "Summarizing paused until 2026-11-15 09:45:00+00:00: /s/a: overloaded\n" +
		"Not summarizing: /s/b: no API key loaded from keys.toml\n"
	if !strings.Contains(got, "Last crawled: 2026-11-15 09:00:00+00:00\n"+want+"\n") {
		t.Errorf("Format =\n%s\nwant the lines\n%s", got, want)
	}
}
