package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/egoist/mygo"

	"mygo-music/internal/lyrics"
	"mygo-music/internal/music"
	"mygo-music/internal/speech"
)

// An episode's captions are written down on the device, as it plays:
// from where the listener is, ahead of them, and kept on disk, so that
// what was written down once is there the next time. A seek past what is
// written down starts over from there, leaving what was for later.

// These find, download and run the model; tests replace them.
var (
	captionsAvailable      = speech.Available
	trackCaptionsAvailable = speech.WhisperAvailable
	modelInstalled         = speech.Installed
	downloadModel          = speech.Download
	newTranscriber         = func(dir string) (transcriber, error) { return speech.NewRecognizer(dir) }
)

// A transcriber writes down what an episode says (speech.Recognizer).
type transcriber interface {
	Transcribe(ctx context.Context, src speech.Source, from, until time.Duration, said func(speech.Segment), heard func(time.Duration)) error
	Close()
}

// The model loaded, held while an episode is written down, and the lock
// that one transcription at a time holds it under: a new one waits for
// the one it replaces to stop.
var recognizer struct {
	sync.Mutex
	t        transcriber
	model    speech.Model
	backend  string
	language string
}

// captionLead is how far ahead of the listener the transcription may be
// for a seek to wait for it, rather than start another from there.
const captionLead = 30 * time.Second

// captionState is what the app has of captions: the model, and the
// episode playing's transcript.
type captionState struct {
	model, whisperModel modelState
	requested           *music.Track

	program      string      // the episode the transcript is of, "" for none
	tr           *transcript // nil while it loads
	lines        []lyrics.Line
	display      captionDisplay
	whisperUsed  string
	whisperError bool
	work         *captionWork  // the transcription running, or nil
	failed       string        // the episode the transcription failed for
	saved        time.Duration // how far the transcript on disk is written down
}

// modelState is the model's: whether it is installed, or downloading.
type modelState struct {
	checked, installed bool
	downloading        bool
	deleting           bool
	done, total        int64
	err                string
	cancel             context.CancelFunc
}

// A transcript is what is written down of an episode, and which stretches
// of it all is written down for.
type transcript struct {
	Model    string           `json:"model"`
	Segments []speech.Segment `json:"segments"`
	Spans    []span           `json:"spans"`
}

// A span is a stretch of an episode, from its first to its second.
type span [2]time.Duration

// captionWork is a transcription running from from up to until, 0 for the
// episode's end, written down as far as at.
type captionWork struct {
	program        string
	from, until    time.Duration
	at             time.Duration
	runningBackend string
	cancel         context.CancelFunc
}

// modelDir is where the model and the libraries that run it download to.
func modelDir() (string, error) {
	dir, err := mygo.App.Path(mygo.PathUserData)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "models"), nil
}

func transcriptPath(program string) (string, error) {
	dir, err := mygo.App.Path(mygo.PathCache)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "transcripts", fmt.Sprintf("%x.json", sha256.Sum256([]byte(program)))), nil
}

// captionKey names an episode for its transcript: "" for a track that's no
// episode, or none. IDs mean nothing outside their source.
func captionKey(tr *music.Track) string {
	if tr == nil || tr.ShowID == "" {
		return ""
	}
	return tr.Source + "\x00" + tr.ID
}

func (a *app) captionProgram(tr *music.Track) string {
	if a.trackCaptionsRequested(tr) {
		return speech.WhisperModelName + "\x00track\x00" + tr.Source + "\x00" + tr.ID
	}
	key := captionKey(tr)
	if key != "" && a.captionModel() == speech.WhisperModelName && a.whisperLanguage() == "en" {
		return speech.WhisperModelName + "\x00en\x00" + key
	}
	if key != "" && a.captionModel() != speech.ModelName {
		return string(a.captionModel()) + "\x00" + key
	}
	return key
}

func (a *app) trackCaptionsRequested(tr *music.Track) bool {
	return tr != nil && a.captions.requested == tr
}

func (a *app) requestTrackCaptions(tr *music.Track) {
	if tr != a.pl.Current() || !a.canMakeTrackCaptions(tr) {
		return
	}
	a.captions.requested = tr
	a.captions.failed = ""
	a.syncCaptions()
}

func (a *app) canMakeTrackCaptions(tr *music.Track) bool {
	lines, loaded := a.pl.Lyrics()
	return tr != nil && tr.ShowID == "" && loaded && len(lines) == 0 &&
		a.pl.PlainLyrics() == "" && trackCaptionsAvailable()
}

func (a *app) transcriptModel() speech.Model {
	if a.trackCaptionsRequested(a.pl.Current()) {
		return speech.WhisperModelName
	}
	return a.captionModel()
}

func (a *app) whisperLanguage() string {
	if translationAvailable() && a.settings.TranslateCaptions {
		return "en"
	}
	return "zh"
}

// captionsShown reports whether the app can make captions on this
// platform. The listener may still have to download the model.
func (a *app) captionsShown() bool { return captionsAvailable() }

func (a *app) captionModel() speech.Model {
	return speech.SelectModel(a.settings.CaptionModel)
}

func (a *app) selectCaptionModel(model speech.Model) {
	current := a.captionModel()
	state := a.modelState(current)
	if current == model || state.downloading || state.deleting {
		return
	}
	cs := &a.captions
	if !a.trackCaptionsRequested(a.pl.Current()) {
		a.stopCaptions()
		a.saveTranscript()
		cs.program, cs.failed, cs.tr, cs.lines, cs.saved = "", "", nil, nil, 0
		cs.display = captionDisplay{}
		cs.whisperUsed, cs.whisperError = "", false
	}
	cs.model = modelState{}
	a.settings.CaptionModel = string(model)
	a.changed()
	a.syncCaptions()
}

// modelState shares Whisper's installation state between tracks and Podcasts.
func (a *app) modelState(model speech.Model) *modelState {
	if model == speech.WhisperModelName {
		return &a.captions.whisperModel
	}
	return &a.captions.model
}

// modelReady reports whether the model is installed, looking once.
func (a *app) modelReady(model speech.Model) bool {
	m := a.modelState(model)
	if !m.checked {
		m.checked = true
		if dir, err := modelDir(); err == nil {
			if model != speech.ModelName {
				m.installed = model.Installed(dir)
			} else {
				m.installed = modelInstalled(dir)
			}
		}
	}
	return m.installed
}

// captionsOn reports whether episodes are written down as they play.
func (a *app) captionsOn() bool {
	return a.settings.Captions && a.captionsShown() && a.modelReady(a.captionModel())
}

// startModelDownload downloads the model, its progress shown as it goes.
func (a *app) startModelDownload(model speech.Model, enablePodcast bool) {
	m := a.modelState(model)
	if m.downloading || m.deleting || a.modelReady(model) {
		return
	}
	dir, err := modelDir()
	if err != nil {
		m.err = T("Couldn't save the model")
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.downloading, m.err, m.cancel = true, "", cancel
	download := downloadModel
	if model != speech.ModelName {
		download = model.Download
	}
	m.done, m.total = 0, model.Size()
	go func() {
		// Shown in steps of a megabyte: the download reads far smaller
		// pieces.
		var shown int64
		err := download(ctx, dir, func(done, total int64) {
			if done-shown < 1<<20 && done < total {
				return
			}
			shown = done
			a.post(func() {
				m.done, m.total = done, total
				if a.settingsWin != nil {
					a.settingsWin.Invalidate()
				}
			})
		})
		a.post(func() {
			if a.settingsWin != nil {
				a.settingsWin.Invalidate()
			}
			m.downloading, m.cancel = false, nil
			switch {
			case err == nil:
				m.installed, m.checked = true, true
				if enablePodcast {
					a.settings.Captions = true
					a.settings.save()
				}
				a.syncCaptions()
			case ctx.Err() != nil:
			default:
				m.err = T("The download failed. Check your network and try again.")
			}
		})
	}()
}

// cancelModelDownload stops the download, keeping what came in for the
// next.
func (a *app) cancelModelDownload(model speech.Model) {
	if m := a.modelState(model); m.cancel != nil {
		m.cancel()
	}
}

// deleteModel stops the transcription, lets the model go and removes it.
func (a *app) deleteModel() {
	model := a.captionModel()
	m := a.modelState(model)
	if !m.installed {
		return
	}
	a.stopCaptions()
	dir, err := modelDir()
	if err != nil {
		return
	}
	m.installed, m.deleting = false, true
	go func() {
		recognizer.Lock()
		if recognizer.t != nil {
			recognizer.t.Close()
			recognizer.t = nil
		}
		err := model.Remove(dir)
		recognizer.Unlock()
		a.post(func() {
			m.deleting, m.checked = false, false
			if err != nil {
				m.err = T("Couldn't save the model")
			}
			if a.settingsWin != nil {
				a.settingsWin.Invalidate()
			}
		})
	}()
}

// syncCaptions keeps the episode playing written down ahead of the
// listener: it loads its transcript, and starts a transcription from the
// first of what is not written down from where they are, unless one
// running gets there soon. It runs whenever the player changes.
func (a *app) syncCaptions() {
	cs := &a.captions
	tr := a.pl.Current()
	manual := a.trackCaptionsRequested(tr)
	if !manual {
		cs.requested = nil
	}
	program := a.captionProgram(tr)
	if program != cs.program {
		a.resetCaptionTranslation()
		a.pauseCaptions()
		a.saveTranscript()
		cs.program, cs.failed, cs.tr, cs.lines, cs.saved = program, "", nil, nil, 0
		cs.whisperUsed, cs.whisperError = "", false
		if program != "" && (manual || a.captionsShown()) {
			a.loadTranscript(program)
		}
	}
	enabled := false
	if program != "" {
		if manual {
			enabled = a.modelReady(speech.WhisperModelName)
		} else {
			enabled = a.captionsOn()
		}
	}
	if !enabled || cs.failed == program {
		a.stopCaptions()
		return
	}
	if cs.tr == nil || !a.pl.Ready() {
		// The model stays for once the episode or its transcript loads.
		a.pauseCaptions()
		return
	}
	pos := a.pl.Position()
	if manual {
		pos = 0
	}
	from, until, ok := captionStart(cs.tr.Spans, pos, a.pl.Duration())
	if w := cs.work; w != nil {
		if ok && w.from <= from && from <= w.at+captionLead {
			return
		}
		w.cancel()
		cs.work = nil
	}
	if !ok {
		releaseRecognizer()
		return
	}
	if err := a.transcribe(program, from, until); err != nil && manual {
		cs.failed, cs.whisperError = program, true
	}
}

// stopCaptions stops the transcription, if one runs, and lets the model
// go once it has.
func (a *app) stopCaptions() {
	a.pauseCaptions()
	releaseRecognizer()
}

// pauseCaptions stops the transcription, if one runs, keeping the model.
func (a *app) pauseCaptions() {
	if w := a.captions.work; w != nil {
		w.cancel()
		a.captions.work = nil
	}
}

// releaseRecognizer lets the model go, once no transcription holds it.
func releaseRecognizer() {
	go func() {
		recognizer.Lock()
		defer recognizer.Unlock()
		if recognizer.t != nil {
			recognizer.t.Close()
			recognizer.t = nil
		}
	}()
}

// transcribe writes down the episode playing from from up to until, on a
// goroutine.
func (a *app) transcribe(program string, from, until time.Duration) error {
	manual := a.trackCaptionsRequested(a.pl.Current())
	src, err := a.pl.OpenAudio()
	if err != nil {
		return err
	}
	if err := src.SetPosition(int64(from.Seconds() * float64(src.SampleRate()))); err != nil {
		src.Close()
		return err
	}
	dir, err := modelDir()
	if err != nil {
		src.Close()
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	model := a.transcriptModel()
	backend := a.settings.WhisperBackend
	language := a.whisperLanguage()
	if manual {
		language = "auto"
	}
	w := &captionWork{program: program, from: from, until: until, at: from, cancel: cancel}
	a.captions.work = w
	if model == speech.WhisperModelName {
		a.captions.whisperError = false
	}
	go func() {
		defer src.Close()
		recognizer.Lock()
		defer recognizer.Unlock()
		if ctx.Err() != nil {
			return
		}
		var err error
		if recognizer.t != nil && (recognizer.model != model || recognizer.backend != backend || recognizer.language != language) {
			recognizer.t.Close()
			recognizer.t = nil
		}
		if recognizer.t == nil {
			if model == speech.WhisperModelName {
				var t *speech.Whisper
				t, err = speech.NewWhisperWithLanguage(dir, backend, language)
				if err == nil {
					recognizer.t = t
				}
			} else if model == speech.LargeModelName {
				var t *speech.Recognizer
				t, err = model.NewRecognizer(dir)
				if err == nil {
					recognizer.t = t
				}
			} else {
				recognizer.t, err = newTranscriber(dir)
			}
			recognizer.model, recognizer.backend = model, backend
			recognizer.language = language
		}
		if err == nil {
			if whisper, ok := recognizer.t.(*speech.Whisper); ok {
				whisper.OnChunkStart = func(backend string) {
					a.post(func() {
						if a.captions.work == w {
							w.runningBackend = backend
						}
					})
				}
				defer func() { whisper.OnChunkStart = nil }()
			}
			err = recognizer.t.Transcribe(ctx, src, from, until,
				func(s speech.Segment) { a.post(func() { a.captionSaid(w, s) }) },
				func(at time.Duration) {
					used := ""
					if whisper, ok := recognizer.t.(*speech.Whisper); ok {
						used = whisper.Backend()
					}
					a.post(func() {
						if a.captions.work == w && used != "" {
							w.runningBackend = ""
							a.captions.whisperUsed, a.captions.whisperError = used, false
						}
						a.captionHeard(w, at)
					})
				})
		}
		a.post(func() {
			if a.captions.work == w && model == speech.WhisperModelName && err != nil && ctx.Err() == nil {
				a.captions.whisperUsed, a.captions.whisperError = "", true
			}
			a.captionDone(w, err, ctx.Err() != nil)
		})
	}()
	return nil
}

// captionSaid adds a segment written down to the transcript of its
// episode, unless the transcript has it: a transcription started again
// from where one stopped writes down again what that one did last.
func (a *app) captionSaid(w *captionWork, s speech.Segment) {
	cs := &a.captions
	if w != cs.work || w.program != cs.program || cs.tr == nil {
		return
	}
	cs.tr.Segments = addSegment(cs.tr.Segments, s)
	cs.lines = speech.Lines(cs.tr.Segments)
}

// captionHeard marks the episode written down from where w started to at.
func (a *app) captionHeard(w *captionWork, at time.Duration) {
	cs := &a.captions
	if w != cs.work || w.program != cs.program || cs.tr == nil {
		return
	}
	w.at = max(w.at, at)
	cs.tr.Spans = addSpan(cs.tr.Spans, span{w.from, at})
	// Kept a minute at a time, should the app not quit as it should.
	if at > cs.saved+time.Minute || at < cs.saved {
		cs.saved = at
		a.saveTranscript()
	}
}

// captionDone ends w: all it was to write down is, unless it was stopped
// or failed. Then the next of what is not written down follows.
func (a *app) captionDone(w *captionWork, err error, stopped bool) {
	cs := &a.captions
	if cs.work != w {
		return
	}
	cs.work = nil
	if w.program != cs.program || cs.tr == nil || stopped {
		return
	}
	if err != nil {
		cs.failed = w.program
		a.saveTranscript()
		return
	}
	to := w.until
	if to == 0 {
		to = max(w.at, a.pl.Duration())
	}
	cs.tr.Spans = addSpan(cs.tr.Spans, span{w.from, to})
	a.saveTranscript()
	a.syncCaptions()
}

// captionsWritten reports whether all of the episode playing is written
// down.
func (a *app) captionsWritten() bool {
	cs := &a.captions
	if cs.tr == nil {
		return false
	}
	_, _, ok := captionStart(cs.tr.Spans, 0, a.pl.Duration())
	return !ok
}

// captionsWriting reports whether what is at pos is being written down
// and not yet there.
func (a *app) captionsWriting(pos time.Duration) bool {
	cs := &a.captions
	if cs.tr == nil {
		return a.captionsOn() && cs.program != ""
	}
	if _, ok := covered(cs.tr.Spans, pos); ok {
		return false
	}
	return cs.work != nil
}

// loadTranscript reads the transcript of an episode on a goroutine, or
// starts one with nothing in it.
func (a *app) loadTranscript(program string) {
	model := string(a.transcriptModel())
	path, err := transcriptPath(program)
	if err != nil {
		a.captions.tr = &transcript{Model: model}
		return
	}
	go func() {
		tr := &transcript{}
		if b, err := os.ReadFile(path); err != nil || json.Unmarshal(b, tr) != nil || tr.Model != model {
			tr = &transcript{Model: model}
		}
		a.post(func() {
			cs := &a.captions
			if cs.program == program && cs.tr == nil {
				cs.tr = tr
				cs.lines = speech.Lines(tr.Segments)
				a.syncCaptions()
			}
		})
	}()
}

// saveTranscript keeps the transcript of the episode on disk, on a
// goroutine.
func (a *app) saveTranscript() {
	if write := a.transcriptWrite(); write != nil {
		go write()
	}
}

// transcriptWrite returns what writes the transcript of the episode as
// it is now, or nil with nothing to write.
func (a *app) transcriptWrite() func() {
	cs := &a.captions
	if cs.program == "" || cs.tr == nil || len(cs.tr.Spans) == 0 {
		return nil
	}
	path, err := transcriptPath(cs.program)
	if err != nil {
		return nil
	}
	b, err := json.Marshal(cs.tr)
	if err != nil {
		return nil
	}
	return func() {
		if os.MkdirAll(filepath.Dir(path), 0o755) == nil {
			tmp := path + ".tmp"
			if os.WriteFile(tmp, b, 0o644) == nil {
				os.Rename(tmp, path)
			}
		}
	}
}

// captionStart returns where to write down from for a listener at pos of
// an episode length long, of which spans are written down: pos, or the
// end of the span it is in, or once all from there on is written down,
// the first of what is not before it; and up to where: the start of the
// next span, or 0 for the end. It reports false once all of it is
// written down.
func captionStart(spans []span, pos, length time.Duration) (from, until time.Duration, ok bool) {
	if from, until, ok = captionAfter(spans, pos, length); ok || pos == 0 {
		return from, until, ok
	}
	return captionAfter(spans, 0, length)
}

// captionAfter is captionStart for what is from pos on alone.
func captionAfter(spans []span, pos, length time.Duration) (from, until time.Duration, ok bool) {
	from = pos
	if end, in := covered(spans, pos); in {
		from = end
	}
	if length > 0 && from >= length-time.Second {
		return 0, 0, false
	}
	for _, s := range spans {
		if s[0] > from {
			return from, s[0], true
		}
	}
	return from, 0, true
}

// covered returns the end of the span holding t, if one does.
func covered(spans []span, t time.Duration) (time.Duration, bool) {
	for _, s := range spans {
		if s[0] <= t && t < s[1] {
			return s[1], true
		}
	}
	return 0, false
}

// addSpan adds s to spans, sorted, merging those it meets.
func addSpan(spans []span, s span) []span {
	if s[1] <= s[0] {
		return spans
	}
	out := make([]span, 0, len(spans)+1)
	for _, o := range spans {
		if o[1] < s[0] || o[0] > s[1] {
			out = append(out, o)
			continue
		}
		s = span{min(s[0], o[0]), max(s[1], o[1])}
	}
	out = append(out, s)
	slices.SortFunc(out, func(x, y span) int { return int(x[0] - y[0]) })
	return out
}

// addSegment adds s to segs, sorted, unless it is mostly over one there.
func addSegment(segs []speech.Segment, s speech.Segment) []speech.Segment {
	i, _ := slices.BinarySearchFunc(segs, s.Start, func(x speech.Segment, t time.Duration) int { return int(x.Start - t) })
	for _, o := range segs[max(i-1, 0):min(i+1, len(segs))] {
		if overlap := min(o.End, s.End) - max(o.Start, s.Start); overlap > (s.End-s.Start)/2 {
			return segs
		}
	}
	return slices.Insert(segs, i, s)
}
