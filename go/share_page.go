package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// filesPage is produced by gen_assets.py from rc_files_page.py.
//
//go:embed assets/files_page.html
var filesPage string

func itoa(n int) string { return strconv.Itoa(n) }

var htmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#x27;")

func htmlEscape(s string) string { return htmlEscaper.Replace(s) }

// jsLiteral is JSON for a <script> body; '<' is escaped so '</script>' cannot break out.
func jsLiteral(v any) string {
	b, _ := json.Marshal(v)
	return strings.ReplaceAll(string(b), "<", `\u003c`)
}

// sharePage fills the page in one pass, so injected data is never rescanned.
func (s *Server) sharePage(target, rel string) []byte {
	host, _ := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	return []byte(strings.NewReplacer(
		"__REL__", jsLiteral(strings.TrimRight(rel, "/")),
		"__HOST__", htmlEscape(host),
		"__CRUMB__", crumbHTML(rel),
		"__ROWS__", s.rowsHTML(target, rel),
	).Replace(filesPage))
}

// crumbHTML takes rel still percent-encoded, decodes each segment, then requotes it.
func crumbHTML(rel string) string {
	out := []string{`<a href="/files">rc-share</a>`}
	acc := ""
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" {
			continue
		}
		dec := unquoteLoose(seg)
		acc += "/" + pyQuote(dec)
		out = append(out, fmt.Sprintf(`<a href="/files%s">%s</a>`, acc, htmlEscape(dec)))
	}
	return strings.Join(out, "<span class=sep>/</span>")
}

var mountain = func() *time.Location {
	if loc, err := time.LoadLocation("America/Denver"); err == nil {
		return loc
	}
	return time.UTC
}()

// rowsHTML is one <li> per child, directories first. Symlinks whose real target escapes
// the share are never listed or linked.
func (s *Server) rowsHTML(target, rel string) string {
	entries, err := os.ReadDir(target)
	if err != nil {
		return "<li class=empty>unreadable</li>"
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	base := htmlEscape(strings.TrimRight(rel, "/"))
	var dirs, files []string
	for _, name := range names {
		if isRcpart(name) {
			continue
		}
		full := target + "/" + name
		if real, ok := resolvePath(full); !ok || !s.withinShare(real) {
			continue
		}
		fi, err := os.Stat(full)
		if err != nil {
			continue
		}
		href := fmt.Sprintf("/files%s/%s", base, pyQuote(name))
		isDirEntry := fi.IsDir()
		d := 0
		if isDirEntry {
			d = 1
		}
		data := fmt.Sprintf(`data-d="%d" data-n="%s" data-s="%d" data-t="%d"`,
			d, htmlEscape(strings.ToLower(name)), fi.Size(), fi.ModTime().Unix())
		if isDirEntry {
			dirs = append(dirs, fmt.Sprintf(`<li class=dir %s><a href="%s"><span class=nm>%s/</span></a></li>`,
				data, href, htmlEscape(name)))
			continue
		}
		files = append(files, fmt.Sprintf(`<li %s><a href="%s"><span class=nm>%s</span><span class=meta>%s &middot; %s</span></a></li>`,
			data, href, htmlEscape(name), humanSize(float64(fi.Size())), fi.ModTime().In(mountain).Format("01/02 15:04")))
	}
	rows := append(dirs, files...)
	if len(rows) == 0 {
		return "<li class=empty>empty</li>"
	}
	return strings.Join(rows, "\n")
}

func humanSize(n float64) string {
	for _, unit := range []string{"B", "KB", "MB", "GB", "TB"} {
		if n < 1024 {
			if unit == "B" {
				return fmt.Sprintf("%.0f %s", n, unit)
			}
			return fmt.Sprintf("%.1f %s", n, unit)
		}
		n /= 1024
	}
	return fmt.Sprintf("%.1f PB", n)
}
