package main

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

func sortBy(l []M, k string) {
	sort.SliceStable(l, func(i, j int) bool { return l[i][k].(int64) > l[j][k].(int64) })
}

func hasChild(n *waBinary.Node, tag string) bool {
	if n == nil {
		return false
	}
	for _, c := range n.GetChildren() {
		if c.Tag == tag {
			return true
		}
	}
	return false
}

// called: somebody rings. Talking is not possible from here, but one sees it and can refuse.
func (e *Engine) called(v types.BasicCallMeta, film, group bool) {
	who := v.CallCreator
	if who.IsEmpty() {
		who = v.From
	}
	e.twin(who, v.CallCreatorAlt)
	id := e.canon(who)
	chat := id
	if !v.GroupJID.IsEmpty() {
		chat, group = v.GroupJID.String(), true
	}
	if id == e.me() {
		return
	}
	e.db.set("INSERT OR IGNORE INTO calls VALUES (?, ?, ?, ?, 0, 'rings', ?, 0)", v.CallID, chat, id, film, v.Timestamp.Unix())
	if time.Since(v.Timestamp) > time.Minute {
		e.db.set("UPDATE calls SET result = 'missed' WHERE id = ?", v.CallID)
		return
	}
	e.mu.Lock()
	e.rings[v.CallID] = v.From
	e.mu.Unlock()
	e.tell("call", M{"id": v.CallID, "chat": chat, "from": id, "name": strings.TrimPrefix(e.name(id), "~"), "where": e.name(chat), "pic": e.face(id), "tint": tint(id), "video": film, "group": group})
}

func (e *Engine) keepChannel(v *types.NewsletterMetadata, in bool) string {
	id := v.ID.String()
	e.db.needs(id)
	t := &v.ThreadMeta
	e.db.set("UPDATE chats SET name = ?, away = ? WHERE id = ?", t.Name.Text, !in, id)
	role := types.NewsletterRoleGuest
	if v.ViewerMeta != nil {
		role = v.ViewerMeta.Role
		m := int64(0)
		if v.ViewerMeta.Mute == types.NewsletterMuteOn {
			m = -1
		}
		e.db.set("UPDATE chats SET muted = ? WHERE id = ?", m, id)
	}
	mine := role == types.NewsletterRoleAdmin || role == types.NewsletterRoleOwner
	e.db.set("UPDATE chats SET closed = ? WHERE id = ?", !mine, id)
	e.db.keep("channel/"+id, fmt.Sprintf("%d\n%s\n%v\n%s\n%s", t.SubscriberCount, role, t.VerificationState == types.NewsletterVerificationStateVerified, t.InviteCode, t.Description.Text))
	e.forget(id)
	u := t.Preview.URL
	if u == "" && t.Preview.DirectPath != "" {
		u = "https://pps.whatsapp.net" + t.Preview.DirectPath
	}
	if u != "" && e.db.one("SELECT pic FROM faces WHERE id = ?", id) != t.Preview.ID {
		go e.guard("channel", func() {
			if b, err := get(e.ctx, u, 4<<20); err == nil {
				f := e.at("faces", safe(id)+"-"+safe(t.Preview.ID)+".jpg")
				if os.WriteFile(f, b, 0o600) == nil {
					e.setFacePath(id, t.Preview.ID, f)
				}
			}
		})
	}
	return id
}

// channels learns which channels I follow, and what is new in them.
func (e *Engine) channels() {
	c, err := e.cli()
	if err != nil {
		return
	}
	l, err := c.GetSubscribedNewsletters(e.ctx)
	if err != nil {
		return
	}
	in := map[string]bool{}
	for _, v := range l {
		in[e.keepChannel(v, true)] = true
	}
	for _, id := range e.db.col("SELECT id FROM chats WHERE kind = 'channel' AND away = 0") {
		if !in[id] {
			e.db.set("UPDATE chats SET away = 1 WHERE id = ?", id)
		}
	}
	for _, v := range l {
		if m, err := c.GetNewsletterMessages(e.ctx, v.ID, &whatsmeow.GetNewsletterMessagesParams{Count: 20}); err == nil {
			e.channelNews(v.ID.String(), m)
		}
		time.Sleep(200 * time.Millisecond)
	}
	e.tell("chats", nil)
}

func (e *Engine) channelNews(id string, l []*types.NewsletterMessage) {
	c := e.db.needs(id)
	if c == nil {
		return
	}
	first := c.Time == 0
	for _, v := range l {
		key := string(v.MessageID)
		if key == "" {
			key = fmt.Sprint("server-", v.MessageServerID)
		}
		if old := e.db.msgs("WHERE chat = ? AND id = ?", id, key); len(old) > 0 {
			m := old[0]
			m.Data.Taps, m.Data.Views = v.ReactionCounts, max(v.ViewsCount, m.Data.Views)
			e.db.data(m)
			e.tellMsg(m, false)
			continue
		}
		if v.Message == nil {
			continue
		}
		kind, text, d := e.content(v.Message)
		if kind == "" {
			continue
		}
		d.Server, d.Views, d.Taps = int(v.MessageServerID), v.ViewsCount, v.ReactionCounts
		m := &Msg{Chat: id, ID: key, Sender: id, Time: v.Timestamp.Unix(), Kind: kind, Text: text, Data: d, Seen: first}
		m.Raw, _ = proto.Marshal(v.Message)
		fresh, _ := e.db.put(m)
		if fresh {
			e.db.set("UPDATE chats SET time = MAX(time, ?) WHERE id = ?", m.Time, id)
			if !first {
				e.db.set("UPDATE chats SET unread = unread + 1 WHERE id = ?", id)
			}
			e.tellMsg(m, true)
			if e.auto(m) && !first {
				go e.fetch(m.Chat, m.ID)
			}
		}
	}
	e.tellChat(id)
}

func (e *Engine) channelOlder(id string) error {
	c, err := e.cli()
	if err != nil {
		return err
	}
	j, err := types.ParseJID(id)
	if err != nil {
		return err
	}
	q := &whatsmeow.GetNewsletterMessagesParams{Count: 50}
	if l := e.db.msgs("WHERE chat = ? ORDER BY time, n LIMIT 1", id); len(l) > 0 && l[0].Data.Server > 0 {
		q.Before = types.MessageServerID(l[0].Data.Server)
	}
	l, err := c.GetNewsletterMessages(e.ctx, j, q)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		e.db.set("UPDATE chats SET whole = 1 WHERE id = ?", id)
	}
	un := e.db.num("SELECT unread FROM chats WHERE id = ?", id)
	e.channelNews(id, l)
	e.db.set("UPDATE chats SET unread = ? WHERE id = ?", un, id)
	e.tell("older", M{"chat": id, "n": len(l)})
	return nil
}

func (e *Engine) channelRow(id string) M {
	r := M{"id": id, "name": e.name(id), "pic": e.face(id), "tint": tint(id), "people": "0", "role": "guest", "real": false, "link": "", "about": ""}
	if p := strings.SplitN(e.db.setting("channel/"+id, ""), "\n", 5); len(p) == 5 {
		r["people"], r["role"], r["real"], r["about"] = p[0], p[1], p[2] == "true", p[4]
		if p[3] != "" {
			r["link"] = "https://whatsapp.com/channel/" + p[3]
		}
	}
	c := e.db.chat(id)
	r["in"] = c != nil && !c.Away
	return r
}

func init() {
	add(map[string]Act{
		"channel": func(e *Engine, a Args) (any, error) { return e.channelRow(a.s("chat")), nil },
		// findchannel {link}
		"findchannel": func(e *Engine, a Args) (any, error) {
			if e.demo {
				return e.channelRow(demoChannel), nil
			}
			c, err := e.cli()
			if err != nil {
				return nil, err
			}
			v, err := c.GetNewsletterInfoWithInvite(e.ctx, inviteCode(a.s("link")))
			if err != nil {
				return nil, err
			}
			old := e.db.chat(v.ID.String())
			id := e.keepChannel(v, old != nil && !old.Away)
			return e.channelRow(id), nil
		},
		// follow {chat, on}
		"follow": func(e *Engine, a Args) (any, error) {
			j, err := types.ParseJID(a.s("chat"))
			if err != nil {
				return nil, err
			}
			if err := e.net(func(c *whatsmeow.Client) error {
				if a.b("on") {
					return c.FollowNewsletter(e.ctx, j)
				}
				return c.UnfollowNewsletter(e.ctx, j)
			}); err != nil {
				return nil, err
			}
			e.db.set("UPDATE chats SET away = ? WHERE id = ?", !a.b("on"), a.s("chat"))
			e.tell("chats", nil)
			if !e.demo {
				go e.guard("channels", e.channels)
			}
			return nil, nil
		},
		// newchannel {name, about, pic}
		"newchannel": func(e *Engine, a Args) (any, error) {
			if strings.TrimSpace(a.s("name")) == "" {
				return nil, word("The channel needs a name")
			}
			c, err := e.cli()
			if err != nil {
				return nil, err
			}
			q := whatsmeow.CreateNewsletterParams{Name: strings.TrimSpace(a.s("name")), Description: a.s("about")}
			if p := a.s("pic"); p != "" {
				img, err := e.open1(p)
				if err != nil {
					return nil, err
				}
				if q.Picture, err = jpegOf(square(img, 640), 88); err != nil {
					return nil, err
				}
			}
			v, err := c.CreateNewsletter(e.ctx, q)
			if err != nil {
				return nil, err
			}
			id := e.keepChannel(v, true)
			e.db.set("UPDATE chats SET time = ? WHERE id = ?", now(), id)
			e.tell("chats", nil)
			return M{"id": id}, nil
		},
		// refuse {id}: do not take a call
		"refuse": func(e *Engine, a Args) (any, error) {
			e.mu.Lock()
			from, ok := e.rings[a.s("id")]
			delete(e.rings, a.s("id"))
			e.mu.Unlock()
			e.db.set("UPDATE calls SET result = 'refused' WHERE id = ?", a.s("id"))
			e.tell("call", M{"id": a.s("id"), "over": true})
			if !ok {
				return nil, nil
			}
			return nil, e.net(func(c *whatsmeow.Client) error { return c.RejectCall(e.ctx, from, a.s("id")) })
		},
		// statuses: who has something, the unseen first
		"statuses": func(e *Engine, _ Args) (any, error) {
			by, order := map[string][]*Msg{}, []string{}
			for _, m := range e.db.msgs("WHERE chat = ? AND gone = 0 AND time > ? ORDER BY time", statusID, now()-86400) {
				if by[m.Sender] == nil {
					order = append(order, m.Sender)
				}
				by[m.Sender] = append(by[m.Sender], m)
			}
			o, mine := []M{}, []M{}
			for _, id := range order {
				l := by[id]
				un := 0
				for _, m := range l {
					if !m.Seen {
						un++
					}
				}
				r := M{"id": id, "name": strings.TrimPrefix(e.name(id), "~"), "pic": e.face(id), "tint": tint(id), "time": l[len(l)-1].Time, "unseen": un, "items": e.rows(l), "muted": e.db.setting("quiet/"+id, "") != ""}
				if id == e.me() {
					for _, m := range l {
						x := e.row(m)
						x["views"] = e.db.num("SELECT COUNT(*) FROM receipts WHERE chat = ? AND id = ? AND read > 0", statusID, m.ID)
						mine = append(mine, x)
					}
					continue
				}
				o = append(o, r)
			}
			sort.SliceStable(o, func(i, j int) bool {
				if a, b := o[i]["unseen"].(int) > 0, o[j]["unseen"].(int) > 0; a != b {
					return a
				}
				return o[i]["time"].(int64) > o[j]["time"].(int64)
			})
			return M{"mine": mine, "others": o}, nil
		},
		// seen {id}: I looked at a status
		"seen": func(e *Engine, a Args) (any, error) {
			m := e.db.msg(statusID, a.s("id"))
			if m == nil || m.Seen || m.Me {
				return nil, nil
			}
			e.db.set("UPDATE messages SET seen = 1 WHERE n = ?", m.N)
			e.db.set("UPDATE chats SET unread = 0 WHERE id = ?", statusID)
			e.tell("statuses", nil)
			return nil, e.net(func(c *whatsmeow.Client) error {
				return c.MarkRead(e.ctx, []types.MessageID{types.MessageID(m.ID)}, time.Now(), types.StatusBroadcastJID, e.rawFrom(m))
			})
		},
		// status {text, colour} or {path, text}
		"status": func(e *Engine, a Args) (any, error) {
			if p := a.s("path"); p != "" {
				m, err := e.pack(statusID, p, "auto", a.s("text"), false)
				if err != nil {
					return nil, err
				}
				if m.Kind == "film" && m.Data.Media.Secs > 91 {
					return nil, word("A film in the status can last 90 seconds at most")
				}
				if m.Kind == "file" || m.Kind == "sound" {
					return nil, word("Only pictures and films can be in the status")
				}
				return e.post(m), nil
			}
			t := strings.TrimSpace(a.s("text"))
			if t == "" {
				return nil, word("There is nothing to send")
			}
			m := e.draft1(statusID, "text", t)
			if m.Data.Colour = a.s("colour"); m.Data.Colour == "" {
				m.Data.Colour = "#5b3fd6"
			}
			return e.post(m), nil
		},
		// quiet {id, on}: do not show the statuses of somebody among the others
		"quiet": func(e *Engine, a Args) (any, error) {
			v := ""
			if a.b("on") {
				v = "1"
			}
			err := e.db.keep("quiet/"+a.s("id"), v)
			e.tell("statuses", nil)
			return nil, err
		},
		// audience: who sees my status, as the phone has it set
		"audience": func(e *Engine, _ Args) (any, error) {
			if e.demo {
				return M{"to": "contacts", "n": 0}, nil
			}
			c, err := e.cli()
			if err != nil {
				return nil, err
			}
			l, err := c.GetStatusPrivacy(e.ctx)
			for _, p := range l {
				if p.IsDefault || len(l) == 1 {
					return M{"to": string(p.Type), "n": len(p.List)}, nil
				}
			}
			return M{"to": "contacts", "n": 0}, err
		},
	})
}
