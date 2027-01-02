package files

// Files opened in Files (owner, 2027-01-02): what a browser may be given to
// show, and as what. Anything that could run as a page (HTML, XML) is text,
// and an SVG is only ever a picture.

import (
	"bytes"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ViewTextMax is the largest text file that opens: the editor loads it
// whole.
const ViewTextMax = 2 << 20

// TextType is what every text file is sent as.
const TextType = "text/plain; charset=utf-8"

var viewTypes = map[string]string{
	"jpg": "image/jpeg", "jpeg": "image/jpeg", "jfif": "image/jpeg", "png": "image/png", "gif": "image/gif", "webp": "image/webp",
	"avif": "image/avif", "bmp": "image/bmp", "ico": "image/x-icon", "heic": "image/heic", "heif": "image/heif", "svg": "image/svg+xml",
	"pdf": "application/pdf",
	"mp3": "audio/mpeg", "m4a": "audio/mp4", "aac": "audio/aac", "ogg": "audio/ogg", "oga": "audio/ogg", "opus": "audio/ogg", "flac": "audio/flac", "wav": "audio/wav",
	"mp4": "video/mp4", "m4v": "video/mp4", "webm": "video/webm", "ogv": "video/ogg", "mov": "video/quicktime", "mkv": "video/x-matroska",
}

// ViewType is the type a picture, PDF, sound or video is sent as; "" is
// anything else, which opens only if it's text.
func ViewType(name string) string {
	return viewTypes[strings.ToLower(strings.TrimPrefix(path.Ext(name), "."))]
}

// IsText reports whether b is text the editor can keep as it is: UTF-8
// without NULs.
func IsText(b []byte) bool { return utf8.Valid(b) && !bytes.ContainsRune(b, 0) }

// ByteRange reads a single "bytes=a-b" range of a file of size n.
func ByteRange(h string, n int64) (start, length int64, ok bool) {
	spec, found := strings.CutPrefix(h, "bytes=")
	if !found || strings.Contains(spec, ",") {
		return 0, 0, false
	}
	a, b, found := strings.Cut(spec, "-")
	if !found {
		return 0, 0, false
	}
	switch {
	case a == "": // the last b bytes
		k, err := strconv.ParseInt(b, 10, 64)
		if err != nil || k <= 0 {
			return 0, 0, false
		}
		k = min(k, n)
		return n - k, k, true
	default:
		s, err := strconv.ParseInt(a, 10, 64)
		if err != nil || s < 0 || s >= n {
			return 0, 0, false
		}
		e := n - 1
		if b != "" {
			if e, err = strconv.ParseInt(b, 10, 64); err != nil || e < s {
				return 0, 0, false
			}
			e = min(e, n-1)
		}
		return s, e - s + 1, true
	}
}
