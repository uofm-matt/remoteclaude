package main

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// Uploads of api/v1.yaml. An upload is known by (path, size_bytes, key). Its partial file sits
// next to the target and is named from digests of the target path and of all three values,
// never from the key, so the only state that must outlive the process is the file itself:
//
//	.rcu-<16 hex of the path>-<32 hex of path, size and key>.rcpart
//
// One partial exists per path; a PUT for another size or key of that path deletes the old one.
// Bytes only grow: a PUT must start at the bytes held. The newest PUT of a path takes over
// (a generation number per path), and an older one still reading its body stores nothing more.

const (
	partialMax    = 64 << 30 // all partials together; large files are the point, so not small
	partialMaxAge = 7 * 24 * time.Hour
	storedKeep    = 256
	chunkSize     = 64 << 10
	quotaTTL      = 10 * time.Second
)

// partialLimit is a variable so a test can lower it.
var partialLimit int64 = partialMax

type storedFile struct {
	id    string
	size  int64
	mtime int64
}

// pathLock serializes the writes of one path and holds its generation. It exists while a PUT
// of that path is open.
type pathLock struct {
	mu    sync.Mutex
	gen   uint64
	curID string
	refs  int
}

// uploadState is the per-Server memory: open PUTs and the recent finished uploads. The Server
// struct lives in main.go, so the state is kept here, keyed by the Server.
type uploadState struct {
	mu      sync.Mutex
	paths   map[string]*pathLock
	stored  map[string]*list.Element // upload id -> element of order
	order   *list.List               // front is the newest
	total   int64
	totalAt time.Time
}

var uploadStates sync.Map // *Server -> *uploadState

func (s *Server) uploads() *uploadState {
	if v, ok := uploadStates.Load(s); ok {
		return v.(*uploadState)
	}
	v, _ := uploadStates.LoadOrStore(s, &uploadState{
		paths: map[string]*pathLock{}, stored: map[string]*list.Element{}, order: list.New(),
	})
	return v.(*uploadState)
}

func (u *uploadState) acquire(key string) *pathLock {
	u.mu.Lock()
	defer u.mu.Unlock()
	p := u.paths[key]
	if p == nil {
		p = &pathLock{}
		u.paths[key] = p
	}
	p.refs++
	return p
}

func (u *uploadState) release(key string, p *pathLock) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if p.refs--; p.refs == 0 {
		delete(u.paths, key)
	}
}

func (u *uploadState) remember(f storedFile) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if el, ok := u.stored[f.id]; ok {
		u.order.Remove(el)
	}
	u.stored[f.id] = u.order.PushFront(f)
	for u.order.Len() > storedKeep {
		old := u.order.Remove(u.order.Back()).(storedFile)
		delete(u.stored, old.id)
	}
}

func (u *uploadState) lookup(id string) (storedFile, bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if el, ok := u.stored[id]; ok {
		return el.Value.(storedFile), true
	}
	return storedFile{}, false
}

// partialsTotal is the bytes of every .rcpart under share, from a walk at most quotaTTL old.
func (u *uploadState) partialsTotal(share string) int64 {
	u.mu.Lock()
	defer u.mu.Unlock()
	if time.Since(u.totalAt) < quotaTTL {
		return u.total
	}
	var n int64
	_ = filepath.WalkDir(share, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && isRcpart(d.Name()) {
			if fi, err := d.Info(); err == nil && fi.Mode().IsRegular() {
				n += fi.Size()
			}
		}
		return nil
	})
	u.total, u.totalAt = n, time.Now()
	return n
}

// grew keeps the cached total in step with bytes this process wrote.
func (u *uploadState) grew(n int64) {
	u.mu.Lock()
	u.total += n
	u.mu.Unlock()
}

func (u *uploadState) forgetTotal() {
	u.mu.Lock()
	u.totalAt = time.Time{}
	u.mu.Unlock()
}

// upload is one request's view of an upload.
type upload struct {
	names   []string
	target  string
	dir     string
	size    int64
	key     string
	pathKey string // 16 hex of the target path
	id      string // 32 hex of path, size and key
	offset  int64  // PUT only
}

func (up *upload) partialName() string { return ".rcu-" + up.pathKey + "-" + up.id + rcpartExt }
func (up *upload) partial() string     { return up.dir + "/" + up.partialName() }

func digest(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// number reads a query value of ASCII digits only.
func number(q url.Values, name string) (int64, bool) {
	vals := q[name]
	if len(vals) != 1 || vals[0] == "" || len(vals[0]) > 19 {
		return 0, false
	}
	for _, c := range vals[0] {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(vals[0], 10, 64)
	return n, err == nil
}

// parseUpload checks the parameters that need no disk. detail is "" when they are good.
func parseUpload(q url.Values, put bool) (up *upload, detail string) {
	names, bad := parseFilePath(q, false)
	if bad != "" {
		return nil, bad
	}
	size, ok := number(q, "size_bytes")
	if !ok || size < 1 {
		return nil, "size_bytes must be a whole number of 1 or more"
	}
	keys := q["key"]
	if len(keys) != 1 || keys[0] == "" || utf8.RuneCountInString(keys[0]) > 200 || !utf8.ValidString(keys[0]) {
		return nil, "key must be 1 to 200 characters"
	}
	up = &upload{names: names, size: size, key: keys[0]}
	if put {
		if up.offset, ok = number(q, "offset"); !ok {
			return nil, "offset must be a whole number of 0 or more"
		}
		if up.offset > size {
			return nil, "offset is past size_bytes"
		}
	}
	if len(names[len(names)-1]) > maxNameBytes {
		return nil, "the name is too long for the disk"
	}
	return up, ""
}

type refusal struct {
	code   int
	detail string
}

// locate settles every lasting refusal for an upload: where it goes, whether that place can
// take it, and whether there is room. discard deletes the partials of a path whose target is
// a folder, as a PUT must. It changes nothing otherwise.
func (s *Server) locate(up *upload, discard bool) *refusal {
	target, ok := s.shareLeaf(up.names)
	if !ok {
		return &refusal{404, "the folder to upload into does not exist"}
	}
	up.target, up.dir = target, filepath.Dir(target)
	up.pathKey = digest(target)[:16]
	up.id = digest(target, strconv.FormatInt(up.size, 10), up.key)[:32]
	for _, p := range []string{target, up.partial()} { // now, not after the last byte
		if _, err := os.Lstat(p); errors.Is(err, syscall.ENAMETOOLONG) {
			return &refusal{400, "the path is too long for the disk"}
		}
	}
	if s.targetIsFolder(target) {
		if discard {
			s.dropPartials(up, true)
		}
		return &refusal{400, "a folder has that name"}
	}
	if _, stored := s.uploadState(up); stored { // finished and untouched: nothing is needed now
		return nil
	}
	if err := syscall.Access(up.dir, 2|1); err != nil { // W_OK|X_OK
		return &refusal{507, "the folder cannot be written"}
	}
	own := s.pathPartials(up)
	need := up.size - own.held // what the file still needs on disk
	if free, ok := freeBytes(up.dir); ok && free+own.other < need {
		return &refusal{507, "there is not room for the rest of the file"}
	}
	if s.uploads().partialsTotal(s.cfg.Share)-own.all+up.size > partialLimit {
		return &refusal{507, "the partial uploads already take all the room they may"}
	}
	return nil
}

// targetIsFolder is true when a folder sits where the file goes. A link out of the share
// does not exist, so it never counts.
func (s *Server) targetIsFolder(target string) bool {
	fi, err := os.Lstat(target)
	if err != nil {
		return false
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		t, ok := s.linkInside(target)
		if !ok {
			return false
		}
		fi, err = os.Stat(t)
		return err == nil && fi.IsDir()
	}
	return fi.IsDir()
}

func freeBytes(dir string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, false
	}
	return int64(uint64(st.Bavail) * uint64(st.Bsize)), true
}

type ownPartials struct {
	held  int64 // bytes of this upload's partial, 0 when none or too old
	other int64 // bytes of this path's other partials, which a PUT deletes
	all   int64 // every partial of the path, stale ones too
}

// pathPartials sizes the partials of up's path in its folder.
func (s *Server) pathPartials(up *upload) ownPartials {
	var o ownPartials
	des, _ := os.ReadDir(up.dir)
	prefix := ".rcu-" + up.pathKey + "-"
	for _, de := range des {
		if !strings.HasPrefix(de.Name(), prefix) || !isRcpart(de.Name()) {
			continue
		}
		fi, err := de.Info()
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		o.all += fi.Size()
		if de.Name() == up.partialName() {
			if time.Since(fi.ModTime()) < partialMaxAge {
				o.held = fi.Size()
			}
			continue
		}
		o.other += fi.Size()
	}
	return o
}

// dropPartials deletes the other partials of up's path, and its own too when all is set.
func (s *Server) dropPartials(up *upload, all bool) {
	des, _ := os.ReadDir(up.dir)
	prefix := ".rcu-" + up.pathKey + "-"
	for _, de := range des {
		n := de.Name()
		if strings.HasPrefix(n, prefix) && isRcpart(n) && (all || n != up.partialName()) {
			_ = os.Remove(up.dir + "/" + n)
		}
	}
	s.uploads().forgetTotal()
}

// state is what GET reports: the bytes held, or the finished file's size with stored set.
func (s *Server) uploadState(up *upload) (received int64, stored bool) {
	if held := s.pathPartials(up).held; held > 0 {
		return held, false
	}
	if f, ok := s.uploads().lookup(up.id); ok {
		if fi, err := os.Lstat(up.target); err == nil && fi.Mode().IsRegular() && fi.Size() == f.size && fi.ModTime().UnixNano() == f.mtime {
			return f.size, true
		}
	}
	return 0, false
}

func (s *Server) v1GetUpload(w http.ResponseWriter, r *http.Request, q url.Values) {
	guardBody(w, r)
	if !s.onlyQuery(w, r, q, "path", "size_bytes", "key") {
		return
	}
	up, bad := parseUpload(q, false)
	if bad != "" {
		s.problem(w, r, 400, bad, false)
		return
	}
	if ref := s.locate(up, false); ref != nil {
		s.problem(w, r, ref.code, ref.detail, false)
		return
	}
	received, stored := s.uploadState(up)
	s.v1JSON(w, 200, map[string]any{"received": received, "stored": stored})
}

func (s *Server) v1PutUpload(w http.ResponseWriter, r *http.Request, q url.Values) {
	// every refusal here may leave the body unread, so each one closes the connection
	refuse := func(code int, detail string) { s.problem(w, r, code, detail, true) }
	if !s.onlyQuery(w, r, q, "path", "size_bytes", "key", "offset") {
		return
	}
	up, bad := parseUpload(q, true)
	if bad != "" {
		refuse(400, bad)
		return
	}
	if r.Header.Get("Content-Length") == "" || r.ContentLength < 0 {
		refuse(400, "Content-Length is required")
		return
	}
	if r.ContentLength > up.size-up.offset { // offset <= size, so this cannot overflow
		refuse(400, "the body would end past size_bytes")
		return
	}
	if ref := s.locate(up, true); ref != nil {
		refuse(ref.code, ref.detail)
		return
	}
	st := s.uploads()
	p := st.acquire(up.pathKey)
	defer st.release(up.pathKey, p)

	p.mu.Lock()
	p.gen++
	my := p.gen
	p.curID = up.id
	s.dropPartials(up, false)
	held, stored := s.uploadState(up)
	if up.offset != held {
		p.mu.Unlock()
		refuse(409, "offset is not the bytes held: ask with GET and go on from there")
		return
	}
	var f *os.File
	if !stored {
		var err error
		if f, err = os.OpenFile(up.partial(), os.O_RDWR|os.O_CREATE|syscall.O_NOFOLLOW, 0o666); err != nil {
			p.mu.Unlock()
			refuse(507, "the partial upload cannot be opened: "+errText(err))
			return
		}
		defer f.Close()
		if err := f.Truncate(up.offset); err != nil { // clears a partial too old to count
			p.mu.Unlock()
			refuse(507, "the partial upload cannot be opened: "+errText(err))
			return
		}
	}
	p.mu.Unlock()

	cur := up.offset
	rc := http.NewResponseController(w)
	buf := make([]byte, chunkSize)
	for remaining := r.ContentLength; remaining > 0; {
		_ = rc.SetReadDeadline(time.Now().Add(stallTimeout))
		n, rerr := r.Body.Read(buf[:min(int64(len(buf)), remaining)])
		if n > 0 {
			p.mu.Lock()
			if p.gen != my || p.curID != up.id {
				p.mu.Unlock()
				refuse(409, "a newer request took over this upload")
				return
			}
			_, werr := f.WriteAt(buf[:n], cur)
			p.mu.Unlock()
			if werr != nil {
				refuse(507, "the disk refused the write: "+errText(werr))
				return
			}
			st.grew(int64(n))
			cur += int64(n)
			remaining -= int64(n)
		}
		if rerr != nil && remaining > 0 {
			// what arrived is kept, but the exchange must not end as an empty 200
			panic(http.ErrAbortHandler)
		}
	}
	_ = rc.SetReadDeadline(time.Time{})

	if cur < up.size {
		s.v1JSON(w, 200, map[string]any{"received": cur, "stored": false})
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.gen != my || p.curID != up.id {
		refuse(409, "a newer request took over this upload")
		return
	}
	if !stored {
		if ref := s.finish(up, f); ref != nil {
			refuse(ref.code, ref.detail)
			return
		}
	}
	s.v1JSON(w, 200, map[string]any{"received": up.size, "stored": true})
}

// finish moves the whole partial over the target in one rename and remembers the upload.
func (s *Server) finish(up *upload, f *os.File) *refusal {
	if s.targetIsFolder(up.target) {
		s.dropPartials(up, true)
		return &refusal{400, "a folder has that name"}
	}
	if fi, err := f.Stat(); err != nil || fi.Size() != up.size {
		return &refusal{409, "the partial upload is not the declared size"}
	}
	if err := f.Sync(); err != nil {
		return &refusal{507, "the disk refused the write: " + errText(err)}
	}
	if err := os.Rename(up.partial(), up.target); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return &refusal{409, "the partial upload was replaced"}
		}
		return &refusal{507, "the file cannot be put in place: " + errText(err)}
	}
	s.uploads().forgetTotal()
	logEvent("upload", strings.Join(up.names, "/"), "ok")
	if fi, err := os.Lstat(up.target); err == nil { // stored whether or not this works
		s.uploads().remember(storedFile{up.id, fi.Size(), fi.ModTime().UnixNano()})
	}
	return nil
}

// errText is the system's words without the path, which the client already knows.
func errText(err error) string {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		err = le.Err
	}
	return err.Error()
}
