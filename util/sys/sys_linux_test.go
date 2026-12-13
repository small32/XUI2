package sys

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProcConnectionCount(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tcp")
	for _, n := range []int{0, 1, 3000} {
		if err := os.WriteFile(file, []byte("header\n"+strings.Repeat("entry\n", n)), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := getLinesNum(file)
		if err != nil || got != n {
			t.Fatalf("got %d want %d: %v", got, n, err)
		}
	}
}
