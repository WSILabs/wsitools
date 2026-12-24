//go:build nowsiannotations

package maskfile

// Read fails: this build leaves out the wsiannotations library.
func Read(path string, o Options) (*Mask, error) { return nil, ErrNotBuilt }
