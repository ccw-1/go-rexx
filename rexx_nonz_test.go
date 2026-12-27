//go:build !zos

package rexx

import "testing"

func TestUnsupported(t *testing.T) {
	if _, err := New(Options{}); err == nil {
		t.Fatal("New succeeded on non-z/OS")
	}
}
