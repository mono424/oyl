package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// With -events, stdout carries one JSON object per line for Oyl (stderr keeps the human log):
//
//	{"type":"log","message":"..."}            every log line, without its time stamp
//	{"type":"note","message":"..."}           milestones for the chat transcript (markdown)
//	{"type":"progress",...}                   where the run stands (see progressEvent)
//	{"type":"file_changed","path":"/abs"}     a file of the paper was written
//	{"type":"done","success":true,"summary":"markdown"}
//	{"type":"failed","message":"..."}
//
// Exactly one done or failed ends the stream, unless the process is killed.

// paperPhases are the phases a run goes through, in order.
var paperPhases = []string{"Prepare", "Write", "Review", "Compare", "Skeptic", "Referee", "Repair", "Finish"}

type emitter struct {
	mu       sync.Mutex
	w        io.Writer
	terminal bool
}

// events is nil without -events, and every method then does nothing.
var events *emitter

func (e *emitter) emit(v any) {
	if e == nil {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.terminal {
		return
	}
	_, _ = e.w.Write(append(b, '\n'))
}

// end writes the terminal event, once.
func (e *emitter) end(v any) {
	if e == nil {
		return
	}
	e.mu.Lock()
	if e.terminal {
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()
	e.emit(v)
	e.mu.Lock()
	e.terminal = true
	e.mu.Unlock()
}

type textEvent struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

type fileEvent struct {
	Type string `json:"type"`
	Path string `json:"path"`
}

type doneEvent struct {
	Type    string `json:"type"`
	Success bool   `json:"success"`
	Summary string `json:"summary"`
}

type progressEvent struct {
	Type     string      `json:"type"`
	Phase    string      `json:"phase"`
	Phases   []string    `json:"phases"`
	Step     *int        `json:"step"`
	Total    *int        `json:"total"`
	Fraction *float64    `json:"fraction"`
	Metrics  [][2]string `json:"metrics"`
	StateDir string      `json:"state_dir"`
}

func (e *emitter) log(msg string)  { e.emit(textEvent{"log", msg}) }
func (e *emitter) note(msg string) { e.emit(textEvent{"note", msg}) }
func (e *emitter) fileChanged(path string) {
	e.emit(fileEvent{"file_changed", path})
}
func (e *emitter) done(success bool, summary string) {
	e.end(doneEvent{"done", success, summary})
}
func (e *emitter) failed(msg string) { e.end(textEvent{"failed", msg}) }

// runState is what the progress events report.
type runState struct {
	mu        sync.Mutex
	started   time.Time
	phase     string
	iteration int // the iteration running now, 0 before the first
	finished  int // iterations finished in this run
	wins      int // versions adopted and repairs that stood
	upheld    int // objections upheld in this run
	bestScore float64
	waiting   string   // non-empty while paused for a provider usage limit
	notes     []string // lines of the iteration running now, for its note
}

// setWaiting updates the limit-wait status shown in progress metrics.
func (r *Run) setWaiting(msg string) {
	r.state.mu.Lock()
	changed := r.state.waiting != msg
	r.state.waiting = msg
	r.state.mu.Unlock()
	if changed {
		r.progress()
	}
}

// note sends a milestone to the transcript.
func (r *Run) note(format string, args ...any) {
	events.note(fmt.Sprintf(format, args...))
}

// phase moves the run to one of paperPhases and reports it.
func (r *Run) phase(name string) {
	r.state.mu.Lock()
	r.state.phase = name
	r.state.mu.Unlock()
	r.progress()
}

// progress reports where the run stands.
func (r *Run) progress() {
	if events == nil {
		return
	}
	s := &r.state
	s.mu.Lock()
	defer s.mu.Unlock()
	ev := progressEvent{Type: "progress", Phase: s.phase, Phases: paperPhases, StateDir: r.out}
	if ev.Phase == "" {
		ev.Phase = paperPhases[0]
	}
	if s.iteration > 0 {
		step := s.iteration
		ev.Step = &step
	}
	if r.cfg.maxIterations > 0 {
		total := r.cfg.maxIterations
		ev.Total = &total
	}
	var fraction float64
	switch {
	case ev.Phase == "Finish":
		fraction = 1
	case r.cfg.duration > 0 && !s.started.IsZero():
		fraction = float64(time.Since(s.started)) / float64(r.cfg.duration)
		if r.cfg.maxIterations > 0 {
			fraction = max(fraction, float64(s.finished)/float64(r.cfg.maxIterations))
		}
	case r.cfg.maxIterations > 0:
		fraction = float64(s.finished) / float64(r.cfg.maxIterations)
	}
	fraction = clamp(fraction, 0, 1)
	ev.Fraction = &fraction
	best := "-"
	if s.bestScore > 0 {
		best = fmt.Sprintf("%.1f/10", s.bestScore)
	}
	ev.Metrics = [][2]string{{"best", best}, {"iterations", fmt.Sprint(s.finished)}, {"wins", fmt.Sprint(s.wins)}, {"upheld", fmt.Sprint(s.upheld)}}
	if r.cfg.duration > 0 && !s.started.IsZero() {
		left := r.cfg.duration - time.Since(s.started)
		if left < 0 {
			left = 0
		}
		ev.Metrics = append(ev.Metrics, [2]string{"left", shortDuration(left)})
	}
	if s.waiting != "" {
		ev.Metrics = append(ev.Metrics, [2]string{"waiting", s.waiting})
	}
	events.emit(ev)
}

// shortDuration is 1h12m, 45m or 30s.
func shortDuration(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d >= time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	case d >= time.Minute:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

// iterationLine adds a line to the note of the iteration running now.
func (r *Run) iterationLine(format string, args ...any) {
	r.state.mu.Lock()
	r.state.notes = append(r.state.notes, fmt.Sprintf(format, args...))
	r.state.mu.Unlock()
}

// iterationNote sends the note of a finished iteration.
func (r *Run) iterationNote(rec iterationRecord) {
	r.state.mu.Lock()
	lines := r.state.notes
	r.state.notes = nil
	r.state.finished++
	r.state.upheld += rec.Fixed
	best := "-"
	if r.state.bestScore > 0 {
		best = fmt.Sprintf("%.1f/10", r.state.bestScore)
	}
	r.state.mu.Unlock()
	var b strings.Builder
	fmt.Fprintf(&b, "**Iteration %d**", rec.N)
	if rec.Skeptic != "" {
		fmt.Fprintf(&b, " (skeptic %s: %s)", rec.Skeptic, rec.Lens)
	}
	b.WriteString("\n")
	for _, l := range lines {
		b.WriteString("- " + l + "\n")
	}
	fmt.Fprintf(&b, "- Best so far: %s, %d words.", best, rec.Words)
	r.note("%s", b.String())
	r.progress()
}
