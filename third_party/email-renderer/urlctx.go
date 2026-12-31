package tmpl

import (
	"html"
	"strings"
)

// Variable values that land in a link (SENDIO-1062, SENDIO-1177).
//
// A value is written where the template put its tag, so the renderer looks
// at what was written before it to know whether the value lands inside a
// URL:
//
//   - In the HTML part, inside the value of a URL attribute (href, src,
//     action, ...). At the very start of that value the variable gives the
//     whole address: only http, https, mailto, tel, sms, cid, a relative
//     address or a data:image is kept, anything else (javascript:, data:
//     text/html, vbscript:, ...) is dropped, the same protection saved
//     HTML gets. Further in ("https://x/?b={{CODE}}"), a {{x}} value is
//     URL-encoded so "A&B 123" stays one value ("A%26B%20123").
//   - In a plain-text part (text, subject), inside a token that starts
//     with http:// or https://: a {{x}} value is URL-encoded the same way,
//     so the text part's link matches the HTML one.
//
// {{{x}}} (triple braces) still writes the value as it is, except that a
// dropped address is dropped there too. Percent escapes already in a value
// (%20) are kept, so a value that was encoded before it was sent is not
// encoded twice.

// urlPos is where a value lands relative to a URL.
type urlPos int

const (
	urlNone  urlPos = iota // not in a URL
	urlStart               // the start of a URL attribute value
	urlPath                // in a URL, before any ? or #
	urlQuery               // in a URL's query or fragment
)

// urlAttrs hold a URL a browser may navigate to or load (as
// foundation/htmlsafe).
var urlAttrs = map[string]bool{
	"href": true, "src": true, "action": true, "formaction": true, "background": true,
	"poster": true, "data": true, "lowsrc": true, "dynsrc": true, "xlink:href": true,
	"codebase": true, "cite": true, "longdesc": true, "ping": true,
}

// htmlURLPos reports where the end of out (HTML written so far) is: inside
// the value of a URL attribute of the last tag, or not; and that value so
// far (still HTML-escaped).
// lt is the index of the last '<' in out (-1: none).
func htmlURLPos(out string, lt int) (urlPos, string) {
	if lt < 0 || lt+1 >= len(out) {
		return urlNone, ""
	}
	tag := out[lt+1:]
	if c := tag[0]; !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z') {
		return urlNone, "" // text, a comment or an end tag
	}
	i := 0
	for i < len(tag) && !isSpace(tag[i]) && tag[i] != '/' && tag[i] != '>' {
		i++
	}
	for {
		for i < len(tag) && (isSpace(tag[i]) || tag[i] == '/') {
			i++
		}
		if i >= len(tag) || tag[i] == '>' {
			return urlNone, ""
		}
		start := i
		for i < len(tag) && !isSpace(tag[i]) && tag[i] != '=' && tag[i] != '>' && tag[i] != '/' {
			i++
		}
		name := strings.ToLower(tag[start:i])
		if i >= len(tag) {
			return urlNone, "" // in an attribute name
		}
		j := i
		for j < len(tag) && isSpace(tag[j]) {
			j++
		}
		if j >= len(tag) {
			return urlNone, ""
		}
		if tag[j] != '=' {
			i = j // an attribute without a value
			continue
		}
		j++
		for j < len(tag) && isSpace(tag[j]) {
			j++
		}
		if j >= len(tag) {
			return attrURLPos(name, "") // href=<value starts here>
		}
		if q := tag[j]; q == '"' || q == '\'' {
			end := strings.IndexByte(tag[j+1:], q)
			if end < 0 {
				return attrURLPos(name, tag[j+1:])
			}
			i = j + 1 + end + 1
			continue
		}
		k := j
		for k < len(tag) && !isSpace(tag[k]) && tag[k] != '>' {
			k++
		}
		if k >= len(tag) {
			return attrURLPos(name, tag[j:])
		}
		i = k
	}
}

func attrURLPos(name, valueSoFar string) (urlPos, string) {
	local := name
	if i := strings.LastIndexByte(name, ':'); i >= 0 {
		local = name[i+1:]
	}
	if !urlAttrs[name] && !urlAttrs[local] {
		return urlNone, ""
	}
	v := html.UnescapeString(valueSoFar)
	if strings.TrimLeft(v, controlsAndSpace) == "" {
		return urlStart, valueSoFar
	}
	if strings.ContainsAny(v, "?#") {
		return urlQuery, valueSoFar
	}
	return urlPath, valueSoFar
}

// textURLPos reports whether the end of out (plain text written so far) is
// inside an http(s) address: the last word starts with http:// or https://.
// wordStart is the index where the last word of out starts.
func textURLPos(out string, wordStart int) urlPos {
	word := out[wordStart:]
	if len(word) < len("http://") {
		return urlNone
	}
	lw := strings.ToLower(word[:min(len(word), 8)])
	if !strings.HasPrefix(lw, "http://") && !strings.HasPrefix(lw, "https://") {
		return urlNone
	}
	if strings.ContainsAny(word, "?#") {
		return urlQuery
	}
	return urlPath
}

const controlsAndSpace = "\x00\x01\x02\x03\x04\x05\x06\x07\x08\x09\x0a\x0b\x0c\x0d\x0e\x0f\x10\x11\x12\x13\x14\x15\x16\x17\x18\x19\x1a\x1b\x1c\x1d\x1e\x1f "

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }

// SafeURLValue reports whether v may start a link: a relative address, or
// an http, https, mailto, tel, sms or cid one, or a data:image other than
// SVG. It reads v as a browser would: entities decoded, leading controls
// and spaces ignored, tabs and line breaks removed, case ignored.
func SafeURLValue(v string) bool {
	v = html.UnescapeString(v)
	v = strings.TrimLeft(v, controlsAndSpace)
	v = strings.NewReplacer("\t", "", "\n", "", "\r", "").Replace(v)
	colon := strings.IndexByte(v, ':')
	if colon < 0 {
		return true
	}
	if strings.ContainsAny(v[:colon], "/?#") {
		return true // the colon is in the path or query: a relative address
	}
	switch strings.ToLower(v[:colon]) {
	case "http", "https", "mailto", "tel", "sms", "cid":
		return true
	case "data":
		rest := strings.ToLower(v[colon+1:])
		return strings.HasPrefix(rest, "image/") && !strings.HasPrefix(rest, "image/svg")
	}
	return false
}

// EncodeURLPart percent-encodes s for a URL path (query false: "/" kept)
// or a query or fragment (query true). Unreserved characters and existing
// %XX escapes are kept; a space becomes %20.
func EncodeURLPart(s string, query bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		case c == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]):
			b.WriteByte(c)
		case !query && (c == '/' || c == ':' || c == '@' || c == '!' || c == '$' || c == '\'' || c == '(' || c == ')' || c == '*' || c == ',' || c == ';' || c == '+' || c == '=' || c == '&'):
			b.WriteByte(c)
		default:
			const hex = "0123456789ABCDEF"
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		}
	}
	return b.String()
}

func isHex(c byte) bool { return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F' }

// wordBreak ends a word for textURLPos.
func wordBreak(c byte) bool { return isSpace(c) || strings.IndexByte("<>()[]\"'", c) >= 0 }

// Placer places values in one part as it is written (PlaceValue). It
// remembers where the last tag and the last word start, so each value costs
// only the bytes written since the one before, not the whole part (a part
// may be megabytes). out must only grow between calls.
type Placer struct {
	scanned   int // bytes of out already looked at
	lastLT    int // index of the last '<', or -1
	wordStart int // index where the last word starts
}

func (p *Placer) advance(out string) {
	if p.scanned > len(out) {
		*p = Placer{}
	}
	if p.scanned == 0 {
		p.lastLT = -1
	}
	fresh := out[p.scanned:]
	if i := strings.LastIndexByte(fresh, '<'); i >= 0 {
		p.lastLT = p.scanned + i
	}
	for i := len(fresh) - 1; i >= 0; i-- {
		if wordBreak(fresh[i]) {
			p.wordStart = p.scanned + i + 1
			break
		}
	}
	p.scanned = len(out)
}

// Place returns value as a variable should be written after out, the part
// rendered so far. html is true in the HTML part; raw is true for {{{x}}},
// which writes the value as it is. The caller still HTML-escapes the result
// of a {{x}} in the HTML part.
func (p *Placer) Place(out, value string, inHTML, raw bool) string {
	if !inHTML && raw {
		return value
	}
	p.advance(out)
	if !inHTML {
		if pos := textURLPos(out, p.wordStart); pos != urlNone {
			return EncodeURLPart(value, pos == urlQuery)
		}
		return value
	}
	pos, soFar := htmlURLPos(out, p.lastLT)
	if pos == urlNone {
		return value
	}
	placed := value
	if !raw && pos != urlStart {
		placed = EncodeURLPart(value, pos == urlQuery)
	}
	// The address as it now starts must still be a safe one: a value at the
	// start gives the scheme, and one after a bare "java" could finish it.
	// Once the written part already holds a ":", "/", "?" or "#", the
	// author's own text decided what kind of address it is.
	decided := soFar
	if strings.IndexByte(soFar, '&') >= 0 {
		decided = html.UnescapeString(soFar)
	}
	if strings.ContainsAny(decided, ":/?#") {
		return placed
	}
	if !SafeURLValue(soFar + placed) {
		return ""
	}
	return placed
}

// PlaceValue is Placer.Place for a single value.
func PlaceValue(out, value string, inHTML, raw bool) string {
	var p Placer
	return p.Place(out, value, inHTML, raw)
}
