package player

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"mygo-music/internal/music"
)

// refusing answers every track as the same song, of which the server gives the
// first block, and refuses the rest until healed, as YouTube does some visits.
type refusing struct {
	nothing
	url  string
	size int64
}

func (s refusing) Stream(string, string) (*music.Stream, error) {
	return &music.Stream{URL: s.url, Type: "wav", Size: s.size, ByteRanges: true}, nil
}

// A song whose bytes stop coming in stays where it stopped, saying why, and
// plays on from there when asked again. Seeking past what the server gave, or
// playing up to it, used to count as the song's end and play the next one.
func TestCutShortStays(t *testing.T) {
	const rate = 44100
	song := wavFile(1, 2, 16, rate, make([]byte, 3*rangeBlockSize))
	at := func(b int) time.Duration { return time.Duration(b) * time.Second / (4 * rate) }
	for name, to := range map[string]time.Duration{
		"seeking past it":  at(2 * rangeBlockSize),
		"playing up to it": at(rangeBlockSize) - 300*time.Millisecond,
	} {
		t.Run(name, func(t *testing.T) {
			var healed atomic.Bool
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var start, end int
				if n, _ := fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &start, &end); n != 2 || start > 0 && !healed.Load() {
					http.Error(w, "refused", http.StatusForbidden)
					return
				}
				sendRange(w, song, start, end)
			}))
			defer srv.Close()
			ch := make(chan func(), 64)
			p := New(func(fn func()) { ch <- fn })
			p.SetVolume(0)
			p.Source = func(string) music.Source { return refusing{url: srv.URL, size: int64(len(song))} }
			defer p.stop()
			length := at(3 * rangeBlockSize).Milliseconds()
			p.PlayQueue([]music.Track{{ID: "a", Source: "s", Duration: length}, {ID: "b", Source: "s", Duration: length}}, 0)
			settle(t, ch, p)
			run := func(what string, cond func() bool) {
				eventually(t, what, func() bool {
					select {
					case fn := <-ch:
						fn()
					default:
					}
					return cond()
				})
			}

			p.Seek(to)
			run("went on as if nothing happened", func() bool { return p.Current().ID != "a" || !p.Playing() })
			if p.Current().ID != "a" || p.Err() == "" {
				t.Fatalf("on %s, err %q", p.Current().ID, p.Err())
			}
			stopped := p.Position()
			if stopped < to-100*time.Millisecond || stopped > to+time.Second {
				t.Fatalf("stopped at %v, not about %v", stopped, to)
			}

			healed.Store(true)
			p.TogglePlay()
			run("didn't play on", func() bool { return p.Ready() && p.Position() > stopped })
			if p.Current().ID != "a" || p.Err() != "" {
				t.Fatalf("again: on %s, err %q", p.Current().ID, p.Err())
			}
		})
	}
}
