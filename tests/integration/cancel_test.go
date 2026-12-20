//go:build integration

package integration

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// cancelCase is one write command to interrupt part-way through. outputs
// are the paths it would create, relative to the output directory.
type cancelCase struct {
	name    string
	args    []string // with {out} for the output directory
	outputs []string
}

var cancelCases = []cancelCase{
	{"convert cog-wsi", []string{"convert", "--to", "cog-wsi", "-o", "{out}/a.tiff"}, []string{"a.tiff"}},
	{"convert svs copy", []string{"convert", "--to", "svs", "-o", "{out}/a.svs"}, []string{"a.svs"}},
	{"convert tiff jpeg2000", []string{"convert", "--to", "tiff", "--codec", "jpeg2000", "-o", "{out}/a.tiff"}, []string{"a.tiff"}},
	{"convert ome-tiff", []string{"convert", "--to", "ome-tiff", "-o", "{out}/a.ome.tiff"}, []string{"a.ome.tiff"}},
	{"convert dzi", []string{"convert", "--to", "dzi", "-o", "{out}/a.dzi"}, []string{"a.dzi", "a_files", "a_associated", "scan-properties.xml"}},
	{"convert szi", []string{"convert", "--to", "szi", "-o", "{out}/a.szi"}, []string{"a.szi"}},
	{"convert dicom copy", []string{"convert", "--to", "dicom", "-o", "{out}/dcm"}, []string{"dcm"}},
	{"convert dicom jpeg2000", []string{"convert", "--to", "dicom", "--codec", "jpeg2000", "-o", "{out}/dcm"}, []string{"dcm"}},
	{"convert dicom level", []string{"convert", "--to", "dicom", "--level", "0", "-o", "{out}/l0.dcm"}, []string{"l0.dcm"}},
	{"convert bif", []string{"convert", "--to", "bif", "-o", "{out}/a.bif"}, []string{"a.bif"}},
	{"convert ife", []string{"convert", "--to", "ife", "-o", "{out}/a.iris"}, []string{"a.iris"}},
	{"downsample", []string{"downsample", "--factor", "2", "-o", "{out}/ds.svs"}, []string{"ds.svs"}},
	{"crop", []string{"crop", "--rect", "0,0,2000,2000", "-o", "{out}/crop.svs"}, []string{"crop.svs"}},
	{"crop lossless", []string{"crop", "--lossless", "--rect", "0,0,2000,2000", "-o", "{out}/cropl.svs"}, []string{"cropl.svs"}},
	{"crop dicom", []string{"convert", "--to", "dicom", "--rect", "0,0,2000,2000", "-o", "{out}/cdcm"}, []string{"cdcm"}},
}

// spoolDirs counts wsitools' spool directories in the system temp dir.
func spoolDirs(t *testing.T) int {
	m, err := filepath.Glob(filepath.Join(os.TempDir(), "wsitools-dcm-spool-*"))
	if err != nil {
		t.Fatal(err)
	}
	return len(m)
}

// runAndCancel starts the command, waits for its first progress event, then
// cancels it with cancel, and returns the exit code, the stderr lines and
// how long it took to exit after the cancel.
func runAndCancel(t *testing.T, bin string, args []string, cancel func(*exec.Cmd, io.WriteCloser)) (int, []string, time.Duration) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(), "WSITOOLS_TEST_TILE_DELAY_MS=40")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var lines []string
	sc := bufio.NewScanner(stderr)
	var canceledAt time.Time
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		lines = append(lines, line)
		if canceledAt.IsZero() && strings.HasPrefix(line, `{"event":"progress"`) {
			canceledAt = time.Now()
			cancel(cmd, stdin)
		}
	}
	err = cmd.Wait()
	if canceledAt.IsZero() {
		t.Fatalf("no progress event before the run ended (%v):\n%s", err, strings.Join(lines, "\n"))
	}
	var ee *exec.ExitError
	code := 0
	if errors.As(err, &ee) {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return code, lines, time.Since(canceledAt)
}

// closeStdin cancels through --cancel-on-stdin: the way that works on Windows.
func closeStdin(_ *exec.Cmd, stdin io.WriteCloser) { _ = stdin.Close() }

// checkCanceled asserts exit 130, the cancel reported, a prompt exit, no
// output and no temp files left in dir, and no spool left in the temp dir.
func checkCanceled(t *testing.T, dir string, c cancelCase, code int, lines []string, took time.Duration, spoolsBefore int) {
	t.Helper()
	if code != 130 {
		t.Errorf("exit code %d, want 130\n%s", code, strings.Join(lines, "\n"))
	}
	if last := lines[len(lines)-1]; last != "interrupted" && !strings.Contains(last, `"code":"canceled"`) {
		t.Errorf("last stderr line %q, want the cancel reported", last)
	}
	if took > 15*time.Second {
		t.Errorf("took %v to stop after the cancel", took)
	}
	for _, o := range c.outputs {
		if _, err := os.Stat(filepath.Join(dir, o)); err == nil {
			t.Errorf("output %s exists after the cancel", o)
		}
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		t.Errorf("left behind: %s", e.Name())
	}
	if n := spoolDirs(t); n > spoolsBefore {
		t.Errorf("%d spool directories left in %s", n-spoolsBefore, os.TempDir())
	}
}

func expand(args []string, dir, src string) []string {
	out := make([]string, 0, len(args)+4)
	for _, a := range args {
		out = append(out, strings.ReplaceAll(a, "{out}", dir))
	}
	return append(out, "--progress", "json", "--cancel-on-stdin", src)
}

// TestCancelWriteCommands interrupts every write command mid-run through
// --cancel-on-stdin (and, on Linux and macOS, SIGTERM): each must exit 130
// promptly, with no output at the destination and no temp files.
func TestCancelWriteCommands(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	for _, c := range cancelCases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			before := spoolDirs(t)
			code, lines, took := runAndCancel(t, bin, expand(c.args, dir, src), closeStdin)
			checkCanceled(t, dir, c, code, lines, took, before)
		})
	}
	if runtime.GOOS == "windows" {
		return
	}
	for _, c := range cancelCases[:3] {
		c := c
		t.Run(c.name+" SIGTERM", func(t *testing.T) {
			dir := t.TempDir()
			before := spoolDirs(t)
			args := expand(c.args, dir, src)
			code, lines, took := runAndCancel(t, bin, args, func(cmd *exec.Cmd, _ io.WriteCloser) {
				_ = cmd.Process.Signal(syscall.SIGTERM)
			})
			checkCanceled(t, dir, c, code, lines, took, before)
		})
	}
}

// TestCancelKeepsExistingOutput: a --force run that is interrupted leaves
// the output it would have replaced as it was.
func TestCancelKeepsExistingOutput(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	for _, c := range []cancelCase{cancelCases[0], cancelCases[1], cancelCases[5]} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			prev := filepath.Join(dir, c.outputs[0])
			if err := os.WriteFile(prev, []byte("previous"), 0o644); err != nil {
				t.Fatal(err)
			}
			args := append([]string{c.args[0], "--force"}, expand(c.args[1:], dir, src)...)
			code, lines, _ := runAndCancel(t, bin, args, closeStdin)
			if code != 130 {
				t.Fatalf("exit %d, want 130\n%s", code, strings.Join(lines, "\n"))
			}
			if b, err := os.ReadFile(prev); err != nil || string(b) != "previous" {
				t.Errorf("existing output changed: %q, %v", b, err)
			}
			ents, _ := os.ReadDir(dir)
			if len(ents) != 1 {
				var names []string
				for _, e := range ents {
					names = append(names, e.Name())
				}
				t.Errorf("directory holds %v, want only the previous output", names)
			}
		})
	}
}

// TestErrorFormatJSON: --error-format json reports a failure as one JSON
// line with a code, with the usual exit codes.
func TestErrorFormatJSON(t *testing.T) {
	bin := buildOnce(t)
	src := filepath.Join(testdir(t), "svs", "CMU-1-Small-Region.svs")
	dir := t.TempDir()
	existing := filepath.Join(dir, "exists.svs")
	if err := os.WriteFile(existing, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	notSlide := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(notSlide, []byte("not a slide"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		code string
		path string
	}{
		{[]string{"convert", "--bogus-flag", src}, "usage", ""},
		{[]string{"convert", "--to", "svs", "-o", filepath.Join(dir, "a.svs"), filepath.Join(dir, "missing.svs")}, "input_not_found", filepath.Join(dir, "missing.svs")},
		{[]string{"convert", "--to", "svs", "-o", filepath.Join(dir, "b.svs"), notSlide}, "input_unsupported", notSlide},
		{[]string{"convert", "--to", "svs", "-o", existing, src}, "output_exists", existing},
		{[]string{"convert", "--to", "dicom", "--codec", "webp", "-o", filepath.Join(dir, "d"), src}, "unsupported_codec", ""},
		{[]string{"convert", "--to", "svs", "--tile-order", "hilbert", "-o", filepath.Join(dir, "c.svs"), src}, "unsupported_operation", ""},
	} {
		cmd := exec.Command(bin, append(c.args, "--error-format", "json")...)
		var stderr strings.Builder
		cmd.Stderr = &stderr
		err := cmd.Run()
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			t.Errorf("%v: %v, want exit 1", c.args, err)
			continue
		}
		lines := strings.Split(strings.TrimRight(stderr.String(), "\r\n"), "\n")
		last := strings.TrimRight(lines[len(lines)-1], "\r")
		var got struct {
			Error struct {
				Code, Message, Path string
			} `json:"error"`
			ExitCode int `json:"exit_code"`
		}
		if err := jsonUnmarshal(last, &got); err != nil {
			t.Errorf("%v: last line %q isn't JSON: %v", c.args, last, err)
			continue
		}
		if got.Error.Code != c.code || got.Error.Message == "" || got.ExitCode != 1 {
			t.Errorf("%v: %+v, want code %s", c.args, got, c.code)
		}
		if c.path != "" && filepath.Clean(got.Error.Path) != filepath.Clean(c.path) {
			t.Errorf("%v: path %q, want %q", c.args, got.Error.Path, c.path)
		}
	}
}

func jsonUnmarshal(s string, v any) error { return json.Unmarshal([]byte(s), v) }
