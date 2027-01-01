package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// rawChat is the chat of a message as WhatsApp names it, which may be a hidden number.
func (e *Engine) rawChat(m *Msg) types.JID {
	s := m.Data.In
	if s == "" {
		s = m.Chat
	}
	j, _ := types.ParseJID(s)
	return j
}

func (e *Engine) rawFrom(m *Msg) types.JID {
	s := m.Data.From
	if s == "" {
		s = m.Sender
	}
	j, _ := types.ParseJID(s)
	return j
}

func (e *Engine) infoOf(m *Msg) *types.MessageInfo {
	i := &types.MessageInfo{ID: m.ID, Timestamp: time.Unix(m.Time, 0), ServerID: types.MessageServerID(m.Data.Server)}
	i.Chat, i.Sender, i.IsFromMe, i.IsGroup = e.rawChat(m), e.rawFrom(m), m.Me, kindOf(m.Chat) == "group"
	return i
}

func (e *Engine) newID() string {
	if !e.demo && e.wire != nil && e.wire.cli != nil {
		return string(e.wire.cli.GenerateMessageID())
	}
	b := make([]byte, 9)
	rand.Read(b)
	return "3EB0" + strings.ToUpper(hex.EncodeToString(b))
}

// draft1 begins a message of mine.
func (e *Engine) draft1(chat, kind, text string) *Msg {
	m := &Msg{Chat: chat, ID: e.newID(), Sender: e.me(), Me: true, Time: now(), Kind: kind, Text: text, Seen: true}
	if c := e.db.needs(chat); c != nil && c.Timer > 0 && chat != statusID && c.Kind != "channel" {
		m.Data.Timer = c.Timer
		m.Till = m.Time + c.Timer
	}
	return m
}

// answer says what the message replies to.
func (e *Engine) answer(m *Msg, a Args) {
	id := a.s("reply")
	if id == "" {
		return
	}
	in := a.s("replyIn")
	if in == "" {
		in = m.Chat
	}
	q := e.db.msg(in, id)
	if q == nil {
		return
	}
	m.Data.Reply = &Reply{ID: id, Who: e.rawFrom(q).String(), Kind: q.Kind, Text: q.Data.short(q.Kind, q.Text)}
	if in != m.Chat {
		m.Data.Reply.Chat = in
	}
	if q.Data.Media != nil {
		m.Data.Reply.Thumb = q.Data.Media.Thumb
	}
}

// name1 turns @Name into the number that WhatsApp wants, and notes whom it is.
func (e *Engine) name1(m *Msg, l []Args) {
	g := e.group(m.Chat)
	for _, p := range l {
		id, name := p.s("id"), p.s("name")
		if id == "" || name == "" || !strings.Contains(m.Text, "@"+name) {
			continue
		}
		if g != nil {
			if x := g.member(id); x != nil && x.As != "" {
				id = x.As
			}
		}
		m.Text = strings.ReplaceAll(m.Text, "@"+name, "@"+strings.SplitN(id, "@", 2)[0])
		m.Data.Mentions = append(m.Data.Mentions, id)
	}
}

// around builds what goes with a message: the one that it answers to, who is named.
func (e *Engine) around(m *Msg) *waE2E.ContextInfo {
	c := &waE2E.ContextInfo{}
	some := false
	if r := m.Data.Reply; r != nil {
		in := r.Chat
		if in == "" {
			in = m.Chat
		}
		c.StanzaID, c.Participant = proto.String(r.ID), proto.String(r.Who)
		if in != m.Chat {
			c.RemoteJID = proto.String(in)
		}
		q := &waE2E.Message{Conversation: proto.String(r.Text)}
		if o := e.db.msg(in, r.ID); o != nil && o.Raw != nil {
			x := &waE2E.Message{}
			if proto.Unmarshal(o.Raw, x) == nil {
				q = strip(x)
			}
		}
		c.QuotedMessage = q
		some = true
	}
	if len(m.Data.Mentions) > 0 {
		c.MentionedJID, some = m.Data.Mentions, true
	}
	if m.Data.Forward > 0 {
		c.IsForwarded, c.ForwardingScore, some = proto.Bool(true), proto.Uint32(uint32(m.Data.Forward)), true
	}
	if m.Data.Timer > 0 {
		c.Expiration, some = proto.Uint32(uint32(m.Data.Timer)), true
		if ch := e.db.chat(m.Chat); ch != nil && ch.TimerAt > 0 {
			c.EphemeralSettingTimestamp = proto.Int64(ch.TimerAt)
		}
	}
	if !some {
		return nil
	}
	return c
}

// surround puts it into a message, whatever its kind is.
func surround(x *waE2E.Message, c *waE2E.ContextInfo) {
	switch {
	case x.ExtendedTextMessage != nil:
		x.ExtendedTextMessage.ContextInfo = c
	case x.ImageMessage != nil:
		x.ImageMessage.ContextInfo = c
	case x.VideoMessage != nil:
		x.VideoMessage.ContextInfo = c
	case x.PtvMessage != nil:
		x.PtvMessage.ContextInfo = c
	case x.AudioMessage != nil:
		x.AudioMessage.ContextInfo = c
	case x.DocumentMessage != nil:
		x.DocumentMessage.ContextInfo = c
	case x.StickerMessage != nil:
		x.StickerMessage.ContextInfo = c
	case x.ContactMessage != nil:
		x.ContactMessage.ContextInfo = c
	case x.ContactsArrayMessage != nil:
		x.ContactsArrayMessage.ContextInfo = c
	case x.LocationMessage != nil:
		x.LocationMessage.ContextInfo = c
	case x.PollCreationMessage != nil:
		x.PollCreationMessage.ContextInfo = c
	case x.PollCreationMessageV3 != nil:
		x.PollCreationMessageV3.ContextInfo = c
	case x.EventMessage != nil:
		x.EventMessage.ContextInfo = c
	}
}

// strip leaves only the message itself, for quoting and for passing on.
func strip(x *waE2E.Message) *waE2E.Message {
	surround(x, nil)
	x.MessageContextInfo, x.SenderKeyDistributionMessage = nil, nil
	return x
}

// compose builds from a message here what is sent. Files are uploaded on the way.
func (e *Engine) compose(c *whatsmeow.Client, m *Msg) (*waE2E.Message, string, error) {
	d := &m.Data
	ctx := e.around(m)
	x := &waE2E.Message{}
	if m.Raw != nil && m.Kind != "text" { // passed on, or sent before: the files are there already
		if proto.Unmarshal(m.Raw, x) == nil {
			surround(x, ctx)
			return x, "", nil
		}
	}
	switch m.Kind {
	case "text":
		if ctx == nil && d.Link == nil && d.Colour == "" {
			x.Conversation = proto.String(m.Text)
			return x, "", nil
		}
		t := &waE2E.ExtendedTextMessage{Text: proto.String(m.Text), ContextInfo: ctx}
		if l := d.Link; l != nil {
			t.MatchedText, t.Title, t.Description = proto.String(l.URL), proto.String(l.Title), proto.String(l.Text)
			if b, err := os.ReadFile(l.Thumb); err == nil && l.Thumb != "" {
				t.JPEGThumbnail = b
			}
		}
		if d.Colour != "" {
			t.BackgroundArgb, t.TextArgb = proto.Uint32(argb(d.Colour)), proto.Uint32(0xffffffff)
			t.Font = waE2E.ExtendedTextMessage_SYSTEM.Enum()
		}
		x.ExtendedTextMessage = t
	case "photo", "film", "sound", "voice", "file", "sticker":
		return e.composeFile(c, m, ctx)
	case "person":
		var l []*waE2E.ContactMessage
		for _, p := range d.People {
			l = append(l, &waE2E.ContactMessage{DisplayName: proto.String(p.Name), Vcard: proto.String(p.Card)})
		}
		if len(l) == 1 {
			l[0].ContextInfo = ctx
			x.ContactMessage = l[0]
		} else {
			x.ContactsArrayMessage = &waE2E.ContactsArrayMessage{DisplayName: proto.String(fmt.Sprintf("%d contacts", len(l))), Contacts: l, ContextInfo: ctx}
		}
	case "place":
		x.LocationMessage = &waE2E.LocationMessage{DegreesLatitude: proto.Float64(d.Place.Lat), DegreesLongitude: proto.Float64(d.Place.Lon), Name: proto.String(d.Place.Name), Address: proto.String(d.Place.Text), ContextInfo: ctx}
	case "poll":
		x = c.BuildPollCreation(d.Poll.Name, d.Poll.Options, d.Poll.Many)
		if d.Poll.Many == 1 { // only one answer: what the newer programs send
			x.PollCreationMessageV3, x.PollCreationMessage = x.PollCreationMessage, nil
		}
		surround(x, ctx)
	case "event":
		secret := make([]byte, 32)
		rand.Read(secret)
		v := &waE2E.EventMessage{Name: proto.String(d.Event.Name), StartTime: proto.Int64(d.Event.Start), ContextInfo: ctx, IsCanceled: proto.Bool(d.Event.Off)}
		if d.Event.Text != "" {
			v.Description = proto.String(d.Event.Text)
		}
		if d.Event.End > 0 {
			v.EndTime = proto.Int64(d.Event.End)
		}
		if d.Event.Place != "" {
			v.Location = &waE2E.LocationMessage{Name: proto.String(d.Event.Place), DegreesLatitude: proto.Float64(0), DegreesLongitude: proto.Float64(0)}
		}
		x.EventMessage, x.MessageContextInfo = v, &waE2E.MessageContextInfo{MessageSecret: secret}
	default:
		return nil, "", word("This kind of message cannot be sent")
	}
	return x, "", nil
}

func argb(s string) uint32 {
	var n uint32
	fmt.Sscanf(strings.TrimPrefix(s, "#"), "%x", &n)
	return n&0xffffff | 0xff000000
}

// post shows a message at once and sends it when its turn comes.
func (e *Engine) post(m *Msg) M {
	e.db.put(m)
	if m.Chat != statusID {
		e.db.set("UPDATE chats SET time = ?, hidden = 0, draft = '' WHERE id = ?", m.Time, m.Chat)
	}
	e.tellMsg(m, true)
	if m.Chat == statusID {
		e.tell("statuses", nil)
	} else {
		e.tellChat(m.Chat)
	}
	e.mu.Lock()
	e.out1[m.Chat+"/"+m.ID] = true
	e.mu.Unlock()
	go func() { e.queue <- func() { e.deliver(m) } }()
	return M{"id": m.ID}
}

func (e *Engine) deliver(m *Msg) {
	defer func() {
		e.mu.Lock()
		delete(e.out1, m.Chat+"/"+m.ID)
		e.mu.Unlock()
	}()
	if x := e.db.msg(m.Chat, m.ID); x == nil || x.Gone { // deleted while it waited
		return
	}
	if e.demo {
		e.act(m)
		return
	}
	fail := func(err error) {
		e.db.set("UPDATE messages SET status = -1 WHERE n = ?", m.N)
		e.tell("status", M{"chat": m.Chat, "id": m.ID, "status": -1, "why": plain(err)})
		e.tellChat(m.Chat)
		if m.Chat == statusID {
			e.tell("statuses", nil)
		}
	}
	for !e.wire.cli.WaitForConnection(30 * time.Second) { // no line: it waits, as on the phone
		if e.ctx.Err() != nil || e.wire.cli.Store.ID == nil {
			return
		}
	}
	x, handle, err := e.compose(e.wire.cli, m)
	if err != nil {
		fail(err)
		return
	}
	m.Raw, _ = proto.Marshal(x)
	e.db.set("UPDATE messages SET raw = ? WHERE n = ?", m.Raw, m.N)
	to, err := types.ParseJID(m.Chat)
	if err != nil {
		fail(err)
		return
	}
	r, err := e.wire.cli.SendMessage(e.ctx, to, x, whatsmeow.SendRequestExtra{ID: types.MessageID(m.ID), MediaHandle: handle})
	if err != nil {
		fail(err)
		return
	}
	m.Time = r.Timestamp.Unix()
	if o := e.db.msg(m.Chat, m.ID); o != nil { // the answer to it may be here already
		o.Data.From = r.Sender.ToNonAD().String()
		o.Data.Server = int(r.ServerID)
		if c := r.Chat.ToNonAD().String(); !r.Chat.IsEmpty() && c != m.Chat {
			o.Data.In = c
		}
		e.db.data(o)
		if o.Status < 1 {
			o.Status = 1
		}
		if m.Till > 0 {
			o.Till = m.Time + m.Data.Timer
		}
		e.db.set("UPDATE messages SET status = MAX(status, 1), time = ?, till = ? WHERE n = ?", m.Time, o.Till, o.N)
		e.tell("status", M{"chat": m.Chat, "id": m.ID, "status": o.Status, "time": m.Time})
	}
	if m.Chat != statusID {
		e.db.set("UPDATE chats SET time = MAX(time, ?) WHERE id = ?", m.Time, m.Chat)
		e.tellChat(m.Chat)
	}
}

// needs1 gives the messages with these ids.
func (e *Engine) needs1(chat string, ids []string) ([]*Msg, error) {
	var o []*Msg
	for _, id := range ids {
		if m := e.db.msg(chat, id); m != nil {
			o = append(o, m)
		}
	}
	if len(o) == 0 {
		return nil, word("This message is not here")
	}
	return o, nil
}

// read tells WhatsApp that a chat is read, up to what is here.
func (e *Engine) read(chat string) error {
	c := e.db.chat(chat)
	if c == nil || chat == statusID {
		return nil
	}
	l := e.db.msgs("WHERE chat = ? AND seen = 0 AND me = 0 AND kind NOT IN ('note', 'quiet') ORDER BY time DESC LIMIT 400", chat)
	if len(l) == 0 && c.Unread == 0 && !c.Marked {
		return nil
	}
	e.db.set("UPDATE messages SET seen = 1 WHERE chat = ? AND seen = 0", chat)
	e.db.set("UPDATE chats SET unread = 0, marked = 0, called = 0 WHERE id = ?", chat)
	e.tellChat(chat)
	if e.demo {
		return nil
	}
	cli, err := e.cli()
	if err != nil {
		return err
	}
	if c.Kind == "channel" {
		var n []types.MessageServerID
		for _, m := range l {
			if m.Data.Server > 0 {
				n = append(n, types.MessageServerID(m.Data.Server))
			}
		}
		if j, err := types.ParseJID(chat); err == nil && len(n) > 0 {
			return cli.NewsletterMarkViewed(e.ctx, j, n)
		}
		return nil
	}
	if c.Marked {
		at, k := e.span(chat)
		go e.patch(chat, func(j types.JID) appstate.PatchInfo { return appstate.BuildMarkChatAsRead(j, true, at, k) })
	}
	type to struct{ chat, who types.JID }
	by := map[to][]types.MessageID{}
	for _, m := range l {
		k := to{e.rawChat(m), types.EmptyJID}
		if c.Kind == "group" {
			k.who = e.rawFrom(m)
		}
		by[k] = append(by[k], types.MessageID(m.ID))
	}
	for k, ids := range by {
		for len(ids) > 0 {
			n := min(len(ids), 100)
			if err := cli.MarkRead(e.ctx, ids[:n], time.Now(), k.chat, k.who); err != nil {
				return err
			}
			ids = ids[n:]
		}
	}
	return nil
}

func init() {
	add(map[string]Act{
		// send {chat, text, reply, replyIn, mentions: [{id, name}], link: {url, title, text, thumb}}
		"send": func(e *Engine, a Args) (any, error) {
			t := strings.TrimRight(a.s("text"), " \n\t")
			if strings.TrimSpace(t) == "" {
				return nil, word("There is nothing to send")
			}
			m := e.draft1(a.s("chat"), "text", t)
			e.answer(m, a)
			e.name1(m, a.things("mentions"))
			if l, ok := a["link"].(map[string]any); ok {
				x := Args(l)
				m.Data.Link = &Link{URL: x.s("url"), Title: x.s("title"), Text: x.s("text"), Thumb: x.s("thumb")}
			}
			return e.post(m), nil
		},
		// files {chat, files: [{path, as: auto|file|sticker|gif, text}], reply}
		"files": func(e *Engine, a Args) (any, error) {
			o := []M{}
			for i, f := range a.things("files") {
				m, err := e.pack(a.s("chat"), f.s("path"), f.s("as"), f.s("text"), a.b("hd"))
				if err != nil {
					return nil, err
				}
				if a.b("once") && (m.Kind == "photo" || m.Kind == "film" && !m.Data.Media.Round) {
					m.Data.Media.Once = true
				}
				if i == 0 {
					e.answer(m, a)
				}
				e.name1(m, a.things("mentions"))
				o = append(o, e.post(m))
			}
			if len(o) == 0 {
				return nil, word("There is nothing to send")
			}
			return o, nil
		},
		"voice": func(e *Engine, a Args) (any, error) {
			m, err := e.pack(a.s("chat"), a.s("path"), "voice", "", false)
			if err != nil {
				return nil, err
			}
			e.answer(m, a)
			return e.post(m), nil
		},
		// cards {chat, ids}
		"cards": func(e *Engine, a Args) (any, error) {
			m := e.draft1(a.s("chat"), "person", "")
			for _, id := range a.list("ids") {
				n := strings.TrimPrefix(e.name(id), "~")
				p := card(n, writeCard(n, id))
				m.Data.People = append(m.Data.People, p)
			}
			if len(m.Data.People) == 0 {
				return nil, word("There is nothing to send")
			}
			e.answer(m, a)
			return e.post(m), nil
		},
		"place": func(e *Engine, a Args) (any, error) {
			m := e.draft1(a.s("chat"), "place", "")
			m.Data.Place = &Place{Lat: a.f("lat"), Lon: a.f("lon"), Name: a.s("name"), Text: a.s("text")}
			e.answer(m, a)
			return e.post(m), nil
		},
		// poll {chat, name, options, many}
		"poll": func(e *Engine, a Args) (any, error) {
			p := &Poll{Name: strings.TrimSpace(a.s("name")), Many: 1}
			had := map[string]bool{}
			for _, o := range a.list("options") {
				if o = strings.TrimSpace(o); o != "" && !had[o] {
					had[o] = true
					p.Options = append(p.Options, o)
				}
			}
			if a.b("many") {
				p.Many = 0
			}
			if p.Name == "" || len(p.Options) < 2 || len(p.Options) > 12 {
				return nil, word("A poll needs a question and two to twelve answers")
			}
			m := e.draft1(a.s("chat"), "poll", "")
			m.Data.Poll = p
			e.answer(m, a)
			return e.post(m), nil
		},
		"event": func(e *Engine, a Args) (any, error) {
			if strings.TrimSpace(a.s("name")) == "" || a.n("start") == 0 {
				return nil, word("An event needs a name and a day")
			}
			m := e.draft1(a.s("chat"), "event", "")
			m.Data.Event = &Event{Name: a.s("name"), Text: a.s("text"), Place: a.s("place"), Start: a.n("start"), End: a.n("end")}
			return e.post(m), nil
		},
		// vote {chat, id, picks: the answers}
		"vote": func(e *Engine, a Args) (any, error) {
			l, err := e.needs1(a.s("chat"), []string{a.s("id")})
			if err != nil {
				return nil, err
			}
			m, picks := l[0], a.list("picks")
			if err := e.net(func(c *whatsmeow.Client) error {
				x, err := c.BuildPollVote(e.ctx, e.infoOf(m), picks)
				if err != nil {
					return err
				}
				_, err = c.SendMessage(e.ctx, e.rawChat(m), x)
				return err
			}); err != nil {
				return nil, err
			}
			var h [][]byte
			for _, p := range picks {
				b, _ := hex.DecodeString(optionHash(p))
				h = append(h, b)
			}
			e.voted(e.db, m.Chat, m.ID, e.me(), h, now(), false)
			return nil, nil
		},
		// react {chat, id, emoji}: nothing takes it away
		"react": func(e *Engine, a Args) (any, error) {
			l, err := e.needs1(a.s("chat"), []string{a.s("id")})
			if err != nil {
				return nil, err
			}
			m, t := l[0], a.s("emoji")
			if err := e.net(func(c *whatsmeow.Client) error {
				if kindOf(m.Chat) == "channel" {
					return c.NewsletterSendReaction(e.ctx, e.rawChat(m), types.MessageServerID(m.Data.Server), t, "")
				}
				from := e.rawFrom(m)
				if m.Me {
					from = c.Store.GetJID().ToNonAD()
				}
				to := e.rawChat(m)
				if m.Chat == statusID && !m.Me { // it goes only to who made the status
					_, err := c.SendMessage(e.ctx, types.StatusBroadcastJID, c.BuildReaction(to, from, types.MessageID(m.ID), t))
					return err
				}
				_, err := c.SendMessage(e.ctx, to, c.BuildReaction(to, from, types.MessageID(m.ID), t))
				return err
			}); err != nil {
				return nil, err
			}
			if kindOf(m.Chat) == "channel" {
				e.db.keep("tap/"+m.Chat+"/"+m.ID, t)
			}
			e.react(e.db, m.Chat, m.ID, e.me(), t, now(), false)
			return nil, nil
		},
		// words {chat, id}: the text of a message as one edits it; edit {chat, id, text, mentions}
		"words": func(e *Engine, a Args) (any, error) {
			l, err := e.needs1(a.s("chat"), []string{a.s("id")})
			if err != nil {
				return nil, err
			}
			who, ids := e.mentions(&l[0].Data)
			t, o := l[0].Text, []M{}
			for n, name := range who {
				t = strings.ReplaceAll(t, "@"+n, "@"+name)
				o = append(o, M{"id": ids[n], "name": name})
			}
			return M{"text": t, "mentions": o}, nil
		},
		"edit": func(e *Engine, a Args) (any, error) {
			l, err := e.needs1(a.s("chat"), []string{a.s("id")})
			if err != nil {
				return nil, err
			}
			m := l[0]
			if !m.Me || now()-m.Time > 15*60 && !e.demo {
				return nil, word("A message can be changed only within 15 minutes")
			}
			m.Text, m.Data.Mentions = strings.TrimSpace(a.s("text")), nil
			if m.Text == "" && m.Kind == "text" {
				return nil, word("There is nothing to send")
			}
			e.name1(m, a.things("mentions"))
			var x *waE2E.Message
			if m.Kind == "text" {
				c := &waE2E.ContextInfo{MentionedJID: m.Data.Mentions}
				x = &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String(m.Text), ContextInfo: c}}
				if len(m.Data.Mentions) == 0 {
					x = &waE2E.Message{Conversation: proto.String(m.Text)}
				}
			} else {
				x = &waE2E.Message{}
				if m.Raw == nil || proto.Unmarshal(m.Raw, x) != nil {
					return nil, word("This message cannot be changed")
				}
				switch {
				case x.ImageMessage != nil:
					x.ImageMessage.Caption = proto.String(m.Text)
				case x.VideoMessage != nil:
					x.VideoMessage.Caption = proto.String(m.Text)
				case x.DocumentMessage != nil:
					x.DocumentMessage.Caption = proto.String(m.Text)
				default:
					return nil, word("This message cannot be changed")
				}
			}
			if err := e.net(func(c *whatsmeow.Client) error {
				to := e.rawChat(m)
				_, err := c.SendMessage(e.ctx, to, c.BuildEdit(to, types.MessageID(m.ID), x))
				return err
			}); err != nil {
				return nil, err
			}
			m.Edited = true
			if firstLink(m.Text) == "" {
				m.Data.Link = nil
			}
			m.Raw, _ = proto.Marshal(x)
			_, err = e.db.put(m)
			e.tellMsg(m, false)
			e.tellChat(m.Chat)
			return nil, err
		},
		// delete {chat, ids, all: for everybody}
		"delete": func(e *Engine, a Args) (any, error) {
			l, err := e.needs1(a.s("chat"), a.list("ids"))
			if err != nil {
				return nil, err
			}
			for _, m := range l {
				if a.b("all") {
					if m.Status > 0 || !m.Me {
						if err := e.net(func(c *whatsmeow.Client) error {
							from := types.EmptyJID
							if !m.Me { // an admin takes away what somebody else wrote
								from = e.rawFrom(m)
							}
							to := e.rawChat(m)
							_, err := c.SendMessage(e.ctx, to, c.BuildRevoke(to, from, types.MessageID(m.ID)))
							return err
						}); err != nil {
							return nil, err
						}
					}
					e.revoked(e.db, m.Chat, m.ID, false)
					continue
				}
				if m.Status > 0 || !m.Me {
					err := e.patch(m.Chat, func(j types.JID) appstate.PatchInfo {
						me, who := "0", "0"
						if m.Me {
							me = "1"
						} else if kindOf(m.Chat) == "group" {
							who = e.rawFrom(m).String()
						}
						return appstate.PatchInfo{Type: appstate.WAPatchRegularHigh, Mutations: []appstate.MutationInfo{{Index: []string{appstate.IndexDeleteMessageForMe, e.rawChat(m).String(), m.ID, me, who}, Version: 3,
							Value: &waSyncAction.SyncActionValue{DeleteMessageForMeAction: &waSyncAction.DeleteMessageForMeAction{DeleteMedia: proto.Bool(true), MessageTimestamp: proto.Int64(m.Time)}}}}}
					})
					if err != nil && kindOf(m.Chat) != "channel" {
						return nil, err
					}
				}
				e.sweep("n = ?", m.N)
				e.tell("gone", M{"chat": m.Chat, "id": m.ID})
			}
			e.tellChat(a.s("chat"))
			if a.s("chat") == statusID {
				e.tell("statuses", nil)
			}
			return nil, nil
		},
		// star {chat, ids, on}
		"star": func(e *Engine, a Args) (any, error) {
			l, err := e.needs1(a.s("chat"), a.list("ids"))
			if err != nil {
				return nil, err
			}
			for _, m := range l {
				if err := e.net(func(c *whatsmeow.Client) error {
					from := e.rawChat(m) // which means nobody in particular
					if kindOf(m.Chat) == "group" && !m.Me {
						from = e.rawFrom(m)
					}
					return c.SendAppState(e.ctx, appstate.BuildStar(e.rawChat(m), from, types.MessageID(m.ID), m.Me, a.b("on")))
				}); err != nil {
					return nil, err
				}
				e.db.set("UPDATE messages SET star = ? WHERE n = ?", a.b("on"), m.N)
				e.tellMsg(e.db.msg(m.Chat, m.ID), false)
			}
			return nil, nil
		},
		// stick {chat, id, secs}: at the top of the chat for everybody; 0 takes it down
		"stick": func(e *Engine, a Args) (any, error) {
			l, err := e.needs1(a.s("chat"), []string{a.s("id")})
			if err != nil {
				return nil, err
			}
			m, secs := l[0], a.n("secs")
			if err := e.net(func(c *whatsmeow.Client) error {
				k := waE2E.PinInChatMessage_UNPIN_FOR_ALL
				if secs > 0 {
					k = waE2E.PinInChatMessage_PIN_FOR_ALL
				}
				x := &waE2E.Message{PinInChatMessage: &waE2E.PinInChatMessage{Key: e.keyOf(m), Type: &k, SenderTimestampMS: proto.Int64(time.Now().UnixMilli())}}
				if secs > 0 {
					x.MessageContextInfo = &waE2E.MessageContextInfo{MessageAddOnDurationInSecs: proto.Uint32(uint32(secs))}
				}
				_, err := c.SendMessage(e.ctx, e.rawChat(m), x)
				return err
			}); err != nil {
				return nil, err
			}
			till := int64(0)
			if secs > 0 {
				till = now() + secs
			}
			e.db.set("UPDATE messages SET pin = ? WHERE n = ?", till, m.N)
			e.tellMsg(e.db.msg(m.Chat, m.ID), false)
			e.tell("pins", M{"chat": m.Chat})
			return nil, nil
		},
		// forward {chat, ids, to, text}
		"forward": func(e *Engine, a Args) (any, error) {
			l, err := e.needs1(a.s("chat"), a.list("ids"))
			if err != nil {
				return nil, err
			}
			for _, to := range a.list("to") {
				for _, m := range l {
					if m.Gone || m.Kind == "note" || m.Kind == "once" || m.Kind == "waits" || m.Kind == "other" || m.Kind == "call" {
						continue
					}
					n := e.draft1(to, m.Kind, m.Text)
					t := n.Data.Timer
					n.Data = m.Data
					n.Data.Timer, n.Data.Reply, n.Data.From, n.Data.In, n.Data.Server, n.Data.Views, n.Data.Taps, n.Data.Push = t, nil, "", "", 0, 0, nil, ""
					n.Data.Mentions = nil
					if !m.Me || m.Data.Forward > 0 {
						n.Data.Forward = m.Data.Forward + 1
					}
					if n.Data.Media != nil {
						c := *n.Data.Media
						n.Data.Media = &c
					}
					if m.Raw != nil {
						x := &waE2E.Message{}
						if proto.Unmarshal(m.Raw, x) == nil {
							n.Raw, _ = proto.Marshal(strip(x))
						}
					}
					if m.Kind == "poll" { // a new poll with the same question
						n.Raw = nil
					}
					if kindOf(to) == "channel" {
						n.Raw = nil
					}
					e.post(n)
				}
				if t := strings.TrimSpace(a.s("text")); t != "" {
					e.post(e.draft1(to, "text", t))
				}
			}
			return nil, nil
		},
		// resend {chat, id}: once more what did not go out
		"resend": func(e *Engine, a Args) (any, error) {
			l, err := e.needs1(a.s("chat"), []string{a.s("id")})
			if err != nil {
				return nil, err
			}
			m := l[0]
			if !m.Me || m.Status > 0 {
				return nil, nil
			}
			m.Status, m.Time = 0, now()
			e.db.set("UPDATE messages SET status = 0, time = ? WHERE n = ?", m.Time, m.N)
			e.tell("status", M{"chat": m.Chat, "id": m.ID, "status": 0})
			e.mu.Lock()
			busy := e.out1[m.Chat+"/"+m.ID]
			e.out1[m.Chat+"/"+m.ID] = true
			e.mu.Unlock()
			if !busy {
				go func() { e.queue <- func() { e.deliver(m) } }()
			}
			return nil, nil
		},
		// typing {chat, on, voice}
		"typing": func(e *Engine, a Args) (any, error) {
			k := kindOf(a.s("chat"))
			if e.demo || k != "person" && k != "group" {
				return nil, nil
			}
			j, err := types.ParseJID(a.s("chat"))
			if err != nil {
				return nil, err
			}
			c, err := e.cli()
			if err != nil {
				return nil, nil
			}
			st, md := types.ChatPresencePaused, types.ChatPresenceMediaText
			if a.b("on") {
				st = types.ChatPresenceComposing
			}
			if a.b("voice") {
				md = types.ChatPresenceMediaAudio
			}
			return nil, c.SendChatPresence(e.ctx, j, st, md)
		},
		// older {chat}: ask the phone for what was before
		"older": func(e *Engine, a Args) (any, error) {
			if e.demo {
				e.db.set("UPDATE chats SET whole = 1 WHERE id = ?", a.s("chat"))
				e.tell("older", M{"chat": a.s("chat"), "n": 0})
				return nil, nil
			}
			if kindOf(a.s("chat")) == "channel" {
				return nil, e.channelOlder(a.s("chat"))
			}
			l := e.db.msgs("WHERE chat = ? AND kind NOT IN ('note', 'quiet') ORDER BY time, n LIMIT 1", a.s("chat"))
			if len(l) == 0 {
				return nil, nil
			}
			c, err := e.cli()
			if err != nil {
				return nil, err
			}
			_, err = c.SendPeerMessage(e.ctx, c.BuildHistorySyncRequest(e.infoOf(l[0]), 50))
			return nil, err
		},
		// played {chat, id}: I heard this voice message
		"played": func(e *Engine, a Args) (any, error) {
			l, err := e.needs1(a.s("chat"), []string{a.s("id")})
			if err != nil {
				return nil, err
			}
			m := l[0]
			if m.Me || m.Status == 4 {
				return nil, nil
			}
			e.db.set("UPDATE messages SET status = 4 WHERE n = ?", m.N)
			e.tell("status", M{"chat": m.Chat, "id": m.ID, "status": 4})
			return nil, e.net(func(c *whatsmeow.Client) error {
				return c.MarkRead(e.ctx, []types.MessageID{types.MessageID(m.ID)}, time.Now(), e.rawChat(m), e.rawFrom(m), types.ReceiptTypePlayed)
			})
		},
		// preview {url}: what a page says of itself
		"preview": func(e *Engine, a Args) (any, error) {
			u := firstLink(a.s("text"))
			if u == "" || e.db.setting("previews", "true") != "true" {
				return nil, nil
			}
			if e.demo {
				return &Link{URL: u, Title: "astraOS", Text: "A desktop that is all yours", Thumb: ""}, nil
			}
			l, err := e.pageOf(u)
			if err != nil || l == nil {
				return M{}, nil
			}
			return l, nil
		},
		// export {chat, path}: the chat as a text
		"export": func(e *Engine, a Args) (any, error) { return nil, e.export(a.s("chat"), a.s("path")) },
	})
}

func (e *Engine) export(chat, path string) error {
	if path == "" {
		return errors.New("no path")
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fmt.Fprintf(f, "%s\n\n", e.name(chat))
	last := int64(0)
	for {
		l := e.db.msgs("WHERE chat = ? AND kind != 'quiet' AND n > ? ORDER BY n LIMIT 500", chat, last)
		if len(l) == 0 {
			return f.Sync()
		}
		for _, m := range l {
			last = m.N
			at := time.Unix(m.Time, 0).Format("2006-01-02 15:04")
			x := e.line1(m)
			if n, ok := x["note"].(M); ok {
				t := n["text"].(string)
				for _, s := range n["args"].([]string) {
					t = strings.Replace(t, "{}", s, 1)
				}
				fmt.Fprintf(f, "%s  %s\n", at, t)
				continue
			}
			who := strings.TrimPrefix(e.name(m.Sender), "~")
			if m.Me {
				who = e.pushName()
			}
			ids, _ := e.mentions(&m.Data)
			t := bareLines(m.Text, ids)
			if m.Gone {
				t = "(deleted)"
			} else if m.Kind != "text" {
				k := "(" + m.Kind
				if m.Data.Media != nil && m.Data.Media.Name != "" {
					k += ": " + m.Data.Media.Name
				}
				t = strings.TrimSpace(k + ") " + t)
			}
			fmt.Fprintf(f, "%s  %s: %s\n", at, who, t)
		}
	}
}

func bareLines(s string, who map[string]string) string {
	var b strings.Builder
	for _, p := range rich(s, who, nil) {
		b.WriteString(p.Text)
	}
	return b.String()
}
