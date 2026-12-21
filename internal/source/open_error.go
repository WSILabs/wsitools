package source

import (
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
)

// OpenError is the error for a slide that can't be opened: the path and the
// reason, each said once (wsitools#142). The cause wsireader or the file
// system gives often repeats the path, and prefixes like "wsireader:" and
// "source:"; Reason drops those. Unwrap gives the cause, so errors.Is and
// errors.As see through it.
type OpenError struct {
	Path string
	Err  error
}

func (e *OpenError) Error() string { return e.Path + ": " + e.Reason() }
func (e *OpenError) Unwrap() error { return e.Err }

// Reason is the error without the path: "no such file or directory" for a
// path that doesn't exist, else the cause with the path and the package
// prefixes taken out.
func (e *OpenError) Reason() string {
	if errors.Is(e.Err, fs.ErrNotExist) {
		return "no such file or directory"
	}
	return cleanReason(e.Err.Error(), e.Path)
}

// OpenFailed wraps err, the failure to open path as a slide, in an
// *OpenError, unless it already is one for path.
func OpenFailed(path string, err error) error {
	if err == nil {
		return nil
	}
	var oe *OpenError
	if errors.As(err, &oe) && oe.Path == path {
		return err
	}
	return &OpenError{Path: path, Err: err}
}

// cleanReason removes from msg the mentions of path (as given, absolute,
// with either slash, bare or after "open"/"stat" and quoted or not) and the
// "wsireader:", "source:" and "format unsupported:" prefixes.
func cleanReason(msg, path string) string {
	forms := []string{path}
	if abs, err := filepath.Abs(path); err == nil {
		forms = append(forms, abs)
	}
	for _, f := range append([]string(nil), forms...) {
		forms = append(forms, filepath.ToSlash(f), filepath.FromSlash(f))
	}
	for _, f := range forms {
		if f == "" {
			continue
		}
		for _, p := range []string{`open "` + f + `": `, "open " + f + ": ", "stat " + f + ": ", `"` + f + `": `, f + ": "} {
			msg = strings.ReplaceAll(msg, p, "")
		}
	}
	for _, p := range []string{"wsireader: ", "source: ", "format unsupported: "} {
		msg = strings.ReplaceAll(msg, p, "")
	}
	return strings.TrimSpace(msg)
}
