package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wsilabs/wsireader"
)

func TestClassifyError(t *testing.T) {
	old := preRunStarted
	defer func() { preRunStarted = old }()

	preRunStarted = false
	if c, _ := classifyError(errors.New(`unknown flag: --x`), ""); c != codeUsage {
		t.Errorf("before the command runs: %s, want usage", c)
	}
	preRunStarted = true
	notFound := &fs.PathError{Op: "open", Path: "in.svs", Err: fs.ErrNotExist}
	for _, c := range []struct {
		err  error
		code string
	}{
		{fmt.Errorf("convert: %w", context.Canceled), codeCanceled},
		{errValidationFailed, codeValidationFailed},
		{outputExists("o.svs", "output %s exists", "o.svs"), codeOutputExists},
		{fmt.Errorf("wrapped: %w", withCode(codeUnsupportedCodec, "", errors.New("no"))), codeUnsupportedCodec},
		{unsupportedOp(errors.New("no")), codeUnsupportedOperation},
		{fmt.Errorf("open: %w", wsireader.ErrUnsupportedFormat), codeInputUnsupported},
		{fmt.Errorf("open source: %w", wsireader.ErrUnknownFormat), codeInputUnsupported},
		// The message alone no longer matches: only the wrapped error does.
		{errors.New("open source: wsireader: unknown format"), codeOther},
		{fmt.Errorf("tile: %w", wsireader.ErrCorruptTile), codeInputCorrupt},
		{fmt.Errorf("open source: %w", notFound), codeInputNotFound},
		{&fs.PathError{Op: "open", Path: "elsewhere/x", Err: fs.ErrNotExist}, codeIO},
		{&fs.PathError{Op: "write", Path: "o.svs", Err: syscall.ENOSPC}, codeIO},
		{errors.New("something else"), codeOther},
	} {
		if got, _ := classifyError(c.err, "in.svs"); got != c.code {
			t.Errorf("%v: %s, want %s", c.err, got, c.code)
		}
	}
	if _, p := classifyError(outputExists("o.svs", "x"), ""); p != "o.svs" {
		t.Errorf("output_exists path %q", p)
	}
	if unsupportedOp(nil) != nil || withCode("x", "", nil) != nil {
		t.Error("a nil error gained a code")
	}
}

// TestReportErrorText keeps the default output as it was: "error: <msg>"
// and exit 1, "interrupted" and 130, and nothing after validate's report.
func TestReportErrorText(t *testing.T) {
	old := flagErrorFormat
	flagErrorFormat = "text"
	defer func() { flagErrorFormat = old }()
	for _, c := range []struct {
		err  error
		out  string
		exit int
	}{
		{errors.New("boom"), "error: boom\n", 1},
		{fmt.Errorf("x: %w", context.Canceled), "interrupted\n", 130},
		{errValidationFailed, "", 2},
	} {
		var buf bytes.Buffer
		if got := reportError(&buf, c.err, ""); got != c.exit || buf.String() != c.out {
			t.Errorf("%v: exit %d %q, want %d %q", c.err, got, buf.String(), c.exit, c.out)
		}
	}
}

func TestReportErrorJSON(t *testing.T) {
	old, oldStarted := flagErrorFormat, preRunStarted
	flagErrorFormat, preRunStarted = "json", true
	defer func() { flagErrorFormat, preRunStarted = old, oldStarted }()
	var buf bytes.Buffer
	if got := reportError(&buf, outputExists("o.svs", "output %s exists (use --force)", "o.svs"), "in.svs"); got != 1 {
		t.Errorf("exit %d", got)
	}
	var ev errorEvent
	if err := json.Unmarshal(buf.Bytes(), &ev); err != nil {
		t.Fatalf("%q: %v", buf.String(), err)
	}
	if ev.Error.Code != codeOutputExists || ev.Error.Path != "o.svs" || ev.ExitCode != 1 ||
		!strings.Contains(ev.Error.Message, "use --force") || strings.Count(buf.String(), "\n") != 1 {
		t.Errorf("%q", buf.String())
	}
	buf.Reset()
	if got := reportError(&buf, context.Canceled, ""); got != 130 || !strings.Contains(buf.String(), `"code":"canceled"`) {
		t.Errorf("cancel: %d %q", got, buf.String())
	}
}

func TestWatchStdin(t *testing.T) {
	for _, in := range []string{"", "cancel\n", "noise\ncancel\nmore\n"} {
		done := make(chan struct{})
		go watchStdin(strings.NewReader(in), func() { close(done) })
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("%q: no cancel", in)
		}
	}
	// An open stdin with other input doesn't cancel.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	canceled := make(chan struct{})
	go watchStdin(r, func() { close(canceled) })
	fmt.Fprintln(w, "status")
	select {
	case <-canceled:
		t.Error("canceled by a line other than cancel")
	case <-time.After(200 * time.Millisecond):
	}
	w.Close()
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Error("closing stdin didn't cancel")
	}
}
