package main

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// plain says an error in words for people.
func plain(err error) string {
	s := err.Error()
	l := strings.ToLower(s)
	var w word
	switch {
	case errors.As(err, &w):
		return string(w)
	case strings.Contains(l, "no such host"), strings.Contains(l, "network is unreachable"), strings.Contains(l, "connection refused"), strings.Contains(l, "websocket"), strings.Contains(l, "not connected"), strings.Contains(l, "timeout"), strings.Contains(l, "deadline exceeded"):
		return "WhatsApp cannot be reached"
	case strings.Contains(l, "not logged in"), strings.Contains(l, "doesn't contain a device jid"):
		return "This computer is not linked"
	case strings.Contains(l, "forbidden"), strings.Contains(l, "not-authorized"), strings.Contains(l, "403"), strings.Contains(l, "401"):
		return "You are not allowed to do this"
	case strings.Contains(l, "rate-overlimit"), strings.Contains(l, "429"):
		return "Too many requests. Wait a little and try again"
	case strings.Contains(l, "item-not-found"), strings.Contains(l, "404"):
		return "It was not found"
	}
	return s
}

// word is an error that is already in words for people (the app translates it).
type word string

func (w word) Error() string { return string(w) }

var folds = strings.NewReplacer("à", "a", "á", "a", "â", "a", "ä", "a", "ã", "a", "å", "a", "è", "e", "é", "e", "ê", "e", "ë", "e", "ì", "i", "í", "i", "î", "i", "ï", "i", "ò", "o", "ó", "o", "ô", "o", "ö", "o", "õ", "o", "ù", "u", "ú", "u", "û", "u", "ü", "u", "ç", "c", "ñ", "n", "ß", "ss", "’", "'")

// fold makes words comparable: no capitals, no accents.
func fold(s string) string { return folds.Replace(strings.ToLower(s)) }

func like(s string) string {
	return "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(fold(strings.TrimSpace(s))) + "%"
}

// Part is a piece of a text with its looks.
type Part struct {
	Text   string `json:"text"`
	Bold   bool   `json:"bold,omitempty"`
	Italic bool   `json:"italic,omitempty"`
	Strike bool   `json:"strike,omitempty"`
	Mono   bool   `json:"mono,omitempty"`
	Link   string `json:"link,omitempty"`
}

var links = regexp.MustCompile(`(?i)\b(https?://|www\.)[^\s<>"]+|\b[a-z0-9._%+-]+@[a-z0-9-]+(\.[a-z0-9-]+)+\b|\b[a-z0-9][a-z0-9-]*(\.[a-z0-9-]+)*\.(com|org|net|it|eu|io|dev|app|me|tv|co|de|fr|es|pt|uk|us|gov|edu|info)(/[^\s<>"]*)?\b/?`)

// linkOf gives the address behind a piece of text, or nothing.
func linkOf(s string) string {
	switch {
	case strings.HasPrefix(strings.ToLower(s), "http://"), strings.HasPrefix(strings.ToLower(s), "https://"):
		return s
	case strings.Contains(s, "@") && !strings.Contains(s, "/"):
		return "mailto:" + s
	}
	return "https://" + s
}

// trimLink leaves out the full stop or bracket after an address.
func trimLink(s string) string {
	for s != "" {
		r, n := utf8.DecodeLastRuneInString(s)
		if strings.ContainsRune(".,;:!?'\"*_~", r) || r == ')' && strings.Count(s, ")") > strings.Count(s, "(") || r == ']' && !strings.Contains(s, "[") {
			s = s[:len(s)-n]
			continue
		}
		break
	}
	return s
}

// firstLink is the first page that a text names.
func firstLink(s string) string {
	for _, l := range links.FindAllString(s, -1) {
		if l = trimLink(l); !strings.Contains(l, "@") {
			return linkOf(l)
		}
	}
	return ""
}

// rich takes a text apart: *bold*, _italic_, ~struck~, `code`, ```code```, addresses
// and @people. who gives the name of a mentioned number.
func rich(s string, who map[string]string, ids map[string]string) []Part {
	var o []Part
	for i, b := range strings.Split(s, "```") {
		if i%2 == 1 && strings.Count(s, "```") > i {
			o = append(o, Part{Text: strings.Trim(b, "\n"), Mono: true})
			continue
		}
		if i%2 == 1 {
			b = "```" + b
		}
		for j, l := range strings.Split(b, "\n") {
			if j > 0 {
				o = append(o, Part{Text: "\n"})
			}
			if strings.HasPrefix(l, "> ") {
				o = append(o, Part{Text: "▎", Bold: true})
				l = l[2:]
			} else if strings.HasPrefix(l, "* ") || strings.HasPrefix(l, "- ") {
				o = append(o, Part{Text: "•  "})
				l = l[2:]
			}
			o = marks(o, l, Part{}, who, ids)
		}
	}
	return join(o)
}

func same(a, b Part) bool {
	a.Text, b.Text = "", ""
	return a == b && a.Link == ""
}

func join(l []Part) []Part {
	var o []Part
	for _, p := range l {
		if p.Text == "" {
			continue
		}
		if n := len(o); n > 0 && same(o[n-1], p) {
			o[n-1].Text += p.Text
			continue
		}
		o = append(o, p)
	}
	return o
}

// marks looks for signs around words. A sign counts only at the edge of a word.
func marks(o []Part, s string, as Part, who, ids map[string]string) []Part {
	from := 0
	for i := 0; i < len(s); {
		c := s[i]
		if c == 'h' || c == 'H' || c == 'w' || c == 'W' { // signs within an address are not signs
			if m := links.FindStringIndex(s[i:]); m != nil && m[0] == 0 && edge(s, i-1) {
				i += len(trimLink(s[i : i+m[1]]))
				continue
			}
		}
		if (c == '*' || c == '_' || c == '~' || c == '`') && edge(s, i-1) && i+1 < len(s) && s[i+1] != ' ' && s[i+1] != c {
			end := -1
			for j := i + 2; j < len(s); j++ {
				if s[j] == c && s[j-1] != ' ' && edge(s, j+1) {
					end = j
					break
				}
			}
			if end > 0 {
				o = bits(o, s[from:i], as, who, ids)
				in := as
				switch c {
				case '*':
					in.Bold = true
				case '_':
					in.Italic = true
				case '~':
					in.Strike = true
				case '`':
					in.Mono = true
				}
				if c == '`' {
					in.Text = s[i+1 : end]
					o = append(o, in)
				} else {
					o = marks(o, s[i+1:end], in, who, ids)
				}
				i, from = end+1, end+1
				continue
			}
		}
		i++
	}
	return bits(o, s[from:], as, who, ids)
}

// edge: is there no letter at i?
func edge(s string, i int) bool {
	if i < 0 || i >= len(s) {
		return true
	}
	if s[i] >= utf8.RuneSelf {
		for i > 0 && !utf8.RuneStart(s[i]) {
			i--
		}
		r, _ := utf8.DecodeRuneInString(s[i:])
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}
	return !(s[i] >= 'a' && s[i] <= 'z' || s[i] >= 'A' && s[i] <= 'Z' || s[i] >= '0' && s[i] <= '9')
}

var at = regexp.MustCompile(`@(\d{5,20})`)

// bits finds addresses and people.
func bits(o []Part, s string, as Part, who, ids map[string]string) []Part {
	put := func(t, link string) {
		if t != "" {
			p := as
			p.Text, p.Link = t, link
			o = append(o, p)
		}
	}
	for s != "" {
		l, p := links.FindStringIndex(s), at.FindStringSubmatchIndex(s)
		if p != nil && who[s[p[2]:p[3]]] == "" {
			// a number that nobody here has: words like all others
			if l == nil || p[0] < l[0] {
				put(s[:p[1]], "")
				s = s[p[1]:]
				continue
			}
			p = nil
		}
		switch {
		case p != nil && (l == nil || p[0] <= l[0]):
			put(s[:p[0]], "")
			n := s[p[2]:p[3]]
			put("@"+who[n], "wa:"+ids[n])
			s = s[p[1]:]
		case l != nil:
			t := trimLink(s[l[0]:l[1]])
			put(s[:l[0]], "")
			if t == "" {
				put(s[l[0]:l[1]], "")
				s = s[l[1]:]
				continue
			}
			put(t, linkOf(t))
			s = s[l[0]+len(t):]
		default:
			put(s, "")
			return o
		}
	}
	return o
}

// bare is a text without its signs, for one line in a list.
func bare(s string, who map[string]string) string {
	var b strings.Builder
	for _, p := range rich(s, who, nil) {
		b.WriteString(p.Text)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// faces counts the emoji of a text that has nothing else, and is 0 for all others.
func faces(s string) int {
	n, joined := 0, false
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r == 0x200d:
			joined = true
			continue
		case r == 0xfe0f, r == 0x20e3, r >= 0x1f3fb && r <= 0x1f3ff, r >= 0xe0020 && r <= 0xe007f:
			continue
		case r == ' ':
			continue
		case r >= 0x1f1e6 && r <= 0x1f1ff: // flags are two letters
			n++
			continue
		case r >= 0x1f000 && r <= 0x1faff, r >= 0x2600 && r <= 0x27bf, r >= 0x2b00 && r <= 0x2bff, r >= 0x2300 && r <= 0x23ff, r == 0x203c, r == 0x2049, r == 0x3030, r == 0x303d, r >= 0x2190 && r <= 0x21ff, r >= 0x25a0 && r <= 0x25ff:
			if !joined {
				n += 2
			}
			joined = false
		default:
			return 0
		}
	}
	return (n + 1) / 2
}

// codes of countries that are not three figures long
var codes = map[string]bool{"1": true, "7": true, "20": true, "27": true, "30": true, "31": true, "32": true, "33": true, "34": true, "36": true, "39": true, "40": true, "41": true, "43": true, "44": true, "45": true, "46": true, "47": true, "48": true, "49": true, "51": true, "52": true, "53": true, "54": true, "55": true, "56": true, "57": true, "58": true, "60": true, "61": true, "62": true, "63": true, "64": true, "65": true, "66": true, "81": true, "82": true, "84": true, "86": true, "90": true, "91": true, "92": true, "93": true, "94": true, "95": true, "98": true}

// phone writes a number as one reads it: +39 333 123 4567.
func phone(n string) string {
	if n == "" || strings.Trim(n, "0123456789") != "" {
		return n
	}
	c := 3
	for i := 1; i <= 2 && i < len(n); i++ {
		if codes[n[:i]] {
			c = i
			break
		}
	}
	if len(n) <= c {
		return "+" + n
	}
	o, r := "+"+n[:c], n[c:]
	for len(r) > 4 {
		o += " " + r[:3]
		r = r[3:]
	}
	return o + " " + r
}

// digits leaves only the figures of a number.
func digits(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return strings.TrimPrefix(b.String(), "00")
}

var vtel = regexp.MustCompile(`(?im)^(?:item\d+\.)?TEL([^:\r\n]*):([^\r\n]+)`)
var vwaid = regexp.MustCompile(`(?i)waid=(\d+)`)
var vfn = regexp.MustCompile(`(?im)^FN[^:\r\n]*:([^\r\n]+)`)

// card reads somebody's address.
func card(name, v string) Card {
	c := Card{Name: name, Card: v}
	if m := vfn.FindStringSubmatch(v); m != nil && c.Name == "" {
		c.Name = strings.TrimSpace(m[1])
	}
	for _, m := range vtel.FindAllStringSubmatch(v, -1) {
		p := Phone{Number: strings.TrimSpace(m[2])}
		if w := vwaid.FindStringSubmatch(m[1]); w != nil {
			p.ID = w[1] + "@s.whatsapp.net"
		}
		c.Phones = append(c.Phones, p)
	}
	return c
}

// writeCard makes an address to send.
func writeCard(name, id string) string {
	n := strings.SplitN(id, "@", 2)[0]
	clean := strings.NewReplacer("\n", " ", "\r", " ", ";", "\\;", ",", "\\,").Replace(name)
	return "BEGIN:VCARD\nVERSION:3.0\nN:;" + clean + ";;;\nFN:" + clean + "\nTEL;type=CELL;type=VOICE;waid=" + n + ":" + phone(n) + "\nEND:VCARD"
}

func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
