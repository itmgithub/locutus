package borg

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
)

// maxDiffList limits the list of differences (in bytes). The output of a job
// is stored (and mailed) up to a maximum size; the list stays below it, so
// that the header and the summary are always complete.
const maxDiffList = 48 * 1024

// DiffChange is one difference of a path between two archives.
type DiffChange struct {
	// Type is the type borg reports: "added", "removed", "modified",
	// "added directory", "changed link", "mode", "owner", "mtime", ...
	Type           string
	Size           int64  // content added or removed as a whole
	Added, Removed int64  // modified content
	Old, New       string // mode or owner
}

// DiffEntry is a path that differs between two archives.
type DiffEntry struct {
	Path    string
	Changes []DiffChange
}

// ValidArchiveName reports whether name can be passed to borg as the name of
// an archive: never an option, a path or a reference to another repository.
func ValidArchiveName(name string) bool {
	return name != "" && !strings.HasPrefix(name, "-") && !strings.Contains(name, "::") && !strings.ContainsAny(name, "/\n")
}

// diffSummary counts the differences while they are listed.
type diffSummary struct {
	out    io.Writer
	listed int // bytes of the list written so far
	hidden int // differences left out of the list

	addedFiles, addedDirs, removedFiles, removedDirs, changed, metadata int
	addedBytes, removedBytes, newData, oldData                          int64
}

// printable quotes a path with control characters, so that a file name can
// not add lines to the output.
func printable(p string) string {
	if strings.IndexFunc(p, unicode.IsControl) >= 0 {
		return strconv.Quote(p)
	}
	return p
}

// add counts one entry and lists it. Entries of which only the timestamps
// differ are ignored: every backup touches directories and rewritten files.
func (s *diffSummary) add(e DiffEntry) {
	label, suffix := "", ""
	var details []string
	for _, c := range e.Changes {
		kind, what, _ := strings.Cut(c.Type, " ") // "added directory" -> "added", "directory"
		switch kind {
		case "added", "removed":
			label = kind
			if what == "directory" {
				suffix = "/"
			}
			s.count(kind, what == "directory", c.Size)
			if what == "" {
				details = append(details, humanBytes(c.Size))
			} else if what != "directory" {
				details = append(details, what)
			}
		case "modified":
			label = "changed"
			s.newData += c.Added
			s.oldData += c.Removed
			// Borg gives no sizes when the archives were chunked differently.
			if c.Added != 0 || c.Removed != 0 {
				details = append(details, "+"+humanBytes(c.Added), "-"+humanBytes(c.Removed))
			}
		case "changed": // a symbolic link to another target
			label = "changed"
			details = append(details, what)
		case "mode", "owner":
			if label == "" {
				label = "metadata"
			}
			details = append(details, fmt.Sprintf("%s %s -> %s", kind, c.Old, c.New))
		}
	}
	switch label {
	case "":
		return
	case "changed":
		s.changed++
	case "metadata":
		s.metadata++
	}
	line := fmt.Sprintf("%-9s  /%s%s", label, printable(strings.TrimPrefix(e.Path, "/")), suffix)
	if len(details) > 0 {
		line += "  (" + strings.Join(details, ", ") + ")"
	}
	if s.hidden > 0 || s.listed+len(line)+1 > maxDiffList {
		s.hidden++
		return
	}
	s.listed += len(line) + 1
	fmt.Fprintln(s.out, line)
}

func (s *diffSummary) count(kind string, dir bool, size int64) {
	switch {
	case kind == "added" && dir:
		s.addedDirs++
	case kind == "added":
		s.addedFiles++
		s.addedBytes += size
	case dir:
		s.removedDirs++
	default:
		s.removedFiles++
		s.removedBytes += size
	}
}

func (s *diffSummary) total() int {
	return s.addedFiles + s.addedDirs + s.removedFiles + s.removedDirs + s.changed + s.metadata
}

// report ends the list and writes the summary.
func (s *diffSummary) report(older, newer string) {
	if s.hidden > 0 {
		fmt.Fprintf(s.out, "... and %d more\n", s.hidden)
	}
	if s.total() == 0 {
		fmt.Fprintln(s.out, "No differences.")
	}
	fmt.Fprintf(s.out, "\nSummary\n-------\n")
	row := func(label, format string, args ...any) {
		fmt.Fprintf(s.out, "%-15s %s\n", label+":", fmt.Sprintf(format, args...))
	}
	row("Older backup", "%s", older)
	row("Newer backup", "%s", newer)
	row("Added", "%d file(s), %d directories, %s", s.addedFiles, s.addedDirs, humanBytes(s.addedBytes))
	row("Removed", "%d file(s), %d directories, %s", s.removedFiles, s.removedDirs, humanBytes(s.removedBytes))
	row("Changed", "%d file(s), +%s, -%s", s.changed, humanBytes(s.newData), humanBytes(s.oldData))
	row("Metadata only", "%d (mode or owner)", s.metadata)
	row("Total", "%d difference(s)", s.total())
}

// Diff lists the differences between two archives of a repository, followed
// by a summary. It returns the borg exit code.
func (s *Service) Diff(ctx context.Context, repo *Repo, older, newer string, out io.Writer) (int, error) {
	d, err := driver(repo)
	if err != nil {
		return -1, err
	}
	for _, name := range []string{older, newer} {
		if !ValidArchiveName(name) {
			return -1, fmt.Errorf("invalid archive name %q", name)
		}
	}
	fmt.Fprintf(out, "Comparing %s (older) with %s (newer)\n\n", older, newer)
	sum := &diffSummary{out: out}
	pr, pw := io.Pipe()
	parsed := make(chan error, 1)
	go func() {
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
		var firstErr error
		for sc.Scan() {
			e, err := d.ParseDiff(sc.Bytes())
			if err != nil {
				firstErr = errors.Join(firstErr, err)
				break
			}
			sum.add(e)
		}
		firstErr = errors.Join(firstErr, sc.Err())
		io.Copy(io.Discard, pr) // never block borg
		parsed <- firstErr
	}()
	rc, errOut, err := s.run(ctx, repo, d.DiffArgs(repo.Location, older, newer), nil, pw, nil)
	pw.Close()
	parseErr := <-parsed
	switch {
	case err != nil:
		return -1, err
	case rc > RCWarning || rc < 0:
		return rc, &Error{Code: rc, Output: errOut}
	case parseErr != nil:
		// An incomplete list must not look like a complete comparison.
		return -1, fmt.Errorf("read the output of borg diff: %w", parseErr)
	}
	if strings.TrimSpace(errOut) != "" {
		fmt.Fprintf(out, "\n%s\n", strings.TrimSpace(errOut))
	}
	sum.report(older, newer)
	return rc, nil
}
