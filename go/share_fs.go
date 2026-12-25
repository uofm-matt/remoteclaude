package main

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	rcpartTTL   = 6 * time.Hour // abandoned .rcpart uploads (no writes in this long) get swept
	sweepEvery  = 30 * time.Minute
	finishedMax = 256
	rcpartExt   = ".rcpart"
)

func isRcpart(name string) bool {
	return len(name) >= len(rcpartExt) && strings.EqualFold(name[len(name)-len(rcpartExt):], rcpartExt)
}

func (s *Server) withinShare(p string) bool {
	return p == s.cfg.Share || strings.HasPrefix(p, s.cfg.Share+"/")
}

// resolvePath is os.path.realpath in its non-strict form: '..' and symlinks are resolved
// component by component, and a component that does not exist is kept as written. ok is
// false for a symlink loop.
func resolvePath(p string) (string, bool) {
	comps := strings.Split(p, "/")
	var res []string
	links := 0
	for len(comps) > 0 {
		c := comps[0]
		comps = comps[1:]
		switch c {
		case "", ".":
			continue
		case "..":
			if len(res) > 0 {
				res = res[:len(res)-1]
			}
			continue
		}
		cand := "/" + strings.Join(append(res[:len(res):len(res)], c), "/")
		fi, err := os.Lstat(cand)
		if err != nil || fi.Mode()&fs.ModeSymlink == 0 {
			res = append(res, c)
			continue
		}
		if links++; links > 40 {
			return "", false
		}
		t, err := os.Readlink(cand)
		if err != nil {
			res = append(res, c)
			continue
		}
		if strings.HasPrefix(t, "/") {
			res = nil
		}
		comps = append(strings.Split(t, "/"), comps...)
	}
	return "/" + strings.Join(res, "/"), true
}

// shareTarget resolves a decoded /files remainder to a real path confined to the share,
// or "" if it is not inside it. A symlink pointing outside lands outside after resolving.
func (s *Server) shareTarget(rel string) string {
	if strings.ContainsRune(rel, 0) {
		return ""
	}
	target, ok := resolvePath(s.cfg.Share + "/" + strings.TrimLeft(rel, "/"))
	if !ok || !s.withinShare(target) {
		return ""
	}
	return target
}

// partPaths gives the (target, tmp) of a write, both confined, or ("", ""). The temp is
// keyed by the client's X-Rc-Id so a stale partial of another file with the same name
// resolves to a different temp instead of being merged into.
func (s *Server) partPaths(rel, rid string) (string, string) {
	target := s.shareTarget(rel)
	if target == "" || target == s.cfg.Share || isDir(target) {
		return "", ""
	}
	tmp := target + rcpartExt
	if rid != "" {
		sum := sha1.Sum([]byte(rid))
		tmp = target + "." + hex.EncodeToString(sum[:])[:12] + rcpartExt
	}
	if fi, err := os.Lstat(tmp); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		return "", ""
	}
	return target, tmp
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// openTemp opens the upload temp read-write, creating it. O_NOFOLLOW refuses a symlink
// that appeared after partPaths looked.
func openTemp(tmp string) (*os.File, error) {
	return os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o666)
}

func haveBytes(tmp string) int64 {
	if fi, err := os.Stat(tmp); err == nil && fi.Mode().IsRegular() {
		return fi.Size()
	}
	return 0
}

type finishedUpload struct {
	tmp   string
	size  int64
	mtime int64
}

// finished maps a target to its latest finalized upload, newest finishedMax kept. In
// memory: losing it on restart only costs a re-send.
var finished = struct {
	sync.Mutex
	m     map[string]finishedUpload
	order []string
}{m: map[string]finishedUpload{}}

// finalizeUpload renames a complete temp into place and remembers what it became. When that
// fails the temp gives up its last byte: HEAD reports its size, and a client that finds every
// byte there takes the file as stored. One byte short, it sends that and the rename runs again.
func finalizeUpload(tmp, target string) error {
	if err := os.Rename(tmp, target); err != nil {
		// O_NOFOLLOW: by now the name may be a link to a file outside the share
		if f, openErr := os.OpenFile(tmp, os.O_WRONLY|syscall.O_NOFOLLOW, 0); openErr == nil {
			if fi, statErr := f.Stat(); statErr == nil && fi.Size() > 0 {
				_ = f.Truncate(fi.Size() - 1)
			}
			_ = f.Close()
		}
		return err
	}
	if tmp == target+rcpartExt { // without an X-Rc-Id the key is only the name
		return nil
	}
	fi, err := os.Stat(target)
	if err != nil { // the upload is stored whether or not this works
		return nil
	}
	finished.Lock()
	defer finished.Unlock()
	if _, ok := finished.m[target]; ok {
		for i, k := range finished.order {
			if k == target {
				finished.order = append(finished.order[:i], finished.order[i+1:]...)
				break
			}
		}
	}
	finished.m[target] = finishedUpload{tmp, fi.Size(), fi.ModTime().UnixNano()}
	finished.order = append(finished.order, target)
	for len(finished.order) > finishedMax {
		delete(finished.m, finished.order[0])
		finished.order = finished.order[1:]
	}
	return nil
}

// resumeOffset is what HEAD reports. A client that lost the last reply finds no temp, and
// answering 0 would resend the whole file, so a finalized upload reads as complete for as
// long as the file it became is untouched.
func resumeOffset(tmp, target string) int64 {
	if isFile(tmp) {
		return haveBytes(tmp)
	}
	finished.Lock()
	done, ok := finished.m[target]
	finished.Unlock()
	if !ok || done.tmp != tmp {
		return 0
	}
	fi, err := os.Stat(target)
	if err != nil || fi.Size() != done.size || fi.ModTime().UnixNano() != done.mtime {
		return 0
	}
	return done.size
}

// sweepRcparts removes .rcpart temps under share not written for rcpartTTL. Keyed on mtime,
// so an upload that is still writing is never swept.
func sweepRcparts(share string) int {
	cutoff := time.Now().Add(-rcpartTTL)
	n := 0
	_ = filepath.WalkDir(share, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !isRcpart(d.Name()) {
			return nil
		}
		if fi, err := os.Stat(p); err == nil && fi.ModTime().Before(cutoff) {
			if err := os.Remove(p); err == nil || errors.Is(err, fs.ErrNotExist) {
				n++
			}
		}
		return nil
	})
	return n
}

func sweepLoop(share string) {
	for {
		if n := sweepRcparts(share); n > 0 {
			logEvent("sweep", "rcparts", itoa(n))
		}
		time.Sleep(sweepEvery)
	}
}

// pyQuote is urllib.parse.quote: everything but letters, digits and _.-~/ is %XX.
func pyQuote(s string) string {
	const hexd = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("_.-~/", c) >= 0 {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexd[c>>4])
			b.WriteByte(hexd[c&15])
		}
	}
	return b.String()
}

func unquoteLoose(s string) string {
	if u, err := url.PathUnescape(s); err == nil {
		return u
	}
	return s
}
