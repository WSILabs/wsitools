package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/wsilabs/wsireader"

	"github.com/wsilabs/wsitools/internal/source"
)

// ---- error codes (--error-format json) ----
//
// The codes are a contract with front ends and scripts; see
// docs/machine-interface.md. Codes are only added, never renamed.
const (
	codeUsage                = "usage"                 // bad flags or arguments
	codeInputNotFound        = "input_not_found"       // the input path doesn't exist
	codeInputUnsupported     = "input_unsupported"     // not a slide wsitools can read
	codeInputCorrupt         = "input_corrupt"         // a readable format with damaged data
	codeOutputExists         = "output_exists"         // the output exists and --force wasn't given
	codeUnsupportedCodec     = "unsupported_codec"     // the codec can't go into that container
	codeUnsupportedOperation = "unsupported_operation" // this source/target/flags combination isn't supported
	codeIO                   = "io"                    // a file system error (permissions, disk full, …)
	codeCanceled             = "canceled"              // interrupted (signal or --cancel-on-stdin)
	codeValidationFailed     = "validation_failed"     // `validate` found problems
	codeOther                = "other"                 // anything else
)

// codedError attaches an error code (and the path it concerns) to an error.
// bare, when set, is the message without the path, for --error-format json,
// which gives the path apart.
type codedError struct {
	code string
	path string
	err  error
	bare string
}

func (e *codedError) Error() string { return e.err.Error() }
func (e *codedError) Unwrap() error { return e.err }

// withCode tags err with code; path, when known, is the file it concerns.
func withCode(code, path string, err error) error {
	if err == nil {
		return nil
	}
	return &codedError{code: code, path: path, err: err}
}

// outputExists is the error for an output that exists without --force,
// worded the same for every command and target (wsitools#142).
func outputExists(path string) error { return outputExistsNote(path, "") }

// outputExistsNote is outputExists with a note on what to do instead.
func outputExistsNote(path, note string) error {
	msg := "already exists (use --force)"
	if note != "" {
		msg += "; " + note
	}
	return &codedError{code: codeOutputExists, path: path, err: fmt.Errorf("output %s %s", path, msg), bare: "output " + msg}
}

// unsupportedOp tags a refusal of an unsupported combination.
func unsupportedOp(err error) error { return withCode(codeUnsupportedOperation, "", err) }

// preRunStarted is set once cobra has parsed the flags and arguments and
// begun running the command; an error before that is a usage error.
var preRunStarted bool

// classifyError returns the code for err and the path it concerns. input
// is the command's input argument (for input_not_found).
func classifyError(err error, input string) (code, path string) {
	var ce *codedError
	switch {
	case errors.Is(err, context.Canceled):
		return codeCanceled, ""
	case errors.Is(err, errValidationFailed):
		return codeValidationFailed, input
	case errors.As(err, &ce):
		return ce.code, ce.path
	case !preRunStarted:
		return codeUsage, ""
	case errors.Is(err, wsireader.ErrCorruptTile), errors.Is(err, wsireader.ErrInvalidTIFF),
		errors.Is(err, wsireader.ErrBadJPEGBitstream):
		return codeInputCorrupt, input
	case errors.Is(err, wsireader.ErrUnsupportedFormat), errors.Is(err, wsireader.ErrUnsupportedCompression),
		errors.Is(err, wsireader.ErrCodecNotRegistered), errors.Is(err, source.ErrUnsupportedFormat),
		errors.Is(err, wsireader.ErrUnknownFormat): // no format claims the file
		return codeInputUnsupported, input
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		if errors.Is(err, fs.ErrNotExist) && input != "" && samePath(pe.Path, input) {
			return codeInputNotFound, input
		}
		return codeIO, pe.Path
	}
	var le *os.LinkError
	var errno syscall.Errno
	if errors.As(err, &le) || errors.As(err, &errno) {
		return codeIO, ""
	}
	return codeOther, ""
}

func samePath(a, b string) bool {
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	return err1 == nil && err2 == nil && aa == bb
}

// flagErrorFormat is the global --error-format: text|json.
var flagErrorFormat string

// errorEvent is the --error-format json failure line.
type errorEvent struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
		Path    string `json:"path,omitempty"`
	} `json:"error"`
	ExitCode int `json:"exit_code"`
}

// processExitCode is the process exit status for a failure: 130 when interrupted,
// 2 when validate found problems, else 1. (Unchanged by --error-format.)
func processExitCode(err error) int {
	switch {
	case errors.Is(err, context.Canceled):
		return 130
	case errors.Is(err, errValidationFailed):
		return 2
	}
	return 1
}

// reportError writes the failure to stderr and returns the exit code: the
// text form ("interrupted", or "error: <msg>", or nothing after validate's
// own report) or, under --error-format json, one JSON line.
func reportError(w io.Writer, err error, input string) int {
	code := processExitCode(err)
	if errorFormatJSON() {
		var ev errorEvent
		ev.Error.Code, ev.Error.Path = classifyError(err, input)
		ev.Error.Message = err.Error()
		if msg, path, ok := pathlessMessage(err); ok {
			ev.Error.Message = msg
			if ev.Error.Path == "" {
				ev.Error.Path = path
			}
		}
		if ev.Error.Code == codeCanceled {
			ev.Error.Message = "interrupted"
		}
		ev.ExitCode = code
		b, _ := json.Marshal(ev)
		eventMu.Lock()
		fmt.Fprintln(w, string(b))
		eventMu.Unlock()
		return code
	}
	switch code {
	case 130:
		fmt.Fprintln(w, "interrupted")
	case 2:
		// validate already printed its report; no "error:" line
	default:
		fmt.Fprintln(w, "error:", err)
	}
	return code
}

// pathlessMessage is err's message without its path, and the path, for an
// error that is only a path and a reason: a slide that can't be opened
// (source.OpenError) or an output that exists. --error-format json gives
// the path in its own field, so the message needn't repeat it.
func pathlessMessage(err error) (msg, path string, ok bool) {
	var oe *source.OpenError
	if errors.As(err, &oe) && err.Error() == oe.Error() {
		return oe.Reason(), oe.Path, true
	}
	var ce *codedError
	if errors.As(err, &ce) && ce.bare != "" && err.Error() == ce.Error() {
		return ce.bare, ce.path, true
	}
	return "", "", false
}

// errorFormatJSON reports --error-format json. Read from the flag's raw
// value as well, so a usage error (cobra fails before setting it) is
// reported in the requested form too.
func errorFormatJSON() bool {
	if flagErrorFormat == "json" {
		return true
	}
	for i, a := range os.Args[1:] {
		if a == "--error-format=json" || (a == "--error-format" && i+2 < len(os.Args) && os.Args[i+2] == "json") {
			return true
		}
	}
	return false
}

// ---- cancellation ----

// cancelRun cancels the command's context; main sets it.
var cancelRun context.CancelFunc = func() {}

// flagCancelOnStdin is the global --cancel-on-stdin.
var flagCancelOnStdin bool

// watchStdin cancels the run when stdin reaches end of file or a line
// "cancel" arrives: a way to cancel that works on every OS, including
// Windows, where a parent can't send a child the equivalent of SIGINT. A
// parent that dies closes the pipe, which cancels too.
func watchStdin(r io.Reader, cancel func()) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if strings.TrimSpace(sc.Text()) == "cancel" {
			break
		}
	}
	cancel()
}
