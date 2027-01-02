package dav

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"packrat/internal/config"
	"packrat/internal/files"
)

// Prefix is where WebDAV is served.
const Prefix = "/dav"

// target is a request's share and path in it ("." is the share's folder).
type target struct {
	share config.Share
	level string // r or rw
	rel   string
}

// clientAddr is who's asking: behind the reverse proxy on the same box,
// the address it forwards (the last one, which Caddy adds).
func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if f := r.Header.Get("X-Forwarded-For"); f != "" {
			parts := strings.Split(f, ",")
			if p := strings.TrimSpace(parts[len(parts)-1]); net.ParseIP(p) != nil {
				return p
			}
		}
	}
	return host
}

var writes = map[string]bool{"PUT": true, "DELETE": true, "MKCOL": true, "MOVE": true, "COPY": true, "PROPPATCH": true, "LOCK": true}

// ServeHTTP answers WebDAV at /dav/.
func (m *Manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// A share holds files anyone may have put there, and this answers from
	// the admin UI's own origin: opened in a browser, nothing in them runs.
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; media-src 'self'; frame-ancestors 'none'; sandbox")
	user, pw, ok := r.BasicAuth()
	if !ok {
		unauthorized(w)
		return
	}
	now := m.now()
	try, wait := m.Throttle.Begin(clientAddr(r), now)
	if try == nil {
		w.Header().Set("Retry-After", strconv.Itoa(int(wait.Seconds())+1))
		http.Error(w, "too many failed sign-ins; try again later", http.StatusTooManyRequests)
		return
	}
	defer try.Drop()
	try.For("dav:" + user)
	device := m.check(user, pw)
	if device == "" {
		try.Fail(now)
		slog.Warn("failed WebDAV sign-in", "user", user, "addr", clientAddr(r))
		unauthorized(w)
		return
	}
	try.OK()
	m.touch(user, device)

	rel := strings.TrimPrefix(r.URL.Path, Prefix)
	rel = strings.Trim(rel, "/")
	if rel == "" {
		m.serveRoot(w, r, user)
		return
	}
	name, sub, _ := strings.Cut(rel, "/")
	t, ok := m.find(user, name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	t.rel = "."
	if sub != "" {
		t.rel = path.Clean(sub)
		if t.rel == ".." || strings.HasPrefix(t.rel, "../") {
			http.Error(w, "bad path", http.StatusBadRequest)
			return
		}
	}
	if writes[r.Method] {
		if m.ReadOnly != nil && m.ReadOnly() {
			http.Error(w, "Packrat is in read-only mode: WebDAV only reads", http.StatusForbidden)
			return
		}
		if t.level != "rw" {
			http.Error(w, "you can only read this share", http.StatusForbidden)
			return
		}
	}
	who := files.Who{Name: user}
	switch r.Method {
	case "OPTIONS":
		options(w)
	case "PROPFIND":
		m.propfind(w, r, who, t)
	case "GET", "HEAD":
		m.get(w, r, who, t)
	case "PUT":
		m.put(w, r, who, t)
	case "DELETE":
		if t.rel == "." {
			http.Error(w, "the share itself can't be deleted", http.StatusForbidden)
			return
		}
		if _, err := m.Files.Run(r.Context(), who, files.Req{Op: "rm", Root: t.share.Path, Path: t.rel, IfMatch: r.Header.Get("If-Match"), IfNoneMatch: r.Header.Get("If-None-Match")}, nil); err != nil {
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case "MKCOL":
		if r.ContentLength > 0 {
			http.Error(w, "MKCOL takes no body", http.StatusUnsupportedMediaType)
			return
		}
		if _, err := m.Files.Run(r.Context(), who, files.Req{Op: "mkdir", Root: t.share.Path, Path: t.rel}, nil); err != nil {
			var he *files.HelperError
			if errors.As(err, &he) && he.Code == "exists" {
				http.Error(w, "it exists already", http.StatusMethodNotAllowed)
				return
			}
			if errors.As(err, &he) && he.Code == "not_found" {
				http.Error(w, "the folder it goes in doesn't exist", http.StatusConflict)
				return
			}
			fail(w, err)
			return
		}
		w.WriteHeader(http.StatusCreated)
	case "MOVE", "COPY":
		m.moveCopy(w, r, who, t)
	case "LOCK":
		m.lock(w, r, who, t)
	case "UNLOCK":
		w.WriteHeader(http.StatusNoContent)
	case "PROPPATCH":
		proppatch(w, r, t)
	default:
		w.Header().Set("Allow", allow)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

const allow = "OPTIONS, GET, HEAD, PUT, DELETE, PROPFIND, PROPPATCH, MKCOL, MOVE, COPY, LOCK, UNLOCK"

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Basic realm="Packrat WebDAV", charset="UTF-8"`)
	http.Error(w, "sign in with your user name and a WebDAV password", http.StatusUnauthorized)
}

func options(w http.ResponseWriter) {
	w.Header().Set("DAV", "1, 2")
	w.Header().Set("MS-Author-Via", "DAV")
	w.Header().Set("Allow", allow)
	w.WriteHeader(http.StatusOK)
}

// find is a share user may use over WebDAV, with their access to it.
func (m *Manager) find(user, name string) (target, bool) {
	sh, err := m.Store.Shares()
	if err != nil {
		return target{}, false
	}
	for _, s := range sh.Shares {
		if s.Name == name && s.WebDAV {
			lv := m.Files.Level(user, s.Access)
			return target{share: s, level: lv}, lv != ""
		}
	}
	return target{}, false
}

// fail answers a helper's error.
func fail(w http.ResponseWriter, err error) {
	var he *files.HelperError
	code := http.StatusInternalServerError
	if errors.As(err, &he) {
		switch he.Code {
		case "not_found":
			code = http.StatusNotFound
		case "denied":
			code = http.StatusForbidden
		case "exists":
			code = http.StatusPreconditionFailed
		case "invalid":
			code = http.StatusBadRequest
		case "full":
			code = http.StatusInsufficientStorage // the user's limit, or the disk
		}
	}
	http.Error(w, err.Error(), code)
}

func (m *Manager) stat(ctx context.Context, who files.Who, t target, rel string) (*files.Entry, error) {
	res, err := m.Files.Run(ctx, who, files.Req{Op: "stat", Root: t.share.Path, Path: rel}, nil)
	if err != nil {
		return nil, err
	}
	if res.Entry == nil {
		return nil, errors.New("no answer")
	}
	return res.Entry, nil
}

// href is an entry's URL path.
func href(share, rel string, dir bool) string {
	u := Prefix + "/" + url.PathEscape(share) + "/"
	if rel != "." && rel != "" {
		var segs []string
		for _, s := range strings.Split(rel, "/") {
			segs = append(segs, url.PathEscape(s))
		}
		u += strings.Join(segs, "/")
		if dir {
			u += "/"
		}
	}
	return u
}

func esc(s string) string {
	var b bytes.Buffer
	xml.EscapeText(&b, []byte(s)) //nolint:errcheck
	return b.String()
}

func etag(e files.Entry) string { return files.ETag(e) }

// propResponse is one <response> with every property Packrat has.
func propResponse(b *strings.Builder, h, name string, e files.Entry) {
	fmt.Fprintf(b, "<D:response><D:href>%s</D:href><D:propstat><D:prop>", esc(h))
	fmt.Fprintf(b, "<D:displayname>%s</D:displayname>", esc(name))
	fmt.Fprintf(b, "<D:getlastmodified>%s</D:getlastmodified>", e.MTime.UTC().Format(http.TimeFormat))
	fmt.Fprintf(b, "<D:creationdate>%s</D:creationdate>", e.MTime.UTC().Format(time.RFC3339))
	if e.Dir {
		b.WriteString("<D:resourcetype><D:collection/></D:resourcetype>")
	} else {
		b.WriteString("<D:resourcetype/>")
		fmt.Fprintf(b, "<D:getcontentlength>%d</D:getcontentlength>", e.Size)
		fmt.Fprintf(b, "<D:getcontenttype>%s</D:getcontenttype>", esc(contentType(name)))
		fmt.Fprintf(b, "<D:getetag>%s</D:getetag>", esc(etag(e)))
	}
	b.WriteString("<D:supportedlock><D:lockentry><D:lockscope><D:exclusive/></D:lockscope><D:locktype><D:write/></D:locktype></D:lockentry></D:supportedlock><D:lockdiscovery/>")
	b.WriteString("</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>")
}

func contentType(name string) string {
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

func multistatus(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", `application/xml; charset="utf-8"`)
	w.WriteHeader(http.StatusMultiStatus)
	io.WriteString(w, `<?xml version="1.0" encoding="utf-8"?>`+"\n"+`<D:multistatus xmlns:D="DAV:">`+body+`</D:multistatus>`) //nolint:errcheck
}

// hidden: Packrat's own unfinished uploads.
func hidden(name string) bool { return strings.HasPrefix(name, files.UploadPrefix) }

func (m *Manager) propfind(w http.ResponseWriter, r *http.Request, who files.Who, t target) {
	io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20)) //nolint:errcheck // every property is sent, whatever was asked
	e, err := m.stat(r.Context(), who, t, t.rel)
	if err != nil {
		fail(w, err)
		return
	}
	name := path.Base(t.rel)
	if t.rel == "." {
		name = t.share.Name
	}
	var b strings.Builder
	propResponse(&b, href(t.share.Name, t.rel, e.Dir), name, *e)
	if e.Dir && r.Header.Get("Depth") != "0" {
		res, err := m.Files.Run(r.Context(), who, files.Req{Op: "ls", Root: t.share.Path, Path: t.rel}, nil)
		if err != nil {
			fail(w, err)
			return
		}
		for _, c := range res.Entries {
			if hidden(c.Name) || c.Link {
				continue
			}
			propResponse(&b, href(t.share.Name, path.Join(t.rel, c.Name), c.Dir), c.Name, c)
		}
	}
	multistatus(w, b.String())
}

// serveRoot lists the shares user may use over WebDAV.
func (m *Manager) serveRoot(w http.ResponseWriter, r *http.Request, user string) {
	switch r.Method {
	case "OPTIONS":
		options(w)
		return
	case "PROPFIND", "GET", "HEAD":
	default:
		http.Error(w, "the list of shares can't be changed", http.StatusForbidden)
		return
	}
	sh, err := m.Store.Shares()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	var names []string
	for _, s := range sh.Shares {
		if s.WebDAV && m.Files.Level(user, s.Access) != "" {
			names = append(names, s.Name)
		}
	}
	slices.Sort(names)
	if r.Method != "PROPFIND" {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var b strings.Builder
		b.WriteString("<!DOCTYPE html><title>Packrat WebDAV</title><h1>Shares</h1><ul>")
		for _, n := range names {
			fmt.Fprintf(&b, `<li><a href="%s">%s</a></li>`, esc(href(n, ".", true)), esc(n))
		}
		b.WriteString("</ul>")
		io.WriteString(w, b.String()) //nolint:errcheck
		return
	}
	var b strings.Builder
	now := m.now()
	propResponse(&b, Prefix+"/", "Packrat", files.Entry{Dir: true, MTime: now})
	if r.Header.Get("Depth") != "0" {
		for _, n := range names {
			propResponse(&b, href(n, ".", true), n, files.Entry{Dir: true, MTime: now})
		}
	}
	multistatus(w, b.String())
}

func (m *Manager) get(w http.ResponseWriter, r *http.Request, who files.Who, t target) {
	e, err := m.stat(r.Context(), who, t, t.rel)
	if err == nil && e.Link { // what it points to is what's sent
		var res *files.Resp
		if res, err = m.Files.Run(r.Context(), who, files.Req{Op: "stat", Root: t.share.Path, Path: t.rel, Follow: true}, nil); err == nil && res.Entry != nil {
			e = res.Entry
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	if e.Dir {
		res, err := m.Files.Run(r.Context(), who, files.Req{Op: "ls", Root: t.share.Path, Path: t.rel}, nil)
		if err != nil {
			fail(w, err)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var b strings.Builder
		fmt.Fprintf(&b, "<!DOCTYPE html><title>%s</title><h1>%s</h1><ul>", esc(t.share.Name), esc(href(t.share.Name, t.rel, true)))
		for _, c := range res.Entries {
			if !hidden(c.Name) {
				fmt.Fprintf(&b, `<li><a href="%s">%s</a></li>`, esc(href(t.share.Name, path.Join(t.rel, c.Name), c.Dir)), esc(c.Name))
			}
		}
		b.WriteString("</ul>")
		if r.Method == "GET" {
			io.WriteString(w, b.String()) //nolint:errcheck
		}
		return
	}
	tag := etag(*e)
	h := w.Header()
	h.Set("ETag", tag)
	h.Set("Last-Modified", e.MTime.UTC().Format(http.TimeFormat))
	h.Set("Content-Type", contentType(e.Name))
	h.Set("Accept-Ranges", "bytes")
	if r.Header.Get("If-None-Match") == tag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	start, length, status := int64(0), e.Size, http.StatusOK
	if rg := r.Header.Get("Range"); rg != "" && (r.Header.Get("If-Range") == "" || r.Header.Get("If-Range") == tag) {
		s, n, ok := files.ByteRange(rg, e.Size)
		if !ok {
			h.Set("Content-Range", fmt.Sprintf("bytes */%d", e.Size))
			http.Error(w, "range not satisfiable", http.StatusRequestedRangeNotSatisfiable)
			return
		}
		start, length, status = s, n, http.StatusPartialContent
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", s, s+n-1, e.Size))
	}
	h.Set("Content-Length", strconv.FormatInt(length, 10))
	w.WriteHeader(status)
	if r.Method == "HEAD" || length == 0 {
		return
	}
	q := files.Req{Op: "get", Root: t.share.Path, Path: t.rel, Offset: start}
	if status == http.StatusPartialContent {
		q.Length = length
	}
	m.Files.Stream(r.Context(), who, q, nil, w) //nolint:errcheck // the status is sent: a broken stream ends the response
}

func (m *Manager) put(w http.ResponseWriter, r *http.Request, who files.Who, t target) {
	if t.rel == "." || strings.HasSuffix(r.URL.Path, "/") {
		http.Error(w, "PUT a file, not a folder", http.StatusMethodNotAllowed)
		return
	}
	_, err := m.stat(r.Context(), who, t, t.rel)
	existed := err == nil
	mtime := sentMTime(r)
	if _, err := m.Files.Run(r.Context(), who, files.Req{Op: "put", Root: t.share.Path, Path: t.rel, Replace: true, MTime: mtime, IfMatch: r.Header.Get("If-Match"), IfNoneMatch: r.Header.Get("If-None-Match")}, r.Body); err != nil {
		var he *files.HelperError
		if errors.As(err, &he) && he.Code == "not_found" {
			http.Error(w, "the folder it goes in doesn't exist", http.StatusConflict)
			return
		}
		fail(w, err)
		return
	}
	if mtime != nil {
		w.Header().Set("X-OC-Mtime", "accepted")
	}
	if existed {
		w.WriteHeader(http.StatusNoContent)
	} else {
		w.WriteHeader(http.StatusCreated)
	}
}

// sentMTime is the date a client sent with an upload, in the header
// ownCloud, Nextcloud and rclone use (seconds since 1970); nil without
// one, or when it makes no sense: the file then gets the upload's time.
func sentMTime(r *http.Request) *time.Time {
	s, _, _ := strings.Cut(strings.TrimSpace(r.Header.Get("X-OC-Mtime")), ".")
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 || n > 1<<34 {
		return nil
	}
	t := time.Unix(n, 0)
	return &t
}

func (m *Manager) moveCopy(w http.ResponseWriter, r *http.Request, who files.Who, t target) {
	if t.rel == "." {
		http.Error(w, "the share itself can't be moved or copied", http.StatusForbidden)
		return
	}
	d, err := url.Parse(r.Header.Get("Destination"))
	if err != nil || d.Path == "" {
		http.Error(w, "no Destination", http.StatusBadRequest)
		return
	}
	// A Destination may be an absolute path or a URL on this server.
	// Never silently reinterpret another authority as a local overwrite.
	if d.User != nil || (d.Host != "" || d.Scheme != "") && !strings.EqualFold(d.Host, r.Host) {
		http.Error(w, "the destination must be on this server", http.StatusBadGateway)
		return
	}
	dp := strings.Trim(strings.TrimPrefix(d.Path, Prefix), "/")
	name, sub, _ := strings.Cut(dp, "/")
	if !strings.HasPrefix(d.Path, Prefix+"/") || name != t.share.Name || sub == "" {
		http.Error(w, "the destination must be in the same share", http.StatusBadGateway)
		return
	}
	to := path.Clean(sub)
	if to == ".." || strings.HasPrefix(to, "../") || to == "." || to == t.rel || strings.HasPrefix(t.rel, to+"/") || strings.HasPrefix(to, t.rel+"/") {
		http.Error(w, "bad destination", http.StatusForbidden)
		return
	}
	_, err = m.stat(r.Context(), who, t, to)
	existed := err == nil
	replace := r.Header.Get("Overwrite") != "F"
	if existed && !replace {
		http.Error(w, "the destination exists", http.StatusPreconditionFailed)
		return
	}
	op := "moveto"
	if r.Method == "COPY" {
		op = "copyto"
	}
	if _, err := m.Files.Run(r.Context(), who, files.Req{Op: op, Root: t.share.Path, Path: t.rel, To: to, Replace: replace, IfMatch: r.Header.Get("If-Match"), IfNoneMatch: r.Header.Get("If-None-Match")}, nil); err != nil {
		var he *files.HelperError
		if errors.As(err, &he) && he.Code == "not_found" {
			if _, serr := m.stat(r.Context(), who, t, t.rel); serr == nil {
				http.Error(w, "the destination's folder doesn't exist", http.StatusConflict)
				return
			}
		}
		fail(w, err)
		return
	}
	if existed {
		w.WriteHeader(http.StatusNoContent)
	} else {
		w.WriteHeader(http.StatusCreated)
	}
}

// lock answers LOCK with a lock Packrat doesn't enforce: Finder, Windows
// and Office lock before they write, and SMB doesn't see WebDAV's locks
// anyway. A LOCK on a name that doesn't exist makes an empty file.
func (m *Manager) lock(w http.ResponseWriter, r *http.Request, who files.Who, t target) {
	io.Copy(io.Discard, io.LimitReader(r.Body, 1<<20)) //nolint:errcheck
	status := http.StatusOK
	if t.rel != "." {
		if _, err := m.stat(r.Context(), who, t, t.rel); err != nil {
			if _, err := m.Files.Run(r.Context(), who, files.Req{Op: "put", Root: t.share.Path, Path: t.rel}, strings.NewReader("")); err != nil {
				fail(w, err)
				return
			}
			status = http.StatusCreated
		}
	}
	tok := "opaquelocktoken:" + NewPassword()
	if ifh := r.Header.Get("If"); ifh != "" { // a refresh: the same token
		if i := strings.Index(ifh, "<opaquelocktoken:"); i >= 0 {
			if j := strings.Index(ifh[i:], ">"); j > 0 {
				tok = ifh[i+1 : i+j]
			}
		}
	}
	depth := "infinity"
	if r.Header.Get("Depth") == "0" {
		depth = "0"
	}
	w.Header().Set("Lock-Token", "<"+tok+">")
	w.Header().Set("Content-Type", `application/xml; charset="utf-8"`)
	w.WriteHeader(status)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?>`+"\n"+`<D:prop xmlns:D="DAV:"><D:lockdiscovery><D:activelock><D:locktype><D:write/></D:locktype><D:lockscope><D:exclusive/></D:lockscope><D:depth>%s</D:depth><D:timeout>Second-3600</D:timeout><D:locktoken><D:href>%s</D:href></D:locktoken><D:lockroot><D:href>%s</D:href></D:lockroot></D:activelock></D:lockdiscovery></D:prop>`,
		depth, esc(tok), esc(r.URL.Path))
}

// proppatch says yes to every property set or removed, without keeping
// them: Windows and macOS set times and flags Packrat has no place for.
func proppatch(w http.ResponseWriter, r *http.Request, t target) {
	dec := xml.NewDecoder(io.LimitReader(r.Body, 1<<20))
	var names []xml.Name
	depth, inProp := 0, -1
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch e := tok.(type) {
		case xml.StartElement:
			depth++
			if e.Name.Space == "DAV:" && e.Name.Local == "prop" {
				inProp = depth
			} else if inProp > 0 && depth == inProp+1 {
				names = append(names, e.Name)
			}
		case xml.EndElement:
			if depth == inProp {
				inProp = -1
			}
			depth--
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "<D:response><D:href>%s</D:href><D:propstat><D:prop>", esc(r.URL.Path))
	for i, n := range names {
		if n.Space == "DAV:" {
			fmt.Fprintf(&b, "<D:%s/>", n.Local)
		} else {
			fmt.Fprintf(&b, `<x%d:%s xmlns:x%d="%s"/>`, i, n.Local, i, esc(n.Space))
		}
	}
	b.WriteString("</D:prop><D:status>HTTP/1.1 200 OK</D:status></D:propstat></D:response>")
	multistatus(w, b.String())
}
