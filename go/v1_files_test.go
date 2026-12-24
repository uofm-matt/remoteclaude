package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

type world struct {
	t       *testing.T
	share   string
	outside string
	s       *Server
}

func newWorld(t *testing.T) *world {
	t.Helper()
	root, _ := filepath.EvalSymlinks(t.TempDir())
	w := &world{t: t, share: filepath.Join(root, "share"), outside: filepath.Join(root, "outside")}
	for _, d := range []string{w.share, w.outside, filepath.Join(w.share, "sub")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w.s = &Server{cfg: &Config{Share: w.share}}
	return w
}

// restart is a fresh Server on the same share, as after a process restart.
func (w *world) restart() { w.s = &Server{cfg: &Config{Share: w.share}} }

func (w *world) write(rel, body string) string {
	w.t.Helper()
	p := filepath.Join(w.share, rel)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		w.t.Fatal(err)
	}
	return p
}

func (w *world) link(target, rel string) {
	w.t.Helper()
	if err := os.Symlink(target, filepath.Join(w.share, rel)); err != nil {
		w.t.Fatal(err)
	}
}

type reply struct {
	code int
	h    http.Header
	body []byte
}

func (w *world) do(method, route string, q url.Values, body io.Reader, length int64) reply {
	w.t.Helper()
	r := httptest.NewRequest(method, "/api/v1"+route+"?"+q.Encode(), body)
	if length >= 0 && body != nil {
		r.ContentLength = length
		r.Header.Set("Content-Length", strconv.FormatInt(length, 10))
	}
	rec := httptest.NewRecorder()
	h := v1Routes[method+" "+route]
	h(w.s, rec, r, r.URL.Query())
	res := rec.Result()
	b, _ := io.ReadAll(res.Body)
	return reply{res.StatusCode, res.Header, b}
}

func (w *world) get(route string, kv ...string) reply {
	return w.do("GET", route, pairs(kv), nil, -1)
}

func pairs(kv []string) url.Values {
	q := url.Values{}
	for i := 0; i+1 < len(kv); i += 2 {
		q.Add(kv[i], kv[i+1])
	}
	return q
}

func (r reply) json(t *testing.T) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(r.body, &m); err != nil {
		t.Fatalf("not JSON (%d): %q", r.code, r.body)
	}
	return m
}

func (r reply) wantProblem(t *testing.T, code int) {
	t.Helper()
	if r.code != code {
		t.Fatalf("status %d, want %d: %s", r.code, code, r.body)
	}
	if code >= 400 {
		if ct := r.h.Get("Content-Type"); ct != "application/problem+json" {
			t.Errorf("type %q", ct)
		}
		if d, _ := r.json(t)["detail"].(string); d == "" {
			t.Errorf("no detail in %s", r.body)
		}
	}
}

func notRoot(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores permissions")
	}
}

func TestPathParameterRefusals(t *testing.T) {
	w := newWorld(t)
	w.write("a.txt", "x")
	long := strings.Repeat("a/", 2100) + "a"
	for _, p := range []string{
		"", "/a", "a/", "a//b", "./a.txt", "sub/../a.txt", "..", ".", "sub/.", "x.rcpart", "x.RCPART",
		"x.RcPart", "sub.rCpArT/y", "a\x00b", "\xff", long, strings.Repeat("é", 4097),
	} {
		for _, route := range []string{"/file", "/upload"} {
			kv := []string{"path", p, "size_bytes", "1", "key", "k"}
			w.get(route, kv...).wantProblem(t, 400)
		}
		if p != "" {
			w.get("/folder", "path", p).wantProblem(t, 400)
			w.do("DELETE", "/file", pairs([]string{"path", p}), nil, -1).wantProblem(t, 400)
		}
	}
	w.get("/file", "path", "a.txt", "path", "b").wantProblem(t, 400)
	w.get("/file", "path", "a.txt", "extra", "1").wantProblem(t, 400)
	w.get("/file").wantProblem(t, 400)
}

func TestFolderListing(t *testing.T) {
	w := newWorld(t)
	w.write("a.txt", "hello")
	w.write("b.rcpart", "partial")
	w.write("B.RCPART", "partial")
	w.write(".rcu-0-0.rcpart", "partial")
	w.write("sub/inner.txt", "i")
	w.link(w.outside, "out")
	w.link("sub", "inlink")
	w.link("a.txt", "filelink")
	w.link("nowhere", "dangling")
	w.link("b.rcpart", "topartial")
	w.write("../outside/secret", "s")
	w.link(filepath.Join(w.outside, "secret"), "secretlink")
	if err := syscall.Mkfifo(filepath.Join(w.share, "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(w.share, "bad\xffname"), nil, 0o644); err != nil {
		t.Log("filesystem refuses non-UTF-8 names; that case is not tried:", err)
	}
	r := w.get("/folder")
	if r.code != 200 || r.h.Get("Content-Type") != "application/json" {
		t.Fatalf("%d %v %s", r.code, r.h, r.body)
	}
	m := r.json(t)
	if _, has := m["truncated"]; has {
		t.Errorf("truncated present: %s", r.body)
	}
	got := map[string]map[string]any{}
	for _, it := range m["items"].([]any) {
		e := it.(map[string]any)
		got[e["name"].(string)] = e
		if _, err := time.Parse(time.RFC3339, e["modified_at"].(string)); err != nil || !strings.HasSuffix(e["modified_at"].(string), "Z") {
			t.Errorf("modified_at %v", e["modified_at"])
		}
		if e["is_folder"] == true {
			if _, has := e["size_bytes"]; has {
				t.Errorf("folder with size: %v", e)
			}
		}
	}
	want := map[string]bool{"a.txt": false, "sub": true, "inlink": true, "filelink": false}
	if len(got) != len(want) {
		t.Errorf("names %v", got)
	}
	for n, folder := range want {
		e := got[n]
		if e == nil || e["is_folder"] != folder {
			t.Errorf("%s: %v", n, e)
		}
	}
	if got["a.txt"]["size_bytes"] != float64(5) || got["filelink"]["size_bytes"] != float64(5) {
		t.Errorf("sizes %v %v", got["a.txt"], got["filelink"])
	}
	in := w.get("/folder", "path", "sub").json(t)["items"].([]any)
	if len(in) != 1 || in[0].(map[string]any)["name"] != "inner.txt" {
		t.Errorf("sub: %v", in)
	}
	if empty := w.get("/folder", "path", "inlink"); empty.code != 200 {
		t.Errorf("a link to a folder inside lists: %d", empty.code)
	}
}

func TestFolderEmptyIsArrayAndRefusals(t *testing.T) {
	w := newWorld(t)
	w.write("a.txt", "x")
	w.link(w.outside, "out")
	w.link("nowhere", "dangling")
	if r := w.get("/folder", "path", "sub"); !strings.Contains(string(r.body), `"items":[]`) {
		t.Errorf("%s", r.body)
	}
	for _, p := range []string{"missing", "a.txt", "out", "out/x", "dangling", "sub/nope"} {
		w.get("/folder", "path", p).wantProblem(t, 404)
	}
	notRoot(t)
	locked := filepath.Join(w.share, "locked")
	_ = os.Mkdir(locked, 0o755)
	_ = os.Chmod(locked, 0)
	defer os.Chmod(locked, 0o755)
	w.get("/folder", "path", "locked").wantProblem(t, 403)
}

func TestFolderTruncates(t *testing.T) {
	w := newWorld(t)
	old := folderLimit
	folderLimit = 300
	defer func() { folderLimit = old }()
	for i := 0; i < 301; i++ {
		w.write(fmt.Sprintf("sub/f%03d", i), "x")
	}
	w.write("sub/x.rcpart", "hidden")
	m := w.get("/folder", "path", "sub").json(t)
	if len(m["items"].([]any)) != 300 || m["truncated"] != true {
		t.Errorf("%d items, truncated %v", len(m["items"].([]any)), m["truncated"])
	}
	_ = os.Remove(filepath.Join(w.share, "sub/f300"))
	m = w.get("/folder", "path", "sub").json(t)
	if len(m["items"].([]any)) != 300 || m["truncated"] != nil {
		t.Errorf("exactly the limit is not truncated: %v", m["truncated"])
	}
}

func TestDownload(t *testing.T) {
	w := newWorld(t)
	w.write("a b é.txt", "hello")
	w.write("sub/x", "in")
	w.write("p.rcpart", "partial")
	w.write("../outside/secret", "s")
	w.link(filepath.Join(w.outside, "secret"), "secretlink")
	w.link(w.outside, "out")
	w.link("sub/x", "inlink")
	w.link("p.rcpart", "topartial")
	w.link("sub", "sublink")
	r := w.get("/file", "path", "a b é.txt")
	if r.code != 200 || string(r.body) != "hello" {
		t.Fatalf("%d %q", r.code, r.body)
	}
	if got := r.h.Get("Content-Type"); got != "application/octet-stream" {
		t.Errorf("type %q", got)
	}
	if got := r.h.Get("Content-Length"); got != "5" {
		t.Errorf("length %q", got)
	}
	if got := r.h.Get("Content-Disposition"); got != "attachment; filename*=UTF-8''a%20b%20%C3%A9.txt" {
		t.Errorf("disposition %q", got)
	}
	if _, err := http.ParseTime(r.h.Get("Last-Modified")); err != nil {
		t.Errorf("last-modified %q", r.h.Get("Last-Modified"))
	}
	if r := w.get("/file", "path", "inlink"); r.code != 200 || string(r.body) != "in" {
		t.Errorf("inside link: %d %q", r.code, r.body)
	}
	if r := w.get("/file", "path", "sublink/x"); r.code != 200 {
		t.Errorf("through a folder link: %d", r.code)
	}
	for _, p := range []string{"sub", "missing", "secretlink", "out/secret", "topartial", "sub/nope/x", "a b é.txt/x", strings.Repeat("n", 300)} {
		w.get("/file", "path", p).wantProblem(t, 404)
	}
	notRoot(t)
	p := w.write("locked", "x")
	_ = os.Chmod(p, 0)
	w.get("/file", "path", "locked").wantProblem(t, 403)
}

func TestDelete(t *testing.T) {
	w := newWorld(t)
	w.write("a.txt", "x")
	w.write("sub/in", "x")
	w.write("../outside/secret", "s")
	w.write("p.rcpart", "partial")
	w.link(filepath.Join(w.outside, "secret"), "secretlink")
	w.link(w.outside, "out")
	w.link("sub/in", "inlink")
	w.link("sub", "sublink")
	w.link("p.rcpart", "topartial")
	del := func(p string) reply { return w.do("DELETE", "/file", pairs([]string{"path", p}), nil, -1) }
	for _, p := range []string{"sub", "missing", "secretlink", "out/secret", "sublink", "topartial", "sub/zz/y"} {
		del(p).wantProblem(t, 404)
	}
	for _, p := range []string{filepath.Join(w.outside, "secret"), filepath.Join(w.share, "sub/in"), filepath.Join(w.share, "p.rcpart")} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("%s was touched: %v", p, err)
		}
	}
	if r := del("a.txt"); r.code != 204 || len(r.body) != 0 {
		t.Errorf("%d %q", r.code, r.body)
	}
	del("a.txt").wantProblem(t, 404)
	if r := del("inlink"); r.code != 204 {
		t.Errorf("link delete %d", r.code)
	}
	if _, err := os.Lstat(filepath.Join(w.share, "inlink")); err == nil {
		t.Error("link remains")
	}
	if _, err := os.Stat(filepath.Join(w.share, "sub/in")); err != nil {
		t.Error("the link's target was deleted")
	}
	if r := del("sub/in"); r.code != 204 {
		t.Errorf("%d", r.code)
	}
	notRoot(t)
	w.write("sub/kept", "x")
	_ = os.Chmod(filepath.Join(w.share, "sub"), 0o555)
	defer os.Chmod(filepath.Join(w.share, "sub"), 0o755)
	del("sub/kept").wantProblem(t, 403)
}

// ---- uploads ----

func (w *world) upGet(path string, size int, key string) reply {
	return w.get("/upload", "path", path, "size_bytes", strconv.Itoa(size), "key", key)
}

func (w *world) upPut(path string, size int, key string, offset int, body string) reply {
	q := pairs([]string{"path", path, "size_bytes", strconv.Itoa(size), "key", key, "offset", strconv.Itoa(offset)})
	return w.do("PUT", "/upload", q, strings.NewReader(body), int64(len(body)))
}

func (r reply) state(t *testing.T) (int, bool) {
	t.Helper()
	if r.code != 200 {
		t.Fatalf("status %d: %s", r.code, r.body)
	}
	m := r.json(t)
	return int(m["received"].(float64)), m["stored"].(bool)
}

func (w *world) partials() []string {
	var out []string
	_ = filepath.WalkDir(w.share, func(p string, d os.DirEntry, err error) error {
		if err == nil && isRcpart(d.Name()) {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestUploadInPartsAndResumeAcrossRestart(t *testing.T) {
	w := newWorld(t)
	if n, st := w.upGet("sub/f.bin", 10, "k1").state(t); n != 0 || st {
		t.Fatalf("new upload: %d %v", n, st)
	}
	if n, st := w.upPut("sub/f.bin", 10, "k1", 0, "0123").state(t); n != 4 || st {
		t.Fatalf("first part: %d %v", n, st)
	}
	parts := w.partials()
	if len(parts) != 1 || filepath.Dir(parts[0]) != filepath.Join(w.share, "sub") || strings.Contains(parts[0], "k1") || strings.Contains(parts[0], "f.bin") {
		t.Fatalf("partials %v", parts)
	}
	w.restart()
	if n, st := w.upGet("sub/f.bin", 10, "k1").state(t); n != 4 || st {
		t.Fatalf("after restart: %d %v", n, st)
	}
	w.upPut("sub/f.bin", 10, "k1", 0, "0123").wantProblem(t, 409)
	w.upPut("sub/f.bin", 10, "k1", 6, "x").wantProblem(t, 409)
	if n, st := w.upPut("sub/f.bin", 10, "k1", 4, "456789").state(t); n != 10 || !st {
		t.Fatalf("last part: %d %v", n, st)
	}
	if b, _ := os.ReadFile(filepath.Join(w.share, "sub/f.bin")); string(b) != "0123456789" {
		t.Errorf("file %q", b)
	}
	if p := w.partials(); len(p) != 0 {
		t.Errorf("partials left: %v", p)
	}
	if n, st := w.upGet("sub/f.bin", 10, "k1").state(t); n != 10 || !st {
		t.Errorf("stored: %d %v", n, st)
	}
	if n, st := w.upPut("sub/f.bin", 10, "k1", 10, "").state(t); n != 10 || !st {
		t.Errorf("empty PUT of a stored upload: %d %v", n, st)
	}
	w.upPut("sub/f.bin", 10, "k1", 0, "0123456789").wantProblem(t, 409)
	// a restart forgets stored, which the contract allows
	w.restart()
	if n, st := w.upGet("sub/f.bin", 10, "k1").state(t); n != 0 || st {
		t.Errorf("after restart: %d %v", n, st)
	}
	// touching the file ends stored
	w2 := newWorld(t)
	w2.upPut("f", 3, "k", 0, "abc")
	time.Sleep(5 * time.Millisecond)
	w2.write("f", "xyz")
	if n, st := w2.upGet("f", 3, "k").state(t); n != 0 || st {
		t.Errorf("touched file: %d %v", n, st)
	}
}

func TestUploadNewSizeOrKeyReplacesPartial(t *testing.T) {
	w := newWorld(t)
	w.upPut("f", 10, "k1", 0, "0123")
	w.upPut("f", 10, "k2", 0, "ab")
	if p := w.partials(); len(p) != 1 {
		t.Fatalf("partials %v", p)
	}
	if n, _ := w.upGet("f", 10, "k1").state(t); n != 0 {
		t.Errorf("k1 held %d", n)
	}
	if n, _ := w.upGet("f", 10, "k2").state(t); n != 2 {
		t.Errorf("k2 held %d", n)
	}
	w.upPut("f", 11, "k2", 0, "z")
	if p := w.partials(); len(p) != 1 {
		t.Fatalf("partials %v", p)
	}
	if n, _ := w.upGet("f", 10, "k2").state(t); n != 0 {
		t.Errorf("old size held %d", n)
	}
	w.upPut("g", 5, "k", 0, "12")
	if p := w.partials(); len(p) != 2 {
		t.Errorf("one partial per path: %v", p)
	}
}

func TestUploadKeyIsDataOnly(t *testing.T) {
	w := newWorld(t)
	key := "../../x\x01 %2e/é\"'`"
	w.upPut("f", 3, key, 0, "ab")
	for _, p := range w.partials() {
		if filepath.Dir(p) != w.share {
			t.Errorf("escaped: %s", p)
		}
	}
	if n, _ := w.upGet("f", 3, key).state(t); n != 2 {
		t.Errorf("held %d", n)
	}
}

func TestUploadRefusals(t *testing.T) {
	w := newWorld(t)
	_ = os.Mkdir(filepath.Join(w.share, "dir"), 0o755)
	w.write("file", "x")
	w.link(w.outside, "out")
	long := strings.Repeat("n", 256)
	for _, tc := range []struct {
		path string
		size int
		code int
	}{
		{long, 5, 400}, {"dir", 5, 400}, {"nofolder/f", 5, 404}, {"file/f", 5, 404}, {"out/f", 5, 404},
		{"a.rcpart", 5, 400}, {"f", 0, 400},
	} {
		w.upGet(tc.path, tc.size, "k").wantProblem(t, tc.code)
	}
	w.get("/upload", "path", "f", "size_bytes", "5").wantProblem(t, 400)
	w.get("/upload", "path", "f", "key", "k").wantProblem(t, 400)
	for _, sz := range []string{"-1", "1.5", " 5", "0x5", "99999999999999999999", "+5", ""} {
		w.get("/upload", "path", "f", "size_bytes", sz, "key", "k").wantProblem(t, 400)
	}
	w.get("/upload", "path", "f", "size_bytes", "5", "key", strings.Repeat("k", 201)).wantProblem(t, 400)
	w.get("/upload", "path", "f", "size_bytes", "5", "key", "").wantProblem(t, 400)
	if p := w.partials(); len(p) != 0 {
		t.Errorf("GET made a partial: %v", p)
	}
}

func TestUploadHugeSizeIsNoRoom(t *testing.T) {
	w := newWorld(t)
	w.upGet("f", 1<<62, "k").wantProblem(t, 507)
	w.upPut("f", 1<<62, "k", 0, "x").wantProblem(t, 507)
	if p := w.partials(); len(p) != 0 {
		t.Errorf("partials %v", p)
	}
}

func TestUploadPartialLimit(t *testing.T) {
	w := newWorld(t)
	old := partialLimit
	partialLimit = 10
	defer func() { partialLimit = old }()
	w.upPut("a", 8, "k", 0, "12345")
	w.upGet("b", 6, "k").wantProblem(t, 507)
	w.upPut("b", 6, "k", 0, "123").wantProblem(t, 507)
	if n, _ := w.upGet("a", 8, "k").state(t); n != 5 {
		t.Errorf("a lost bytes: %d", n)
	}
	w.upGet("b", 5, "k").state(t)
}

func TestUploadFolderWhereFileGoes(t *testing.T) {
	w := newWorld(t)
	w.upPut("x", 5, "k", 0, "12")
	if err := os.Mkdir(filepath.Join(w.share, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	w.upGet("x", 5, "k").wantProblem(t, 400)
	if len(w.partials()) != 1 {
		t.Error("GET must not discard")
	}
	w.upPut("x", 5, "k", 2, "345").wantProblem(t, 400)
	if p := w.partials(); len(p) != 0 {
		t.Errorf("PUT must discard: %v", p)
	}
	w.link("sub", "sublink")
	w.upGet("sublink", 5, "k").wantProblem(t, 400)
}

func TestUploadBodyRules(t *testing.T) {
	w := newWorld(t)
	w.upPut("f", 5, "k", 0, "123456").wantProblem(t, 400)
	w.upPut("f", 5, "k", 3, "123").wantProblem(t, 400)
	w.get("/upload", "path", "f", "size_bytes", "5", "key", "k", "offset", "9") // GET with offset is unknown: 400
	w.upPut("f", 5, "k", 6, "").wantProblem(t, 400)
	q := pairs([]string{"path", "f", "size_bytes", "5", "key", "k", "offset", "0"})
	w.do("PUT", "/upload", q, strings.NewReader("12"), -1).wantProblem(t, 400) // no Content-Length
	for _, off := range []string{"-1", "x", "", "1.0"} {
		q.Set("offset", off)
		w.do("PUT", "/upload", q, strings.NewReader("1"), 1).wantProblem(t, 400)
	}
	q.Del("offset")
	w.do("PUT", "/upload", q, strings.NewReader("1"), 1).wantProblem(t, 400)
	if p := w.partials(); len(p) != 0 {
		t.Errorf("a refused PUT stored: %v", p)
	}
	if n, st := w.upPut("f", 5, "k", 0, "").state(t); n != 0 || st {
		t.Errorf("empty body: %d %v", n, st)
	}
}

func TestUploadReplacesLinkAndFile(t *testing.T) {
	w := newWorld(t)
	w.write("old", "OLD")
	w.write("../outside/secret", "s")
	w.link(filepath.Join(w.outside, "secret"), "outlink")
	w.link("old", "inlink")
	w.upPut("old", 3, "k", 0, "new")
	if b, _ := os.ReadFile(filepath.Join(w.share, "old")); string(b) != "new" {
		t.Errorf("%q", b)
	}
	w.upPut("outlink", 3, "k", 0, "abc")
	if b, _ := os.ReadFile(filepath.Join(w.outside, "secret")); string(b) != "s" {
		t.Errorf("wrote through a link out of the share: %q", b)
	}
	if fi, err := os.Lstat(filepath.Join(w.share, "outlink")); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("link not replaced: %v", err)
	}
	w.upPut("inlink", 3, "k", 0, "xyz")
	if fi, err := os.Lstat(filepath.Join(w.share, "inlink")); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("inside link acts on itself: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(w.share, "old")); string(b) != "new" {
		t.Errorf("link target changed: %q", b)
	}
}

func TestUploadUnwritableFolder(t *testing.T) {
	notRoot(t)
	w := newWorld(t)
	dir := filepath.Join(w.share, "sub")
	_ = os.Chmod(dir, 0o555)
	defer os.Chmod(dir, 0o755)
	w.upGet("sub/f", 3, "k").wantProblem(t, 507)
	w.upPut("sub/f", 3, "k", 0, "abc").wantProblem(t, 507)
}

func TestUploadStoredRecentLimit(t *testing.T) {
	w := newWorld(t)
	for i := 0; i < storedKeep+5; i++ {
		w.upPut(fmt.Sprintf("f%d", i), 1, "k", 0, "x")
	}
	if _, st := w.upGet("f"+strconv.Itoa(storedKeep+4), 1, "k").state(t); !st {
		t.Error("newest not stored")
	}
	if n, st := w.upGet("f0", 1, "k").state(t); n != 0 || st {
		t.Errorf("oldest still remembered: %d %v", n, st)
	}
}

func TestUploadStalePartialIsDropped(t *testing.T) {
	w := newWorld(t)
	w.upPut("f", 6, "k", 0, "abc")
	part := w.partials()[0]
	old := time.Now().Add(-partialMaxAge - time.Hour)
	_ = os.Chtimes(part, old, old)
	if n, _ := w.upGet("f", 6, "k").state(t); n != 0 {
		t.Fatalf("a partial over 7 days old still counts: %d", n)
	}
	if n, _ := w.upPut("f", 6, "k", 0, "xy").state(t); n != 2 {
		t.Fatalf("restart: %d", n)
	}
	if b, _ := os.ReadFile(w.partials()[0]); string(b) != "xy" {
		t.Errorf("stale bytes kept: %q", b)
	}
}

func TestUploadNewerPutTakesOver(t *testing.T) {
	w := newWorld(t)
	pr, pw := io.Pipe()
	q := pairs([]string{"path", "f", "size_bytes", "10", "key", "k", "offset", "0"})
	r := httptest.NewRequest("PUT", "/api/v1/upload?"+q.Encode(), pr)
	r.ContentLength = 10
	r.Header.Set("Content-Length", "10")
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		w.s.v1PutUpload(rec, r, r.URL.Query())
		close(done)
	}()
	_, _ = pw.Write([]byte("abc"))
	for i := 0; ; i++ {
		if n, _ := w.upGet("f", 10, "k").state(t); n == 3 {
			break
		}
		if i > 500 {
			t.Fatal("first bytes never landed")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// the newer PUT gets the 409 (offset 0 is wrong) and still takes over
	w.upPut("f", 10, "k", 0, "zz").wantProblem(t, 409)
	go pw.Write([]byte("defg"))
	<-done
	if rec.Code != 409 {
		t.Errorf("the older PUT got %d: %s", rec.Code, rec.Body)
	}
	if n, _ := w.upGet("f", 10, "k").state(t); n != 3 {
		t.Errorf("the older PUT stored more: %d", n)
	}
	if n, st := w.upPut("f", 10, "k", 3, "defghij").state(t); n != 10 || !st {
		t.Errorf("%d %v", n, st)
	}
	if b, _ := os.ReadFile(filepath.Join(w.share, "f")); string(b) != "abcdefghij" {
		t.Errorf("%q", b)
	}
}

// A real connection: the refusal of a large body must arrive whole, and the next request must
// not read leftover body bytes.
func TestUploadRefusalWhileLargeBodyArrives(t *testing.T) {
	w := newWorld(t)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.s.v1PutUpload(rw, r, r.URL.Query())
	}))
	defer srv.Close()
	big := bytes.Repeat([]byte("x"), 20<<20)
	for _, tc := range []struct {
		path string
		code int
	}{{"nofolder/f", 404}, {strings.Repeat("n", 300), 400}} {
		u := srv.URL + "/api/v1/upload?" + pairs([]string{"path", tc.path, "size_bytes", strconv.Itoa(len(big)), "key", "k", "offset", "0"}).Encode()
		req, _ := http.NewRequest("PUT", u, bytes.NewReader(big))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", tc.path[:5], err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tc.code || !strings.Contains(string(b), "detail") {
			t.Errorf("%d %s", resp.StatusCode, b)
		}
		if !resp.Close {
			t.Error("connection not closed")
		}
	}
	u := srv.URL + "/api/v1/upload?" + pairs([]string{"path", "ok", "size_bytes", "3", "key", "k", "offset", "0"}).Encode()
	req, _ := http.NewRequest("PUT", u, strings.NewReader("abc"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"stored":true`) {
		t.Errorf("real PUT: %d %s", resp.StatusCode, b)
	}
}

func TestUploadChunkedIsRefused(t *testing.T) {
	w := newWorld(t)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.s.v1PutUpload(rw, r, r.URL.Query())
	}))
	defer srv.Close()
	u := srv.URL + "/api/v1/upload?" + pairs([]string{"path", "f", "size_bytes", "3", "key", "k", "offset", "0"}).Encode()
	req, _ := http.NewRequest("PUT", u, io.NopCloser(strings.NewReader("abc"))) // unknown length: chunked
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Errorf("%d", resp.StatusCode)
	}
}

func TestDownloadOverRealConnection(t *testing.T) {
	w := newWorld(t)
	data := bytes.Repeat([]byte("0123456789"), 100000)
	w.write("big", string(data))
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.s.v1Download(rw, r, r.URL.Query())
	}))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/v1/file?path=big")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.ContentLength != int64(len(data)) || !bytes.Equal(b, data) {
		t.Errorf("%d bytes of %d", len(b), len(data))
	}
}
