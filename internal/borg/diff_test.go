package borg

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// diffText lists the given lines of borg diff --json-lines with the summary.
func diffText(t *testing.T, lines ...string) string {
	t.Helper()
	var out bytes.Buffer
	sum := &diffSummary{out: &out}
	for _, l := range lines {
		e, err := v1{}.ParseDiff([]byte(l))
		if err != nil {
			t.Fatal(err)
		}
		sum.add(e)
	}
	sum.report("web.1", "web.2")
	return out.String()
}

func TestDiffReport(t *testing.T) {
	got := diffText(t,
		`{"path": "etc", "changes": [{"type": "ctime"}, {"type": "mtime"}]}`,
		`{"path": "etc/a", "changes": [{"added": 2048, "removed": 2, "type": "modified"}, {"type": "mtime"}]}`,
		`{"path": "etc/b", "changes": [{"size": 5, "type": "removed"}]}`,
		`{"path": "etc/c", "changes": [{"size": 7, "type": "added"}]}`,
		`{"path": "etc/d", "changes": [{"type": "added directory"}]}`,
		`{"path": "etc/l", "changes": [{"type": "changed link"}]}`,
		`{"path": "etc/m", "changes": [{"type": "mode", "old_mode": "-rw-r--r--", "new_mode": "-rw-------"}]}`,
		`{"path": "etc/o", "changes": [{"type": "owner", "old_user": "root", "old_group": "root", "new_user": null, "new_group": "x"}]}`,
		`{"path": "etc/new\nline", "changes": [{"size": 1, "type": "added"}]}`)
	want := `changed    /etc/a  (+2.0 KiB, -2 B)
removed    /etc/b  (5 B)
added      /etc/c  (7 B)
added      /etc/d/
changed    /etc/l  (link)
metadata   /etc/m  (mode -rw-r--r-- -> -rw-------)
metadata   /etc/o  (owner root:root -> (unknown):x)
added      /"etc/new\nline"  (1 B)

Summary
-------
Older backup:   web.1
Newer backup:   web.2
Added:          2 file(s), 1 directories, 8 B
Removed:        1 file(s), 0 directories, 5 B
Changed:        2 file(s), +2.0 KiB, -2 B
Metadata only:  2 (mode or owner)
Total:          8 difference(s)
`
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := diffText(t); !strings.HasPrefix(got, "No differences.\n\nSummary\n") {
		t.Errorf("empty diff:\n%s", got)
	}
}

// TestDiffReportLong checks that a long list is cut off, but still counted.
func TestDiffReportLong(t *testing.T) {
	var lines []string
	for i := 0; i < 5000; i++ {
		lines = append(lines, fmt.Sprintf(`{"path": "srv/data/file-%05d", "changes": [{"size": 1, "type": "added"}]}`, i))
	}
	got := diffText(t, lines...)
	if len(got) > maxDiffList+1024 {
		t.Errorf("output of %d bytes", len(got))
	}
	if !strings.Contains(got, " more\n") || !strings.Contains(got, "Added:          5000 file(s)") {
		t.Errorf("end of the output:\n%s", got[len(got)-400:])
	}
}

func TestDiff(t *testing.T) {
	s, repo, src, _ := borgRepo(t)
	if err := os.WriteFile(filepath.Join(src, "added-later"), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("borg", "create", repo.Location+"::b", ".")
	cmd.Dir = src
	cmd.Env = s.env(repo, "")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("borg create: %v\n%s", err, out)
	}
	var out bytes.Buffer
	rc, err := s.Diff(context.Background(), repo, "a", "b", &out)
	if err != nil || rc != RCSuccess {
		t.Fatalf("rc %d, err %v\n%s", rc, err, out.String())
	}
	if !strings.Contains(out.String(), "added-later  (3 B)") || !strings.Contains(out.String(), "\nSummary\n") {
		t.Errorf("output:\n%s", out.String())
	}
	if _, err := s.Diff(context.Background(), repo, "a", "missing", &out); err == nil {
		t.Error("a diff with a missing archive succeeded")
	}
	if _, err := s.Diff(context.Background(), repo, "a", "--help", &out); err == nil {
		t.Error("an option was accepted as archive name")
	}
}
