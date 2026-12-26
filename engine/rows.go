package main

import (
	"encoding/json"
	"sort"
	"strings"
	"time"
)

// how a message looks in one line
func (e *Engine) line1(m *Msg) M {
	if m == nil {
		return nil
	}
	who, _ := e.mentions(&m.Data)
	r := M{"id": m.ID, "kind": m.Kind, "text": cut(bare(m.Text, who), 200), "me": m.Me, "status": m.Status, "gone": m.Gone}
	d := &m.Data
	switch {
	case m.Gone:
		r["kind"], r["text"] = "gone", ""
	case m.Kind == "note" && d.Note != nil:
		r["note"] = e.note(d.Note)
	case d.Poll != nil:
		r["text"] = d.Poll.Name
	case d.Place != nil:
		r["text"] = d.Place.Name
	case d.Event != nil:
		r["text"] = d.Event.Name
	case d.Invite != nil:
		r["text"] = d.Invite.Name
	case len(d.People) == 1:
		r["text"] = d.People[0].Name
	case m.Kind == "file" && d.Media != nil && m.Text == "":
		r["text"] = d.Media.Name
	}
	if d.Media != nil {
		r["secs"] = d.Media.Secs
	}
	if kindOf(m.Chat) == "group" && !m.Me && m.Kind != "note" {
		r["who"] = strings.TrimPrefix(e.first(m.Sender), "~")
	}
	return r
}

func (e *Engine) note(n *Note) M {
	a := make([]string, 0, len(n.Args))
	for _, s := range n.Args {
		if strings.HasSuffix(s, "@s.whatsapp.net") || strings.HasSuffix(s, "@lid") {
			if s = e.canonText(s); s == e.me() {
				s = "You"
			} else {
				s = strings.TrimPrefix(e.name(s), "~")
			}
		}
		a = append(a, s)
	}
	return M{"text": n.Text, "args": a}
}

// chatRow is a chat as the app shows it.
func (e *Engine) chatRow(c *Chat) M {
	if c == nil {
		return nil
	}
	r := M{"id": c.ID, "kind": c.Kind, "name": e.name(c.ID), "time": c.Time, "unread": c.Unread, "marked": c.Marked,
		"called": c.Called, "pinned": c.Pinned > 0, "archived": c.Archived, "muted": c.Muted < 0 || c.Muted > now(),
		"mutedTill": c.Muted, "draft": c.Draft, "timer": c.Timer, "closed": c.Closed, "away": c.Away, "liked": c.Liked,
		"parent": c.Parent, "pic": e.face(c.ID), "tint": tint(c.ID), "mine": c.ID == e.me()}
	r["last"] = e.line1(e.db.last(c.ID))
	e.mu.Lock()
	for k, t := range e.typing {
		if p := strings.SplitN(k, "\x00", 3); p[0] == c.ID && time.Since(t) < 25*time.Second {
			r["typing"], r["typingWhat"] = p[1], p[2]
		}
	}
	e.mu.Unlock()
	if w, _ := r["typing"].(string); w != "" {
		r["typing"] = strings.TrimPrefix(e.first(w), "~")
	}
	return r
}

func (e *Engine) tellChat(id string) {
	c := e.db.chat(id)
	if c == nil {
		return
	}
	e.tell("chat", M{"chat": e.chatRow(c)})
}

// row is a message as the app shows it.
func (e *Engine) row(m *Msg) M {
	d := &m.Data
	who, ids := e.mentions(d)
	r := M{"id": m.ID, "n": m.N, "chat": m.Chat, "me": m.Me, "from": m.Sender, "time": m.Time, "kind": m.Kind,
		"text": m.Text, "status": m.Status, "star": m.Star, "edited": m.Edited, "gone": m.Gone, "pin": m.Pin > now()}
	if !m.Me {
		r["who"], r["tint"], r["face"] = e.name(m.Sender), tint(m.Sender), e.face(m.Sender)
	}
	if m.Gone {
		return r
	}
	if m.Text != "" {
		if n := faces(m.Text); m.Kind == "text" && n > 0 && n < 4 {
			r["big"] = n
		} else {
			r["rich"] = rich(m.Text, who, ids)
		}
	}
	if d.Forward > 0 {
		r["forward"] = d.Forward
	}
	if d.Reply != nil {
		q := *d.Reply
		x := M{"id": q.ID, "who": strings.TrimPrefix(e.name(e.canonText(q.Who)), "~"), "me": e.canonText(q.Who) == e.me(), "kind": q.Kind, "text": cut(bare(q.Text, who), 300), "tint": tint(e.canonText(q.Who)), "chat": q.Chat}
		if o := e.db.msg(m.Chat, q.ID); o != nil && o.Gone {
			x["kind"], x["text"] = "gone", ""
		} else if o != nil && o.Data.Media != nil {
			if o.Kind == "photo" && o.Data.Media.Path != "" {
				x["thumb"] = o.Data.Media.Path
			} else {
				x["thumb"] = o.Data.Media.Thumb
			}
		} else {
			x["thumb"] = q.Thumb
		}
		r["reply"] = x
	}
	if d.Media != nil {
		b, _ := json.Marshal(d.Media)
		var x M
		json.Unmarshal(b, &x)
		x["here"] = d.Media.Path != "" && there(d.Media.Path)
		if x["here"] == false {
			delete(x, "path")
		}
		e.mu.Lock()
		x["busy"] = e.busy[m.Chat+"/"+m.ID]
		e.mu.Unlock()
		r["media"] = x
	}
	if d.Link != nil {
		r["link"] = d.Link
	}
	if d.Poll != nil {
		r["poll"] = e.pollRow(m)
	}
	if len(d.People) > 0 {
		r["people"] = d.People
	}
	if d.Place != nil {
		r["place"] = d.Place
	}
	if d.Event != nil {
		r["event"] = d.Event
	}
	if d.Invite != nil {
		r["invite"] = d.Invite
	}
	if d.Note != nil {
		r["note"] = e.note(d.Note)
	}
	if d.Colour != "" {
		r["colour"] = d.Colour
	}
	if d.Views > 0 {
		r["views"] = d.Views
	}
	if t := e.taps(m); len(t) > 0 {
		r["taps"] = t
	}
	return r
}

// taps are the reactions, the most frequent first.
func (e *Engine) taps(m *Msg) []M {
	by := map[string]M{}
	var o []M
	if len(m.Data.Taps) > 0 {
		for k, n := range m.Data.Taps {
			o = append(o, M{"emoji": k, "n": n, "mine": false, "who": []string{}})
		}
	} else {
		rows, err := e.db.x.Query("SELECT sender, emoji FROM reactions WHERE chat = ? AND id = ? ORDER BY time", m.Chat, m.ID)
		if err != nil {
			return nil
		}
		type one struct{ who, emoji string }
		var l []one
		for rows.Next() {
			var x one
			if rows.Scan(&x.who, &x.emoji) == nil {
				l = append(l, x)
			}
		}
		rows.Close()
		for _, x := range l {
			r := by[x.emoji]
			if r == nil {
				r = M{"emoji": x.emoji, "n": 0, "mine": false, "who": []string{}}
				by[x.emoji] = r
				o = append(o, r)
			}
			r["n"] = r["n"].(int) + 1
			name := strings.TrimPrefix(e.name(x.who), "~")
			if x.who == e.me() {
				r["mine"], name = true, "You"
			}
			r["who"] = append(r["who"].([]string), name)
		}
	}
	sort.SliceStable(o, func(i, j int) bool {
		if o[i]["n"] != o[j]["n"] {
			return o[i]["n"].(int) > o[j]["n"].(int)
		}
		return o[i]["emoji"].(string) < o[j]["emoji"].(string)
	})
	return o
}

func (e *Engine) pollRow(m *Msg) M {
	p := m.Data.Poll
	hash := map[string]int{}
	opts := make([]M, len(p.Options))
	for i, o := range p.Options {
		hash[optionHash(o)] = i
		opts[i] = M{"name": o, "n": 0, "mine": false, "who": []string{}}
	}
	rows, err := e.db.x.Query("SELECT sender, picks FROM votes WHERE chat = ? AND id = ? ORDER BY time", m.Chat, m.ID)
	voters := 0
	if err == nil {
		type one struct{ who, picks string }
		var l []one
		for rows.Next() {
			var x one
			if rows.Scan(&x.who, &x.picks) == nil {
				l = append(l, x)
			}
		}
		rows.Close()
		for _, x := range l {
			var picks []string
			json.Unmarshal([]byte(x.picks), &picks)
			if len(picks) > 0 {
				voters++
			}
			for _, h := range picks {
				if i, ok := hash[h]; ok {
					opts[i]["n"] = opts[i]["n"].(int) + 1
					n := strings.TrimPrefix(e.name(x.who), "~")
					if x.who == e.me() {
						opts[i]["mine"], n = true, "You"
					}
					opts[i]["who"] = append(opts[i]["who"].([]string), n)
				}
			}
		}
	}
	return M{"name": p.Name, "many": p.Many != 1, "options": opts, "voters": voters}
}

func (e *Engine) rows(l []*Msg) []M {
	o := make([]M, 0, len(l))
	for _, m := range l {
		o = append(o, e.row(m))
	}
	return o
}

func (e *Engine) tellMsg(m *Msg, fresh bool) {
	if m != nil {
		e.tell("msg", M{"msg": e.row(m), "new": fresh})
	}
}

func init() {
	add(map[string]Act{
		// chats {filter: all|unread|groups|liked|archived|channels, find}
		"chats": func(e *Engine, a Args) (any, error) {
			w := "WHERE hidden = 0 AND kind != 'status'"
			switch a.s("filter") {
			case "archived":
				w += " AND archived = 1 AND kind != 'channel'"
			case "channels":
				w += " AND kind = 'channel' AND away = 0"
			case "unread":
				w += " AND archived = 0 AND kind != 'channel' AND (unread > 0 OR marked = 1)"
			case "groups":
				w += " AND archived = 0 AND kind = 'group'"
			case "liked":
				w += " AND archived = 0 AND liked = 1"
			default:
				w += " AND archived = 0 AND kind != 'channel'"
			}
			w += " AND (time > 0 OR draft != '') ORDER BY pinned > 0 DESC, pinned DESC, time DESC"
			f := fold(strings.TrimSpace(a.s("find")))
			o := []M{}
			for _, c := range e.db.chats(w) {
				if f != "" && !strings.Contains(fold(e.name(c.ID)), f) && (digits(f) == "" || !strings.Contains(c.ID, digits(f))) {
					continue
				}
				o = append(o, e.chatRow(c))
				if n := a.n("limit"); n > 0 && len(o) >= int(n) {
					break
				}
			}
			return M{"chats": o, "archived": e.db.num("SELECT COUNT(*) FROM chats WHERE archived = 1 AND hidden = 0 AND kind != 'channel'"),
				"archivedUnread": e.db.num("SELECT COUNT(*) FROM chats WHERE archived = 1 AND hidden = 0 AND unread > 0"), "unread": e.unread()}, nil
		},
		"chat": func(e *Engine, a Args) (any, error) { return e.chatRow(e.db.needs(a.s("chat"))), nil },
		// messages {chat, before: n, after: n, around: id, limit}: the oldest first
		"messages": func(e *Engine, a Args) (any, error) {
			chat, limit := a.s("chat"), a.n("limit")
			if limit <= 0 || limit > 300 {
				limit = 60
			}
			var l []*Msg
			const older = "WHERE chat = ? AND kind != 'quiet' AND (time, n) < (?, ?) ORDER BY time DESC, n DESC LIMIT ?"
			const newer = "WHERE chat = ? AND kind != 'quiet' AND (time, n) > (?, ?) ORDER BY time, n LIMIT ?"
			spot := func(n int64) (t, k int64) { return e.db.num("SELECT time FROM messages WHERE n = ?", n), n }
			more := false
			switch {
			case a.has("around"):
				m := e.db.msg(chat, a.s("around"))
				if m == nil {
					return nil, word("This message is not here")
				}
				l = turn(e.db.msgs(older, chat, m.Time, m.N, limit/2))
				l = append(append(l, m), e.db.msgs(newer, chat, m.Time, m.N, limit/2)...)
			case a.has("after"):
				t, n := spot(a.n("after"))
				l = e.db.msgs(newer, chat, t, n, limit)
			case a.has("before"):
				t, n := spot(a.n("before"))
				l = turn(e.db.msgs(older, chat, t, n, limit))
			default:
				l = turn(e.db.msgs("WHERE chat = ? AND kind != 'quiet' ORDER BY time DESC, n DESC LIMIT ?", chat, limit))
			}
			later := false
			if len(l) > 0 {
				f, z := l[0], l[len(l)-1]
				more = e.db.num("SELECT COUNT(*) FROM (SELECT 1 FROM messages WHERE chat = ? AND kind != 'quiet' AND (time, n) < (?, ?) LIMIT 1)", chat, f.Time, f.N) > 0
				later = e.db.num("SELECT COUNT(*) FROM (SELECT 1 FROM messages WHERE chat = ? AND kind != 'quiet' AND (time, n) > (?, ?) LIMIT 1)", chat, z.Time, z.N) > 0
			}
			c := e.db.chat(chat)
			return M{"messages": e.rows(l), "more": more, "later": later, "whole": c != nil && c.Whole}, nil
		},
		// search {text, chat}
		"search": func(e *Engine, a Args) (any, error) {
			if strings.TrimSpace(a.s("text")) == "" {
				return []M{}, nil
			}
			q, v := "WHERE plain LIKE ? ESCAPE '\\' AND gone = 0 AND kind NOT IN ('note', 'quiet') AND chat != ?", []any{like(a.s("text")), statusID}
			if c := a.s("chat"); c != "" {
				q, v = q+" AND chat = ?", append(v, c)
			}
			o := []M{}
			for _, m := range e.db.msgs(q+" ORDER BY time DESC LIMIT 80", v...) {
				r := e.line1(m)
				r["chat"], r["name"], r["time"], r["pic"], r["tint"] = m.Chat, e.name(m.Chat), m.Time, e.face(m.Chat), tint(m.Chat)
				o = append(o, r)
			}
			return o, nil
		},
		// kept {chat, kind: media|files|links|voice, before}
		"kept": func(e *Engine, a Args) (any, error) {
			w := map[string]string{"media": "kind IN ('photo', 'film')", "files": "kind = 'file'", "voice": "kind IN ('voice', 'sound')", "links": "kind = 'text' AND data LIKE '%\"link\":%'"}[a.s("kind")]
			if w == "" {
				w = "kind IN ('photo', 'film')"
			}
			b := a.n("before")
			if b == 0 {
				b = 1 << 60
			}
			return e.rows(e.db.msgs("WHERE chat = ? AND gone = 0 AND "+w+" AND n < ? ORDER BY time DESC, n DESC LIMIT 120", a.s("chat"), b)), nil
		},
		"starred": func(e *Engine, a Args) (any, error) {
			q, v := "WHERE star = 1 AND gone = 0", []any{}
			if c := a.s("chat"); c != "" {
				q, v = q+" AND chat = ?", append(v, c)
			}
			o := []M{}
			for _, m := range e.db.msgs(q+" ORDER BY time DESC LIMIT 300", v...) {
				r := e.row(m)
				r["name"] = e.name(m.Chat)
				o = append(o, r)
			}
			return o, nil
		},
		"pinned": func(e *Engine, a Args) (any, error) {
			return e.rows(e.db.msgs("WHERE chat = ? AND pin > ? AND gone = 0 ORDER BY pin DESC LIMIT 3", a.s("chat"), now())), nil
		},
		// about a message: who got it and who read it
		"message": func(e *Engine, a Args) (any, error) {
			m := e.db.msg(a.s("chat"), a.s("id"))
			if m == nil {
				return nil, word("This message is not here")
			}
			l := []M{}
			r, err := e.db.x.Query("SELECT who, got, read, played FROM receipts WHERE chat = ? AND id = ? ORDER BY read DESC, got DESC", m.Chat, m.ID)
			if err == nil {
				type one struct {
					who          string
					got, rd, pl int64
				}
				var all []one
				for r.Next() {
					var x one
					if r.Scan(&x.who, &x.got, &x.rd, &x.pl) == nil {
						all = append(all, x)
					}
				}
				r.Close()
				for _, x := range all {
					l = append(l, M{"id": x.who, "name": e.name(x.who), "pic": e.face(x.who), "tint": tint(x.who), "got": x.got, "read": x.rd, "played": x.pl})
				}
			}
			return M{"msg": e.row(m), "who": l}, nil
		},
		"draft": func(e *Engine, a Args) (any, error) {
			e.db.needs(a.s("chat"))
			err := e.db.set("UPDATE chats SET draft = ? WHERE id = ?", a.s("text"), a.s("chat"))
			e.tellChat(a.s("chat"))
			return nil, err
		},
		"like": func(e *Engine, a Args) (any, error) {
			err := e.db.set("UPDATE chats SET liked = ? WHERE id = ?", a.b("on"), a.s("chat"))
			e.tellChat(a.s("chat"))
			return nil, err
		},
		"calls": func(e *Engine, a Args) (any, error) {
			r, err := e.db.x.Query("SELECT id, chat, who, video, me, result, time, secs FROM calls ORDER BY time DESC LIMIT 200")
			if err != nil {
				return nil, err
			}
			o := []M{}
			for r.Next() {
				var id, chat, who, result string
				var video, me bool
				var t, secs int64
				if r.Scan(&id, &chat, &who, &video, &me, &result, &t, &secs) == nil {
					o = append(o, M{"id": id, "chat": chat, "from": who, "video": video, "me": me, "result": result, "time": t, "secs": secs})
				}
			}
			r.Close()
			for _, c := range o {
				id := c["chat"].(string)
				c["name"], c["pic"], c["tint"] = e.name(id), e.face(id), tint(id)
			}
			return o, nil
		},
	})
}

func turn(l []*Msg) []*Msg {
	for i, j := 0, len(l)-1; i < j; i, j = i+1, j-1 {
		l[i], l[j] = l[j], l[i]
	}
	return l
}

// unread is how many chats have something new, for the number on the icon.
func (e *Engine) unread() int64 {
	return e.db.num("SELECT COUNT(*) FROM chats WHERE (unread > 0 OR marked = 1) AND archived = 0 AND hidden = 0 AND kind IN ('person', 'group', 'list') AND NOT (muted < 0 OR muted > ?)", now())
}
