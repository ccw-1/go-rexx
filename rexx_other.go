//go:build !zos

package rexx

import "errors"

// Session is only implemented on z/OS.
type Session struct{}

// ErrUnsupported is returned on platforms other than z/OS.
var ErrUnsupported = errors.New("rexx: z/OS only")

func New(opts Options) (*Session, error)                  { return nil, ErrUnsupported }
func (s *Session) Close() error                           { return ErrUnsupported }
func (s *Session) Run(source, arg string) (Result, error) { return Result{}, ErrUnsupported }
func (s *Session) Exec(source string, opts RunOptions) (Result, error) {
	return Result{}, ErrUnsupported
}
func (s *Session) VarFetch(name string) (string, bool, error) { return "", false, ErrUnsupported }
func (s *Session) VarSet(name, value string) error            { return ErrUnsupported }
func (s *Session) VarDrop(name string) error                  { return ErrUnsupported }
func (s *Session) VarList() (map[string]string, error)        { return nil, ErrUnsupported }
