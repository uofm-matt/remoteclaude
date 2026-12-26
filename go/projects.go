package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
)

// nameRE: a project name starts alphanumeric (no dot, so rc-<name>.pane stays targetable; no
// leading _ or -, so scratch dirs do not list and nothing looks like an argument).
var nameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

type rootEntry struct{ label, path string }

// realpathFull is os.path.realpath: absolute, symlinks resolved as far as the path exists,
// and the rest kept as written.
func realpathFull(p string) string {
	abs, err := filepath.Abs(expand(p))
	if err != nil {
		return p
	}
	if real, ok := resolvePath(abs); ok {
		return real
	}
	return abs
}

// realDir is realpathFull, in the case the disk has. macOS takes a folder typed in any case,
// while lsof reports the disk's own: a session in it matched nothing, so a launch started a
// second one beside it.
func realDir(p string) string {
	p = realpathFull(p)
	// O_DIRECTORY, because opening a named pipe waits for a writer
	if f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_DIRECTORY, 0); err == nil {
		defer f.Close()
		return diskPath(f, p)
	}
	return p
}

func dirExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func sameFile(x, y string) bool {
	a, err := os.Stat(x)
	if err != nil {
		return false
	}
	b, err := os.Stat(y)
	return err == nil && os.SameFile(a, b)
}

// lineage is path and each of its ancestors, nearest first.
func lineage(path string) []string {
	out := []string{path}
	for {
		up := filepath.Dir(out[len(out)-1])
		if up == out[len(out)-1] {
			return out
		}
		out = append(out, up)
	}
}

// overlaps: a is b, inside b, or contains b, by file identity, so a differently cased path
// on a case-insensitive volume and a symlinked base still match.
func overlaps(a, b string) bool {
	for _, x := range lineage(a) {
		if sameFile(x, b) {
			return true
		}
	}
	for _, y := range lineage(realpathFull(b)) {
		if sameFile(a, y) {
			return true
		}
	}
	return false
}

// forbiddenRoot: a realpath'd root too broad or too central to add: /, $HOME or an ancestor
// of it, the config dir, or anything overlapping the projects parent or the share.
func (s *Server) forbiddenRoot(path string) bool {
	home := realpathFull(s.cfg.Home)
	if path == "/" || strings.HasPrefix(home+"/", path+"/") {
		return true
	}
	if path == realpathFull(filepath.Dir(s.cfg.RootsFile)) {
		return true
	}
	return overlaps(path, s.cfg.Parent) || overlaps(path, s.cfg.Share)
}

// splitPaths reads a setting that holds paths, comma or colon separated.
func splitPaths(setting string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(setting, func(r rune) bool { return r == ',' || r == ':' }) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// rootLines: raw root paths from RC_PROJECT_ROOTS, then the JSON file. A malformed or absent
// file contributes nothing.
func (s *Server) rootLines() []string {
	out := splitPaths(os.Getenv("RC_PROJECT_ROOTS"))
	b, err := os.ReadFile(s.cfg.RootsFile)
	if err != nil {
		return out
	}
	var data []any
	if json.Unmarshal(b, &data) != nil {
		return out
	}
	for _, v := range data {
		if str, ok := v.(string); ok {
			out = append(out, str)
		}
	}
	return out
}

// extraRoots: label -> realpath'd dir for each valid additional root, in file order. Read
// fresh on every call so a UI-added root shows on the next poll. A root that vanished, is
// forbidden, collides with a group or a primary project, or repeats a label is skipped.
func (s *Server) extraRoots() []rootEntry {
	var out []rootEntry
	seen := map[string]bool{}
	for _, raw := range s.rootLines() {
		path := realDir(strings.TrimSpace(raw))
		label := filepath.Base(path)
		if !nameRE.MatchString(label) || s.cfg.Groups[label] || seen[label] ||
			s.forbiddenRoot(path) || !dirExists(path) || dirExists(filepath.Join(s.cfg.Parent, label)) {
			continue
		}
		seen[label] = true
		out = append(out, rootEntry{label, path})
	}
	return out
}

func rootsMap(rs []rootEntry) map[string]string {
	m := make(map[string]string, len(rs))
	for _, r := range rs {
		m[r.label] = r.path
	}
	return m
}

// configuredRootLabels: basenames of every root the config names, even an invalid one (a
// down mount), so create cannot make PARENT/<label> and shadow a root that is only offline.
// In lower case: on a disk that ignores case, a project in any case takes the label's place.
func (s *Server) configuredRootLabels() map[string]bool {
	out := map[string]bool{}
	for _, r := range s.rootLines() {
		out[strings.ToLower(filepath.Base(realDir(strings.TrimSpace(r))))] = true
	}
	return out
}

var rootsMu sync.Mutex

// rootProblem says why path, as realDir gives it, cannot be a root beside current: badpath or
// collision and the reason, or two empty strings.
func (s *Server) rootProblem(path string, current []rootEntry) (string, string) {
	if s.forbiddenRoot(path) || !dirExists(path) {
		return "badpath", "not a usable directory (or a forbidden/overlapping location)"
	}
	if _, err := os.ReadDir(path); err != nil {
		return "badpath", "unreadable: " + err.Error()
	}
	label := filepath.Base(path)
	if !nameRE.MatchString(label) {
		return "badpath", "the directory name must start with a letter or digit"
	}
	if s.cfg.Groups[label] || dirExists(filepath.Join(s.cfg.Parent, label)) {
		return "collision", "'" + label + "' already names a group or a project"
	}
	if other, ok := rootsMap(current)[label]; ok && other != path {
		return "collision", "'" + label + "' is already a root (" + other + ")"
	}
	for _, o := range current { // no nesting: it makes a dir list under two ids
		if strings.HasPrefix(path, o.path+"/") || strings.HasPrefix(o.path, path+"/") {
			return "collision", "overlaps an existing root (" + o.path + ")"
		}
	}
	return "", ""
}

// addRootPath validates a candidate root and appends it to the roots file atomically. The
// result is (status, reason): added, exists, badpath, collision or failed.
func (s *Server) addRootPath(raw string) (string, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "badpath", "empty path"
	}
	path := realDir(raw)
	rootsMu.Lock()
	defer rootsMu.Unlock()
	current := s.extraRoots()
	if status, reason := s.rootProblem(path, current); status != "" {
		return status, reason
	}
	if rootsMap(current)[filepath.Base(path)] == path {
		return "exists", ""
	}
	listed, err := s.rootsFile()
	if err == nil {
		err = s.storeRoots(append(listed, jsonText(path)))
	}
	if err != nil {
		return "failed", err.Error()
	}
	return "added", ""
}

// rootsFile is the list in the roots file, whatever its entries are. An error means it must not
// be written over, which would lose the roots it names.
func (s *Server) rootsFile() ([]json.RawMessage, error) {
	var listed []json.RawMessage
	b, err := os.ReadFile(s.cfg.RootsFile)
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(bytes.TrimSpace(b)) == 0 {
		return nil, nil
	}
	if err == nil {
		if err = json.Unmarshal(b, &listed); err == nil && listed == nil {
			err = errors.New("null") // which unmarshals into a slice without a word
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%s does not read as a list of folders: %w", s.cfg.RootsFile, err)
	}
	return listed, nil
}

func (s *Server) storeRoots(listed []json.RawMessage) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(listed)
	// a linked file stays a link
	return writeAtomic(realpathFull(s.cfg.RootsFile), "roots.", bytes.TrimRight(buf.Bytes(), "\n"))
}

func jsonText(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}

// writeAtomic replaces path with data through a unique temp file in the same directory
// (mode 0600), creating the directory first.
func writeAtomic(path, prefix string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, prefix)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	cerr := f.Close()
	if err := errors.Join(werr, cerr); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		_ = os.Remove(f.Name())
		return err
	}
	return nil
}

// projectDirIn resolves a project id: "label/name" under an added root, else under the
// projects parent (flat names and "group/name"). The name part is re-validated, so a crafted
// '..' falls back to the parent join instead of escaping the root.
func (s *Server) projectDirIn(roots []rootEntry, proj string) string {
	if label, name, ok := strings.Cut(proj, "/"); ok && nameRE.MatchString(name) {
		for _, r := range roots {
			if r.label == label {
				return filepath.Join(r.path, name)
			}
		}
	}
	return filepath.Join(s.cfg.Parent, proj)
}

func (s *Server) projectDir(proj string) string {
	return s.projectDirIn(s.extraRoots(), proj)
}

// projects lists every launchable project, flat or one level under a category (a top-level
// dir named in Groups), plus "label/name" for each added root. Sorted, never nil.
func (s *Server) projects() []string {
	out := []string{}
	roots := s.extraRoots()
	entries, err := os.ReadDir(s.cfg.Parent)
	if err != nil {
		return out
	}
	for _, e := range entries {
		name := e.Name()
		if !nameRE.MatchString(name) || !dirExists(s.projectDirIn(roots, name)) {
			continue
		}
		if !s.cfg.Groups[name] {
			out = append(out, name)
			continue
		}
		group := s.projectDirIn(roots, name)
		subs, err := os.ReadDir(group)
		if err != nil {
			continue
		}
		for _, sub := range subs {
			if nameRE.MatchString(sub.Name()) && dirExists(filepath.Join(group, sub.Name())) {
				out = append(out, name+"/"+sub.Name())
			}
		}
	}
	for _, r := range roots {
		subs, err := os.ReadDir(r.path)
		if err != nil {
			continue
		}
		for _, sub := range subs {
			p := filepath.Join(r.path, sub.Name())
			if nameRE.MatchString(sub.Name()) && dirExists(p) && strings.HasPrefix(realpathFull(p), r.path+"/") {
				out = append(out, r.label+"/"+sub.Name())
			}
		}
	}
	sort.Strings(out)
	return out
}

// createProject makes a new project dir under the parent, git-inits it and drops a CLAUDE.md
// stub. The name regexp keeps proj one path segment, so it cannot escape the parent.
func (s *Server) createProject(proj string) (string, string) {
	if !nameRE.MatchString(proj) {
		return "badname", "start with a letter or digit, then letters/digits/dash/underscore"
	}
	// a category dir is not a project: /create bypasses the membership guard
	if s.cfg.Groups[proj] {
		return "badname", proj + " is a category"
	}
	// a root label, even of a down root, is not a flat project
	if s.configuredRootLabels()[strings.ToLower(proj)] {
		return "badname", proj + " is a root label"
	}
	path := s.projectDir(proj)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "failed", err.Error()
	}
	if err := os.Mkdir(path, 0o777); err != nil {
		if errors.Is(err, fs.ErrExist) { // an existing project, or a second tap racing the first
			return "exists", ""
		}
		return "failed", err.Error()
	}
	s.gitInit(path)
	s.st().git.invalidate() // a poll in between saw a folder that was no repo yet
	if err := os.WriteFile(filepath.Join(path, "CLAUDE.md"), []byte("# "+proj+"\n"), 0o666); err != nil {
		return "failed", err.Error()
	}
	return "created", ""
}
