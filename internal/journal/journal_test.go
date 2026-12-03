package journal

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTailReadsTheEnd(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "log")
	var b strings.Builder
	b.WriteString("FIRST\n")
	line := strings.Repeat("x", 80) + "\n"
	for b.Len() < 300*1024 {
		b.WriteString(line)
	}
	b.WriteString("LAST\n")
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Tail(path, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != "LAST" {
		t.Fatalf("%q", got)
	}
	missing, err := Tail(filepath.Join(dir, "nope"), 10)
	if err != nil || missing != nil {
		t.Fatalf("%v %v", missing, err)
	}
}
