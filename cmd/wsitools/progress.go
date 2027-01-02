package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/vbauerster/mpb/v8"
	"github.com/vbauerster/mpb/v8/decor"

	"github.com/wsilabs/wsitools/internal/tiff/cogwsiwriter"
)

// flagProgress is the global --progress mode: auto|bar|json|none.
var flagProgress string

// progressMode is the resolved --progress mode.
type progressMode int

const (
	progressNone progressMode = iota
	progressBarMode
	progressJSON
)

// resolveProgressMode turns --progress (and --quiet, and whether stderr is a
// terminal) into the mode in force:
//   - auto (the default): the bar on a terminal, nothing otherwise, and
//     nothing under --quiet (the behavior before --progress existed);
//   - bar: the bar even when stderr isn't a terminal, unless --quiet;
//   - json: NDJSON progress events on stderr; an explicit --progress json
//     wins over --quiet, which still silences the info lines;
//   - none: nothing.
func resolveProgressMode(flag string, quiet, tty bool) (progressMode, error) {
	switch flag {
	case "", "auto":
		if !quiet && tty {
			return progressBarMode, nil
		}
		return progressNone, nil
	case "bar":
		if quiet {
			return progressNone, nil
		}
		return progressBarMode, nil
	case "json":
		return progressJSON, nil
	case "none":
		return progressNone, nil
	}
	return progressNone, fmt.Errorf("invalid --progress %q: want auto|bar|json|none", flag)
}

// currentProgressMode is the mode for this run; setupProgress sets it.
var currentProgressMode progressMode

// setupProgress validates --progress and records the mode. Called from the
// root PersistentPreRunE.
func setupProgress() error {
	m, err := resolveProgressMode(flagProgress, flagQuiet, isTerminal(os.Stderr))
	if err != nil {
		return err
	}
	currentProgressMode = m
	return nil
}

// progressEnabled reports whether an interactive progress bar should be drawn.
func progressEnabled() bool {
	return currentProgressMode == progressBarMode
}

// isTerminal reports whether f is a character device (a terminal). Stdlib-only
// heuristic — avoids pulling in a TTY dependency.
func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// ---- NDJSON progress events (--progress json) ----
//
// The format is a contract with front ends and scripts; see
// docs/progress-events.md. Every event is one JSON object on one line of
// stderr, written with a single Write, with "event" as its first key. slog
// records (--log-format json) never carry a top-level "event" key
// (TestNoSlogEventKey), so a reader can tell the two apart.

// progressEventSchema is the version of the event format, sent in the start
// event. It changes only when a field is removed or its meaning changes;
// adding events or fields doesn't change it.
const progressEventSchema = 1

// progressThrottle is the minimum interval between progress events of one
// phase (so at most ~10 per second); the event that completes a phase is
// always sent.
const progressThrottle = 100 * time.Millisecond

// eventOut is where events go (stderr; tests swap it).
var (
	eventMu  sync.Mutex
	eventOut io.Writer = os.Stderr
)

type startEvent struct {
	Event   string `json:"event"`
	Schema  int    `json:"schema"`
	Command string `json:"command"`
	Input   string `json:"input,omitempty"`
	Output  string `json:"output,omitempty"`
}

type phaseEvent struct {
	Event string `json:"event"`
	Label string `json:"label"`
	Total int64  `json:"total"`
	Unit  string `json:"unit,omitempty"`
}

type progressEvent struct {
	Event string `json:"event"`
	Label string `json:"label"`
	Done  int64  `json:"done"`
	Total int64  `json:"total"`
}

type doneEvent struct {
	Event     string `json:"event"`
	Output    string `json:"output,omitempty"`
	Bytes     int64  `json:"bytes,omitempty"`
	ElapsedMS int64  `json:"elapsed_ms"`
}

// emitEvent writes one event line when --progress json is on.
func emitEvent(v any) {
	if currentProgressMode != progressJSON {
		return
	}
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	b = append(b, '\n')
	eventMu.Lock()
	_, _ = eventOut.Write(b)
	eventMu.Unlock()
}

// emitStart sends the start event for the command being run.
func emitStart(command, input, output string) {
	emitEvent(startEvent{Event: "start", Schema: progressEventSchema, Command: command, Input: input, Output: output})
}

// emitDone sends the done event after a command succeeded: the output path,
// its size (a directory's is the sum of its files), and the elapsed time.
func emitDone(output string, elapsed time.Duration) {
	if currentProgressMode != progressJSON {
		return
	}
	emitEvent(doneEvent{Event: "done", Output: output, Bytes: pathSize(output), ElapsedMS: elapsed.Milliseconds()})
}

// pathSize is the size of a file, or the total size of the files under a
// directory; 0 when path is empty or missing.
func pathSize(path string) int64 {
	if path == "" {
		return 0
	}
	st, err := os.Stat(path)
	if err != nil {
		return 0
	}
	if !st.IsDir() {
		return st.Size()
	}
	var n int64
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, ierr := d.Info(); ierr == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

// startPhase announces a stretch of work that isn't counted in tiles (a
// final assembly, a full-resolution decode): a phase event with total 0,
// which a front end shows as busy with no known length. The next phase or
// the done event ends it.
func startPhase(label string) {
	emitEvent(phaseEvent{Event: "phase", Label: label, Total: 0})
}

// progressBar tracks tiles/frames written by one phase of a command: an mpb
// bar on a terminal, NDJSON events under --progress json, or nothing. Every
// method is a no-op when progress is off, so call sites never nil-check. Use
// it for every write path so all of them report progress the same way.
type progressBar struct {
	p   *mpb.Progress
	bar *mpb.Bar

	// --progress json
	json     bool
	mu       sync.Mutex
	label    string
	total    int64
	done     int64
	lastEmit time.Time
}

// newTileProgress starts a phase of `total` tiles/frames. label is the verb
// ("encoding", "copying", …). Returns a no-op bar when progress is off or
// total <= 0.
func newTileProgress(label string, total int64) *progressBar {
	return newUnitProgress(label, total, "tiles")
}

// newRowProgress starts a phase of `total` image rows: region's reading
// and encoding (wsitools#282).
func newRowProgress(label string, total int64) *progressBar {
	return newUnitProgress(label, total, "rows")
}

// newUnitProgress starts a phase of `total` units ("tiles", "rows").
func newUnitProgress(label string, total int64, unit string) *progressBar {
	if currentProgressMode == progressJSON {
		return newProgressJSON(label, total, unit)
	}
	return newProgressTo(os.Stderr, progressEnabled(), label, total, unit)
}

// newProgressJSON starts a phase that reports as events.
func newProgressJSON(label string, total int64, unit string) *progressBar {
	if total <= 0 {
		return &progressBar{}
	}
	emitEvent(phaseEvent{Event: "phase", Label: label, Total: total, Unit: unit})
	return &progressBar{json: true, label: label, total: total}
}

// newTileProgressTo is the testable core of the bar: it draws to out and is
// gated on the explicit `enabled` flag (so tests can force rendering to a
// buffer without a real terminal).
func newTileProgressTo(out io.Writer, enabled bool, label string, total int64) *progressBar {
	return newProgressTo(out, enabled, label, total, "tiles")
}

// newProgressTo is newTileProgressTo in any unit.
func newProgressTo(out io.Writer, enabled bool, label string, total int64, unit string) *progressBar {
	if !enabled || total <= 0 {
		return &progressBar{}
	}
	p := mpb.New(mpb.WithOutput(out))
	bar := p.AddBar(total,
		mpb.PrependDecorators(decor.Name(label+" "), decor.Percentage(decor.WCSyncSpace)),
		mpb.AppendDecorators(speedETADecorators(unit)...),
	)
	return &progressBar{p: p, bar: bar}
}

// tileSpeedETADecorators builds the trailing "N tiles/s ETA M" decorators of
// every tile-count bar.
func tileSpeedETADecorators() []decor.Decorator { return speedETADecorators("tiles") }

// speedETADecorators builds the trailing "N <unit>/s ETA M" decorators.
//
// These MUST be Average (not Ewma) decorators: our bars are advanced with plain
// bar.Increment(), which updates the count but never feeds the per-iteration
// duration that Ewma decorators require (bar.EwmaIncrement). An Ewma speed/ETA on
// a plain-incremented bar therefore renders a permanent "0 tiles/s ETA 0s" (the
// EWMA never accumulates a sample) — visible on slow encodes like htj2k. Average
// speed/ETA derive from elapsed time + current progress, which plain increments
// do update, so they read correctly.
func speedETADecorators(unit string) []decor.Decorator {
	return []decor.Decorator{
		decor.AverageSpeed(0, "%.0f "+unit+"/s"),
		decor.Name(" ETA "),
		decor.AverageETA(decor.ET_STYLE_GO),
	}
}

// Increment advances the bar by one tile. The mpb bar is driven from a
// single goroutine (the retile engine's sink drain, or a single-threaded
// writer loop); the event path is safe from any goroutine.
func (b *progressBar) Increment() {
	if testTileDelay > 0 {
		time.Sleep(testTileDelay)
	}
	b.Add(1)
}

// Add advances the bar by n units, from any goroutine.
func (b *progressBar) Add(n int64) {
	if n <= 0 {
		return
	}
	if b.bar != nil {
		b.mu.Lock() // mpb's bar is driven from one goroutine at a time
		b.bar.IncrInt64(n)
		b.mu.Unlock()
	}
	if b.json {
		b.mu.Lock()
		b.done += n
		now := time.Now()
		emit := b.done >= b.total || now.Sub(b.lastEmit) >= progressThrottle
		if emit {
			b.lastEmit = now
		}
		if emit { // under b.mu, so events leave in order
			emitEvent(progressEvent{Event: "progress", Label: b.label, Done: b.done, Total: b.total})
		}
		b.mu.Unlock()
	}
}

// testTileDelay slows every tile by WSITOOLS_TEST_TILE_DELAY_MS, so tests
// can interrupt a run part-way through. Never set outside tests.
var testTileDelay = func() time.Duration {
	ms, _ := strconv.Atoi(os.Getenv("WSITOOLS_TEST_TILE_DELAY_MS"))
	return time.Duration(ms) * time.Millisecond
}()

// runCtx is the running command's context (cancelled by a signal or
// --cancel-on-stdin); set in the root PersistentPreRunE.
var runCtx = context.Background()

// Tick advances the bar by one tile and returns the run's cancellation, if
// any, so a tile-copy loop that has no context of its own stops at the next
// tile.
func (b *progressBar) Tick() error {
	b.Increment()
	return runCtx.Err()
}

// Wait flushes and removes the bar. Always call once the writes are done.
// A bar that stopped short (the command failed part-way) is aborted first:
// mpb's Wait otherwise blocks for ever on a bar that never completes.
func (b *progressBar) Wait() {
	if b.p != nil {
		if !b.bar.Completed() {
			b.bar.Abort(false)
		}
		b.p.Wait()
	}
}

// The command being run, for the start and done events.
var (
	eventStarted bool
	eventStart   time.Time
	eventInput   string
	eventOutput  string
)

// beginEvents sends the start event: the command (e.g. "convert" or
// "label remove"), its first argument as the input, and its --output, or the
// input itself under --in-place.
func beginEvents(cmd *cobra.Command, args []string) {
	eventStarted, eventStart = true, time.Now()
	var input string
	if len(args) > 0 {
		input = args[0]
	}
	eventInput = input
	eventOutput = ""
	if f := cmd.Flags().Lookup("output"); f != nil {
		eventOutput = f.Value.String()
	}
	if f := cmd.Flags().Lookup("in-place"); f != nil && f.Value.String() == "true" {
		eventOutput = input
	}
	command := strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
	emitStart(command, input, eventOutput)
}

// setEventOutput records the output path once a command has resolved it
// (an edit's default "<stem>_edited<ext>"), for the done event.
func setEventOutput(path string) { eventOutput = path }

// endEvents sends the done event after a command succeeded.
func endEvents() {
	if eventStarted {
		emitDone(eventOutput, time.Since(eventStart))
	}
}

// closeCOGWSI finishes a COG-WSI output, which assembles the spooled tiles
// into the final file: a stretch with no tile count, so it is announced as
// an indeterminate phase.
func closeCOGWSI(w *cogwsiwriter.Writer) error {
	startPhase("finalizing")
	return w.Close()
}
