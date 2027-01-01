package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func open(t *testing.T) *Engine {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	e, err := NewEngine(ctx, t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	e.mute = true
	e.wire = &Wire{waits: map[string]chan *events.MediaRetry{}, code: make(chan string, 1)}
	t.Cleanup(func() { stop(); time.Sleep(20 * time.Millisecond); e.db.Close() })
	return e
}

// news1 takes the news that came since the last time.
func (e *Engine) news1() []M {
	e.say.Lock()
	defer e.say.Unlock()
	n := e.news
	e.news = nil
	return n
}

// ask sends an order as the app does, through JSON and back.
func ask(t *testing.T, e *Engine, do string, kv ...any) any {
	t.Helper()
	v, err := try(e, do, kv...)
	if err != nil {
		t.Fatalf("%s: %v", do, err)
	}
	return v
}

func try(e *Engine, do string, kv ...any) (any, error) {
	m := M{"do": do}
	for i := 0; i < len(kv); i += 2 {
		m[kv[i].(string)] = kv[i+1]
	}
	b, _ := json.Marshal(m)
	var a Args
	json.Unmarshal(b, &a)
	f := acts[do]
	if f == nil {
		return nil, fmt.Errorf("no order %q", do)
	}
	v, err := f(e, a)
	if err != nil {
		return nil, err
	}
	b, err = json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var o any
	json.Unmarshal(b, &o)
	return o, nil
}

func dig(t *testing.T, v any, path ...any) any {
	t.Helper()
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				t.Fatalf("no %v in %v", p, v)
			}
			v = m[k]
		case int:
			l, ok := v.([]any)
			if !ok || k >= len(l) {
				t.Fatalf("no %v in %v", p, v)
			}
			v = l[k]
		}
	}
	return v
}

func in(chat, who, id string, at int64, m *waE2E.Message) *events.Message {
	c, _ := types.ParseJID(chat)
	w, _ := types.ParseJID(who)
	return (&events.Message{Info: types.MessageInfo{ID: id, Timestamp: time.Unix(at, 0), PushName: "Pat",
		MessageSource: types.MessageSource{Chat: c, Sender: w, IsFromMe: who == demoMe, IsGroup: strings.HasSuffix(chat, "@g.us")}}, RawMessage: m}).UnwrapRaw()
}

func TestTexts(t *testing.T) {
	who, ids := map[string]string{"39333": "Marta"}, map[string]string{"39333": "39333@s.whatsapp.net"}
	flat := func(s string) string {
		var b strings.Builder
		for _, p := range rich(s, who, ids) {
			k := ""
			for _, x := range []struct {
				on bool
				c  string
			}{{p.Bold, "b"}, {p.Italic, "i"}, {p.Strike, "s"}, {p.Mono, "m"}} {
				if x.on {
					k += x.c
				}
			}
			if p.Link != "" {
				k += "<" + p.Link + ">"
			}
			fmt.Fprintf(&b, "[%s|%s]", k, p.Text)
		}
		return b.String()
	}
	for in, want := range map[string]string{
		"plain":                   "[|plain]",
		"a *bold* b":              "[|a ][b|bold][| b]",
		"*_both_*":                "[bi|both]",
		"2*3*4":                   "[|2*3*4]",
		"* one\n- two":            "[|•  one\n•  two]",
		"~x~ `y*z*`":              "[s|x][| ][m|y*z*]",
		"```a *b*```":             "[m|a *b*]",
		"see https://a.it/x_y_z.": "[|see ][<https://a.it/x_y_z>|https://a.it/x_y_z][|.]",
		"astraos.it!":             "[<https://astraos.it>|astraos.it][|!]",
		"to a.b@c.it":             "[|to ][<mailto:a.b@c.it>|a.b@c.it]",
		"hi @39333.":              "[|hi ][<wa:39333@s.whatsapp.net>|@Marta][|.]",
		"hi @12345678":            "[|hi @12345678]",
		"*unfinished":             "[|*unfinished]",
		"è*una*prova":             "[|è*una*prova]",
		"*è* sì":                  "[b|è][| sì]",
		"(https://it.org/a_(b))":  "[|(][<https://it.org/a_(b)>|https://it.org/a_(b)][|)]",
	} {
		if g := flat(in); g != want {
			t.Errorf("%q\n  is %s\nwant %s", in, g, want)
		}
	}
	for s, n := range map[string]int{"😍": 1, "👍🏽": 1, "❤️": 1, "👨‍👩‍👧": 1, "🇮🇹": 1, "😀😀😀": 3, "a😀": 0, "": 0, "ok": 0} {
		if g := faces(s); g != n {
			t.Errorf("faces(%q) is %d, not %d", s, g, n)
		}
	}
	for s, w := range map[string]string{"393331234567": "+39 333 123 4567", "12125550100": "+1 212 555 0100", "4915112345678": "+49 151 123 456 78", "Ada": "Ada"} {
		if g := phone(s); g != w {
			t.Errorf("phone(%s) is %s, not %s", s, g, w)
		}
	}
	if g := firstLink("look at www.astraos.it/a, please"); g != "https://www.astraos.it/a" {
		t.Error(g)
	}
	c := card("", writeCard("Ada; Lovelace", "393331234567@s.whatsapp.net"))
	if len(c.Phones) != 1 || c.Phones[0].ID != "393331234567@s.whatsapp.net" || !strings.HasPrefix(c.Name, "Ada") {
		t.Errorf("%+v", c)
	}
	if h := whatsmeow.HashPollOptions([]string{"Cake 🍰"}); fmt.Sprintf("%x", h[0]) != optionHash("Cake 🍰") {
		t.Error("votes are counted with another hash")
	}
	if c := inviteCode("https://chat.whatsapp.com/AbC123?mode=x"); c != "AbC123" {
		t.Error(c)
	}
	if c := inviteCode("https://whatsapp.com/channel/0029Va"); c != "0029Va" {
		t.Error(c)
	}
}

func TestMessages(t *testing.T) {
	e := open(t)
	chat, at := num(50), now()-500
	take := func(id string, m *waE2E.Message) { e.take(e.db, in(chat, chat, id, at, m), false); at++ }
	take("A1", &waE2E.Message{Conversation: proto.String("hello *there*")})
	c := e.db.chat(chat)
	if c == nil || c.Unread != 1 || c.Time != at-1 {
		t.Fatalf("%+v", c)
	}
	take("A1", &waE2E.Message{Conversation: proto.String("hello *there*")}) // the same again
	if c = e.db.chat(chat); c.Unread != 1 {
		t.Error("a message counted twice")
	}
	key := &waCommon.MessageKey{RemoteJID: &chat, ID: proto.String("A1"), FromMe: proto.Bool(false)}
	take("A2", &waE2E.Message{ReactionMessage: &waE2E.ReactionMessage{Key: key, Text: proto.String("👍")}})
	m := ask(t, e, "messages", "chat", chat)
	if n := len(dig(t, m, "messages").([]any)); n != 1 {
		t.Fatalf("%d messages", n)
	}
	if g := dig(t, m, "messages", 0, "taps", 0, "emoji"); g != "👍" {
		t.Error(g)
	}
	if g := dig(t, m, "messages", 0, "rich", 1, "bold"); g != true {
		t.Error(g)
	}
	take("A3", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_MESSAGE_EDIT.Enum(), Key: key, EditedMessage: &waE2E.Message{Conversation: proto.String("hello again")}}})
	if x := e.db.msg(chat, "A1"); x.Text != "hello again" || !x.Edited {
		t.Errorf("%+v", x)
	}
	if l := ask(t, e, "search", "text", "AGAIN").([]any); len(l) != 1 {
		t.Error("search finds", len(l))
	}
	if l := ask(t, e, "search", "text", "%").([]any); len(l) != 0 {
		t.Error("a sign finds everything")
	}
	take("A4", &waE2E.Message{ProtocolMessage: &waE2E.ProtocolMessage{Type: waE2E.ProtocolMessage_REVOKE.Enum(), Key: key}})
	if x := e.db.msg(chat, "A1"); !x.Gone || x.Text != "" || x.Raw != nil {
		t.Errorf("a deleted message is still there: %+v", x)
	}
	if l := ask(t, e, "search", "text", "again").([]any); len(l) != 0 {
		t.Error("a deleted message is found")
	}
	// a quoted one, in the words of the other
	take("A5", &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("yes"), ContextInfo: &waE2E.ContextInfo{StanzaID: proto.String("ZZ"), Participant: proto.String(demoMe), QuotedMessage: &waE2E.Message{Conversation: proto.String("shall we?")}}}})
	r := ask(t, e, "messages", "chat", chat)
	l := dig(t, r, "messages").([]any)
	if x := l[len(l)-1]; dig(t, x, "reply", "text") != "shall we?" || dig(t, x, "reply", "me") != true {
		t.Error(x)
	}
	// seen once: nothing of it is kept
	e.take(e.db, in(chat, chat, "A6", at, &waE2E.Message{ViewOnceMessageV2: &waE2E.FutureProofMessage{Message: &waE2E.Message{ImageMessage: &waE2E.ImageMessage{Caption: proto.String("secret")}}}}), false)
	if x := e.db.msg(chat, "A6"); x == nil || x.Kind != "once" || x.Text != "" || x.Raw != nil || x.Data.Media != nil {
		t.Errorf("%+v", x)
	}
	// messages that vanish
	take("A7", &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("soon gone"), ContextInfo: &waE2E.ContextInfo{Expiration: proto.Uint32(3600)}}})
	x := e.db.msg(chat, "A7")
	if x.Till != x.Time+3600 {
		t.Error(x.Till)
	}
	e.db.set("UPDATE messages SET till = 1 WHERE n = ?", x.N)
	e.vanish()
	if e.db.msg(chat, "A7") != nil {
		t.Error("it did not vanish")
	}
	// reading
	ask(t, e, "front", "on", true, "chat", chat)
	time.Sleep(50 * time.Millisecond)
	if c = e.db.chat(chat); c.Unread != 0 {
		t.Error("still unread:", c.Unread)
	}
	e.news1()
	take("A8", &waE2E.Message{Conversation: proto.String("while I look")})
	for _, n := range e.news1() {
		if n["on"] == "ring" {
			t.Error("it rings for what is on the screen")
		}
	}
	ask(t, e, "front", "on", false)
	take("A9", &waE2E.Message{Conversation: proto.String("ping")})
	e.db.set("UPDATE messages SET time = ? WHERE id = 'A9'", now())
	rang := false
	for _, n := range e.news1() {
		rang = rang || n["on"] == "ring"
	}
	if !rang {
		t.Error("no notification")
	}
}

func TestGroups(t *testing.T) {
	e := open(t)
	g := "120363000000000077@g.us"
	j, _ := types.ParseJID(g)
	me, _ := types.ParseJID(demoMe)
	a, _ := types.ParseJID(num(51))
	hid, _ := types.ParseJID("99887766554433@lid")
	b, _ := types.ParseJID(num(52))
	e.joined(&types.GroupInfo{JID: j, GroupName: types.GroupName{Name: "Choir"}, AddressingMode: types.AddressingModeLID, Participants: []types.GroupParticipant{{JID: me, IsAdmin: true}, {JID: a}, {JID: hid, PhoneNumber: b, LID: hid}}})
	e.person(e.db, num(52), "Bea", "Bea", "", "")
	if n := e.name(e.canon(hid)); n != "Bea" {
		t.Error("a hidden number stays hidden:", n)
	}
	r := ask(t, e, "group", "chat", g)
	if len(dig(t, r, "people").([]any)) != 3 || dig(t, r, "admin") != true {
		t.Error(r)
	}
	// sent: named people get the number that this group uses
	ask(t, e, "send", "chat", g, "text", "@Bea sings", "mentions", []M{{"id": num(52), "name": "Bea"}})
	l := e.db.msgs("WHERE chat = ? AND kind = 'text'", g)
	if len(l) != 1 || l[0].Text != "@99887766554433 sings" || l[0].Data.Mentions[0] != "99887766554433@lid" {
		t.Fatalf("%+v", l[0])
	}
	if w := ask(t, e, "words", "chat", g, "id", l[0].ID); dig(t, w, "text") != "@Bea sings" {
		t.Error(w)
	}
	x := e.around(l[0])
	if x == nil || len(x.MentionedJID) != 1 {
		t.Error(x)
	}
	// somebody mentions me although the group is quiet
	ask(t, e, "mute", "chat", g, "till", -1)
	e.news1()
	e.take(e.db, in(g, num(51), "G2", now(), &waE2E.Message{Conversation: proto.String("quiet")}), false)
	e.take(e.db, in(g, num(51), "G3", now(), &waE2E.Message{ExtendedTextMessage: &waE2E.ExtendedTextMessage{Text: proto.String("@393330000001 come"), ContextInfo: &waE2E.ContextInfo{MentionedJID: []string{demoMe}}}}), false)
	n := 0
	for _, x := range e.news1() {
		if x["on"] == "ring" {
			n++
		}
	}
	if n != 1 {
		t.Error("it rings", n, "times")
	}
	if c := e.db.chat(g); c.Unread != 2 || !c.Called {
		t.Errorf("%+v", c)
	}
	// people come and go
	e.regroup(&events.GroupInfo{JID: j, Sender: &me, Timestamp: time.Now(), Leave: []types.JID{a}, Name: &types.GroupName{Name: "Big choir"}})
	if h := e.group(g); len(h.People) != 2 || h.Name != "Big choir" || e.name(g) != "Big choir" {
		t.Errorf("%+v", h)
	}
	e.regroup(&events.GroupInfo{JID: j, Sender: &me, Timestamp: time.Now().Add(time.Second), Leave: []types.JID{me}})
	if !e.db.chat(g).Away {
		t.Error("I am still in it")
	}
	// receipts: read only when everybody has read
	e2 := open(t)
	e2.joined(&types.GroupInfo{JID: j, Participants: []types.GroupParticipant{{JID: me}, {JID: a}, {JID: b}}})
	e2.db.put(&Msg{Chat: g, ID: "R", Sender: demoMe, Me: true, Time: now(), Kind: "text", Text: "x", Status: 1})
	for i, w := range []types.JID{a, b} {
		e2.receipt(&events.Receipt{MessageSource: types.MessageSource{Chat: j, Sender: w, IsGroup: true}, MessageIDs: []types.MessageID{"R"}, Timestamp: time.Now(), Type: types.ReceiptTypeRead})
		want := []int{1, 3}[i]
		if s := e2.db.msg(g, "R").Status; s != want {
			t.Errorf("after %d the status is %d", i+1, s)
		}
	}
}

// Two chats with one person, one under a hidden number, become one.
func TestUnite(t *testing.T) {
	e := open(t)
	lid, pn := "5566778899@lid", num(60)
	e.take(e.db, in(pn, pn, "U1", now()-100, &waE2E.Message{Conversation: proto.String("one")}), true)
	e.take(e.db, in(lid, lid, "U2", now()-50, &waE2E.Message{Conversation: proto.String("two")}), true)
	a, _ := types.ParseJID(lid)
	b, _ := types.ParseJID(pn)
	e.twin(a, b)
	e.unite()
	if e.db.chat(lid) != nil || len(e.db.msgs("WHERE chat = ? AND sender = ?", pn, pn)) != 2 {
		t.Error("they are still two")
	}
	e.take(e.db, in(lid, lid, "U3", now(), &waE2E.Message{Conversation: proto.String("three")}), true)
	m := e.db.msg(pn, "U3")
	if m == nil || m.Data.In != lid || e.rawChat(m).String() != lid {
		t.Errorf("%+v", m)
	}
}

func TestDemo(t *testing.T) {
	e := open(t)
	e.stage()
	all := ask(t, e, "communities").([]any)
	if len(all) != 1 || len(dig(t, all[0], "groups").([]any)) < 2 || dig(t, all[0], "groups", 0, "main") != true {
		t.Errorf("%v", all)
	}
	for _, f := range []string{"", "unread", "groups", "liked", "archived", "channels"} {
		l := dig(t, ask(t, e, "chats", "filter", f), "chats").([]any)
		if len(l) == 0 {
			t.Error("nothing in", f)
		}
	}
	r := ask(t, e, "messages", "chat", num(10), "limit", 20)
	if len(dig(t, r, "messages").([]any)) != 20 || dig(t, r, "more") != true || dig(t, r, "later") != false {
		t.Error("pages")
	}
	first := dig(t, r, "messages", 0, "n")
	r2 := ask(t, e, "messages", "chat", num(10), "before", first, "limit", 20)
	l := dig(t, r2, "messages").([]any)
	if len(l) != 20 || dig(t, l[19], "n").(float64) >= first.(float64) {
		t.Error("the page before")
	}
	for _, do := range []string{"starred", "calls", "statuses", "stickers", "people", "blocked", "privacy", "room", "me", "settings", "state", "audience"} {
		ask(t, e, do)
	}
	for _, k := range []string{"media", "files", "links", "voice"} {
		ask(t, e, "kept", "chat", num(10), "kind", k)
	}
	// every kind that can be sent, and what is built of it
	p := filepath.Join(t.TempDir(), "a.png")
	img := image.NewNRGBA(image.Rect(0, 0, 3000, 1500))
	for i := range img.Pix {
		img.Pix[i] = byte(i)
	}
	img.Set(1, 1, color.Black)
	os.WriteFile(p, pngOf(img), 0o600)
	doc := filepath.Join(t.TempDir(), "note.txt")
	os.WriteFile(doc, []byte("hello"), 0o600)
	to := num(11)
	ask(t, e, "send", "chat", to, "text", "hi", "reply", "DEMO0002")
	ask(t, e, "files", "chat", to, "files", []M{{"path": p, "text": "a picture"}, {"path": doc}, {"path": p, "as": "file"}})
	ask(t, e, "cards", "chat", to, "ids", []string{num(12)})
	ask(t, e, "place", "chat", to, "lat", 1.5, "lon", 2.5, "name", "Here")
	ask(t, e, "poll", "chat", to, "name", "When?", "options", []string{"Now", "Later", "Now"})
	ask(t, e, "event", "chat", to, "name", "Party", "start", now()+1000)
	h := dig(t, ask(t, e, "stickers"), 0, "hash")
	ask(t, e, "sticker", "chat", to, "hash", h)
	kinds := map[string]int{}
	for _, m := range e.db.msgs("WHERE chat = ? AND me = 1 AND time > ?", to, now()-60) {
		kinds[m.Kind]++
		if m.Kind == "photo" {
			if d := m.Data.Media; d.W != 1600 || d.H != 800 || !there(d.Path) || d.Thumb == "" {
				t.Errorf("%+v", d)
			}
		}
		if m.Data.Media == nil {
			if x, _, err := e.compose(&whatsmeow.Client{}, m); err != nil {
				t.Error(m.Kind, err)
			} else if k, _, _ := e.content(x); k != m.Kind {
				t.Errorf("a %s comes back as %q", m.Kind, k)
			}
		}
	}
	if fmt.Sprint(kinds) != "map[event:1 file:2 person:1 photo:1 place:1 poll:1 sticker:1 text:1]" {
		t.Error(kinds)
	}
	if _, err := try(e, "send", "chat", to, "text", "  \n"); err == nil {
		t.Error("an empty message goes out")
	}
	ask(t, e, "vote", "chat", num(10), "id", pollIn(e), "picks", []string{"Fruit"})
	if o := e.pollRow(e.db.msg(num(10), pollIn(e))); o["voters"] != 2 {
		t.Error(o)
	}
	ask(t, e, "react", "chat", num(10), "id", "DEMO0002", "emoji", "🙏")
	ask(t, e, "star", "chat", num(10), "ids", []string{"DEMO0002"}, "on", true)
	ask(t, e, "stick", "chat", num(10), "id", "DEMO0002", "secs", 86400)
	if len(ask(t, e, "pinned", "chat", num(10)).([]any)) != 1 || len(ask(t, e, "starred").([]any)) != 1 {
		t.Error("star or pin")
	}
	// (what somebody else wrote is marked as passed on, one's own words are not)
	for _, id := range []string{"DEMO0001", "DEMO0002"} {
		was, want := e.db.msg(num(10), id), 0
		if !was.Me {
			want = 1
		}
		ask(t, e, "forward", "chat", num(10), "ids", []string{id}, "to", []string{num(12), num(13)})
		if m := e.db.msgs("WHERE chat = ? AND me = 1 ORDER BY n DESC LIMIT 1", num(13))[0]; m.Data.Forward != want || m.Text != was.Text {
			t.Errorf("%s: %+v", id, m)
		}
	}
	if e.db.msg(num(10), "DEMO0001").Me == e.db.msg(num(10), "DEMO0002").Me {
		t.Error("the demo has only one side")
	}
	x := filepath.Join(t.TempDir(), "chat.txt")
	ask(t, e, "export", "chat", demoGroup, "path", x)
	if b, _ := os.ReadFile(x); !strings.Contains(string(b), "Leo Conti made the group “Mountain weekend”") || !strings.Contains(string(b), "Sofia Greco: I can take") {
		t.Error(string(b))
	}
	ask(t, e, "clear", "chat", num(10), "keep", true)
	if len(e.db.msgs("WHERE chat = ?", num(10))) != 1 {
		t.Error("clear")
	}
	ask(t, e, "remove", "chat", num(12))
	ask(t, e, "archive", "chat", num(11), "on", true)
	id := dig(t, ask(t, e, "newgroup", "name", "New", "people", []string{num(10), num(11)}), "id").(string)
	ask(t, e, "setgroup", "chat", id, "name", "Newer", "announce", true, "about", "x")
	ask(t, e, "members", "chat", id, "who", []string{num(11)}, "what", "remove")
	if r := ask(t, e, "group", "chat", id); dig(t, r, "name") != "Newer" || len(dig(t, r, "people").([]any)) != 2 {
		t.Error(r)
	}
	ask(t, e, "leave", "chat", id)
	ask(t, e, "status", "text", "hello", "colour", "#112233")
	if r := ask(t, e, "statuses"); len(dig(t, r, "mine").([]any)) != 1 || len(dig(t, r, "others").([]any)) != 4 {
		t.Error(r)
	}
	ask(t, e, "tidy", "days", 0)
	time.Sleep(3500 * time.Millisecond) // answers
	if m := e.db.msgs("WHERE chat = ? AND me = 0 AND time > ?", num(13), now()-30); len(m) != 0 {
		t.Error("somebody answers what was passed on")
	}
}

func pollIn(e *Engine) string {
	return e.db.one("SELECT id FROM messages WHERE chat = ? AND kind = 'poll'", num(10))
}

func TestPhotos(t *testing.T) {
	e := open(t)
	// a photo that was taken with the camera on its side
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	for x := 0; x < 40; x++ {
		for y := 0; y < 20; y++ {
			img.Set(x, y, color.White)
			if x < 20 {
				img.Set(x, y, color.Black)
			}
		}
	}
	b, _ := jpegOf(img, 95)
	ex := []byte("Exif\x00\x00II*\x00\x08\x00\x00\x00\x01\x00\x12\x01\x03\x00\x01\x00\x00\x00\x06\x00\x00\x00\x00\x00\x00\x00")
	b = append(append([]byte{0xff, 0xd8, 0xff, 0xe1, 0, byte(len(ex) + 2)}, ex...), b[2:]...)
	p := filepath.Join(t.TempDir(), "side.jpg")
	os.WriteFile(p, b, 0o600)
	o, err := e.open1(p)
	if err != nil {
		t.Fatal(err)
	}
	if o.Bounds().Dx() != 20 || o.Bounds().Dy() != 40 {
		t.Fatal(o.Bounds())
	}
	if r, _, _, _ := o.At(10, 5).RGBA(); r > 0x4000 {
		t.Error("the top should be black")
	}
	if r, _, _, _ := o.At(10, 35).RGBA(); r < 0xc000 {
		t.Error("the bottom should be white")
	}
}

func TestPages(t *testing.T) {
	a, b, c := metas(`<html><head><title>No</title><meta property="og:title" content="It&#39;s  here"><meta content='Words' name="description"><meta property=og:image content="/a.png"></head>`)
	if a != "It's here" || b != "Words" || c != "/a.png" {
		t.Error(a, b, c)
	}
	if _, err := get(context.Background(), "http://127.0.0.1:9/", 100); err == nil || !strings.Contains(err.Error(), "not on the internet") {
		t.Error("a preview knocks at this computer:", err)
	}
}

// The tools of the image: only where they are.
func TestSounds(t *testing.T) {
	e := open(t)
	p := filepath.Join(t.TempDir(), "a.wav")
	os.WriteFile(p, hum(3), 0o600)
	if _, err := e.run("ffmpeg", "-version"); err != nil {
		t.Skip("no ffmpeg")
	}
	m, err := e.pack(num(10), p, "voice", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if d := m.Data.Media; math3(d.Secs-3) > 0.1 || len(d.Wave) != 64 || d.Mime != "audio/ogg; codecs=opus" {
		t.Errorf("%+v", d)
	}
	v := filepath.Join(t.TempDir(), "a.mkv")
	if _, err := e.run("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=1920x1080:rate=10:duration=2", "-pix_fmt", "yuv420p", v); err != nil {
		t.Fatal(err)
	}
	m, err = e.pack(num(10), v, "", "a film", false)
	if err != nil {
		t.Fatal(err)
	}
	if d := m.Data.Media; m.Kind != "film" || d.W != 1280 || d.H != 720 || d.Thumb == "" || d.Mime != "video/mp4" {
		t.Errorf("%s %+v", m.Kind, d)
	}
	pn := filepath.Join(t.TempDir(), "s.png")
	os.WriteFile(pn, e.demoSticker(5), 0o600)
	m, err = e.pack(num(10), pn, "sticker", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(m.Data.Media.Path); string(b[8:12]) != "WEBP" {
		t.Error("no webp")
	}
}

func math3(f float64) float64 {
	if f < 0 {
		return -f
	}
	return f
}

// What the app writes comes through whole: the number of the question does not
// take the place of the name of what is asked about.
func TestLine(t *testing.T) {
	e := open(t)
	say := func(line string) M {
		var a Args
		if err := json.Unmarshal([]byte(line), &a); err != nil {
			t.Fatal(err)
		}
		e.news1()
		e.do(a)
		for _, m := range e.news1() {
			if m["ask"] != nil {
				return m
			}
		}
		t.Fatalf("no answer to %s", line)
		return nil
	}
	m := say(`{"ask": 7, "do": "person", "id": "` + num(10) + `"}`)
	if p, ok := m["ok"].(M); !ok || p["id"] != num(10) || p["name"] == "" || fmt.Sprint(m["ask"]) != "7" {
		t.Fatalf("person: %v", m)
	}
	if m := say(`{"ask": 8, "do": "nothing"}`); m["bad"] == nil || fmt.Sprint(m["ask"]) != "8" {
		t.Fatalf("no such order: %v", m)
	}
}

// A film of oneself is a square, and goes out as what WhatsApp draws in a circle; one to look at once says so.
func TestRoundAndOnce(t *testing.T) {
	e := open(t)
	if _, err := e.run("ffmpeg", "-version"); err != nil {
		t.Skip("no ffmpeg")
	}
	v := filepath.Join(t.TempDir(), "a.mp4")
	if _, err := e.run("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "testsrc=size=640x360:rate=10:duration=2", "-pix_fmt", "yuv420p", v); err != nil {
		t.Fatal(err)
	}
	m, err := e.pack(num(11), v, "note", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if d := m.Data.Media; m.Kind != "film" || !d.Round || d.W != 480 || d.H != 480 || d.Secs < 1.5 {
		t.Errorf("%s %+v", m.Kind, d)
	}
}

// What ffmpeg says in words is what ffprobe says in numbers.
func TestSaid(t *testing.T) {
	e := open(t)
	if _, err := e.run("ffmpeg", "-version"); err != nil {
		t.Skip("no ffmpeg")
	}
	d := t.TempDir()
	a, b, o := filepath.Join(d, "a.mp4"), filepath.Join(d, "b.mp4"), filepath.Join(d, "c.ogg")
	for _, l := range [][]string{
		{"-f", "lavfi", "-i", "testsrc=size=640x360:rate=10:duration=2", "-f", "lavfi", "-i", "sine=duration=2", "-pix_fmt", "yuv420p", a},
		{"-display_rotation", "90", "-i", a, "-c", "copy", b},
		{"-f", "lavfi", "-i", "sine=duration=3", "-ar", "48000", "-c:a", "libopus", o},
	} {
		if _, err := e.run("ffmpeg", append([]string{"-v", "error", "-y"}, l...)...); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{a, b, o} {
		e.tool = ""
		p, err := e.probe(f)
		e.tool = "ffmpeg"
		q, err1 := e.probe(f)
		if err != nil || err1 != nil || p.W != q.W || p.H != q.H || p.Film != q.Film || p.Sound != q.Sound || p.Format != q.Format || math3(p.Secs-q.Secs) > 0.1 {
			t.Errorf("%s: %+v, in words %+v", filepath.Base(f), p, q)
		}
	}
}
