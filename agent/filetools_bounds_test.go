package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestConfinedReadRejectsOversizedFile(t *testing.T) {
	f := newConfinedFixture(t)
	big := filepath.Join(f.work, "big.log")
	fh, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fh.WriteString("hello\n"); err != nil {
		fh.Close()
		t.Fatal(err)
	}
	if err := fh.Truncate(9 << 20); err != nil {
		fh.Close()
		t.Fatal(err)
	}
	if err := fh.Close(); err != nil {
		t.Fatal(err)
	}
	res := f.call(t, "Read", map[string]any{"file_path": "big.log"})
	if !res.IsError || !strings.Contains(strings.ToLower(res.Flatten()), "too large") {
		t.Fatalf("oversized Read = %q (isError=%v), want too large error", res.Flatten(), res.IsError)
	}
}

func TestConfinedReadOffsetLimitStillWorks(t *testing.T) {
	f := newConfinedFixture(t)
	var b strings.Builder
	for i := 1; i <= 5000; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	if err := os.WriteFile(filepath.Join(f.work, "many.txt"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	res := f.call(t, "Read", map[string]any{"file_path": "many.txt", "offset": 100, "limit": 3})
	out := res.Flatten()
	if res.IsError || !strings.Contains(out, "   100\tline 100") || !strings.Contains(out, "   102\tline 102") {
		t.Fatalf("offset/limit Read = %q (isError=%v), want lines 100-102", out, res.IsError)
	}
	if strings.Contains(out, "line 99\n") || strings.Contains(out, "line 103\n") {
		t.Fatalf("offset/limit Read included out-of-range lines: %q", out)
	}
}

func writeManyEmptyFiles(t *testing.T, dir string, n int) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		name := filepath.Join(dir, fmt.Sprintf("f%05d.txt", i))
		fh, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if err := fh.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConfinedLSAndGlobCapHugeDirectories(t *testing.T) {
	f := newConfinedFixture(t)
	many := filepath.Join(f.work, "many")
	writeManyEmptyFiles(t, many, 10001)

	res := f.call(t, "LS", map[string]any{"path": "many"})
	if !res.IsError || !strings.Contains(res.Flatten(), "more than") {
		t.Fatalf("LS of huge directory = %q (isError=%v), want entry-cap error", res.Flatten(), res.IsError)
	}
	res = f.call(t, "Glob", map[string]any{"pattern": "*", "path": "many"})
	if !res.IsError || !strings.Contains(res.Flatten(), "more than") {
		t.Fatalf("Glob of huge directory = %q (isError=%v), want entry-cap error", res.Flatten(), res.IsError)
	}
}

func TestConfinedGrepSkipsOversizedFile(t *testing.T) {
	f := newConfinedFixture(t)
	if err := os.WriteFile(filepath.Join(f.work, "small.txt"), []byte("NEEDLE here\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	data := []byte(strings.Repeat("a", 5<<20))
	copy(data, "NEEDLE")
	if err := os.WriteFile(filepath.Join(f.work, "big.txt"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	res := f.call(t, "Grep", map[string]any{"pattern": "NEEDLE", "path": ".", "output_mode": "files_with_matches"})
	out := res.Flatten()
	if res.IsError {
		t.Fatalf("Grep failed: %q", out)
	}
	if !strings.Contains(out, "small.txt") {
		t.Fatalf("Grep missed small file: %q", out)
	}
	if strings.Contains(out, "big.txt") {
		t.Fatalf("Grep scanned oversized file: %q", out)
	}
}

func TestConfinedGrepMultilineStillMatches(t *testing.T) {
	f := newConfinedFixture(t)
	if err := os.WriteFile(filepath.Join(f.work, "multi.txt"), []byte("start\nmiddle\nend\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := f.call(t, "Grep", map[string]any{
		"pattern":     "start\\nmiddle",
		"path":        "multi.txt",
		"multiline":   true,
		"output_mode": "content",
	})
	out := res.Flatten()
	if res.IsError || !strings.Contains(out, "multi.txt:1:start") || !strings.Contains(out, "multi.txt:2:middle") {
		t.Fatalf("multiline Grep = %q (isError=%v), want both matching lines", out, res.IsError)
	}
}

func TestConfinedGlobAndGrepStopWhenContextCanceled(t *testing.T) {
	f := newConfinedFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		tool string
		in   map[string]any
	}{
		{"Glob", map[string]any{"pattern": "*"}},
		{"Grep", map[string]any{"pattern": "hello", "output_mode": "content"}},
	} {
		raw, _ := json.Marshal(tc.in)
		res, err := f.tools[tc.tool].Call(ctx, raw, f.tc)
		if err != nil {
			t.Fatalf("%s canceled returned Go error: %v", tc.tool, err)
		}
		if !res.IsError || !strings.Contains(strings.ToLower(res.Flatten()), "cancel") {
			t.Fatalf("%s canceled = %q (isError=%v), want canceled error", tc.tool, res.Flatten(), res.IsError)
		}
	}
}

func TestConfinedGlobAndGrepSkipExcludedDirs(t *testing.T) {
	f := newConfinedFixture(t)
	for _, dir := range []string{"node_modules/pkg", ".git/objects", "vendor/lib"} {
		d := filepath.Join(f.work, filepath.FromSlash(dir))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "needle.txt"), []byte("NEEDLE inside a skipped dir\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	glob := f.call(t, "Glob", map[string]any{"pattern": "*", "path": "."})
	out := glob.Flatten()
	if glob.IsError {
		t.Fatalf("Glob failed with excluded directories present: %q", out)
	}
	for _, name := range []string{"node_modules", "vendor", ".git"} {
		if strings.Contains(out, name) {
			t.Fatalf("Glob descended into %s: %q", name, out)
		}
	}
	grep := f.call(t, "Grep", map[string]any{"pattern": "NEEDLE", "path": ".", "output_mode": "content"})
	out = grep.Flatten()
	if grep.IsError {
		t.Fatalf("Grep failed with excluded directories present: %q", out)
	}
	if !strings.Contains(out, "No matches found") {
		t.Fatalf("Grep descended into an excluded directory: %q", out)
	}
}

func TestRemoteReadRejectsOversizedFile(t *testing.T) {
	f := newRemoteFileFixture(t)
	if err := os.WriteFile(filepath.Join(f.work, "big.txt"), []byte(strings.Repeat("a", 9<<20)), 0o644); err != nil {
		t.Fatal(err)
	}
	res := f.call(t, "Read", map[string]any{"file_path": "big.txt"})
	if !res.IsError || !strings.Contains(strings.ToLower(res.Flatten()), "too large") {
		t.Fatalf("remote oversized Read = %q (isError=%v), want too large error", res.Flatten(), res.IsError)
	}
}
