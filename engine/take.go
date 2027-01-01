package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

// contextOf is what a message says about its surroundings: what it answers to, who is named.
func contextOf(m *waE2E.Message) *waE2E.ContextInfo {
	for _, c := range []*waE2E.ContextInfo{
		m.GetExtendedTextMessage().GetContextInfo(), m.GetImageMessage().GetContextInfo(), m.GetVideoMessage().GetContextInfo(), m.GetPtvMessage().GetContextInfo(),
		m.GetAudioMessage().GetContextInfo(), m.GetDocumentMessage().GetContextInfo(), m.GetStickerMessage().GetContextInfo(), m.GetContactMessage().GetContextInfo(),
		m.GetContactsArrayMessage().GetContextInfo(), m.GetLocationMessage().GetContextInfo(), m.GetLiveLocationMessage().GetContextInfo(), pollOf(m).GetContextInfo(),
		m.GetGroupInviteMessage().GetContextInfo(), m.GetEventMessage().GetContextInfo(), m.GetTemplateMessage().GetContextInfo(), m.GetButtonsMessage().GetContextInfo(),
		m.GetListMessage().GetContextInfo(), m.GetInteractiveMessage().GetContextInfo(), m.GetButtonsResponseMessage().GetContextInfo(), m.GetListResponseMessage().GetContextInfo(),
		m.GetTemplateButtonReplyMessage().GetContextInfo(), m.GetInteractiveResponseMessage().GetContextInfo(),
	} {
		if c != nil {
			return c
		}
	}
	return nil
}

func pollOf(m *waE2E.Message) *waE2E.PollCreationMessage {
	for _, p := range []*waE2E.PollCreationMessage{m.GetPollCreationMessage(), m.GetPollCreationMessageV2(), m.GetPollCreationMessageV3(), m.GetPollCreationMessageV4().GetMessage().GetPollCreationMessage(), m.GetPollCreationMessageV4().GetMessage().GetPollCreationMessageV3(), m.GetPollCreationMessageV5(), m.GetPollCreationMessageV6()} {
		if p != nil {
			return p
		}
	}
	return nil
}

// optionHash is how a vote names what it is for.
func optionHash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func wave(b []byte) []float64 {
	o := make([]float64, 0, len(b))
	for _, v := range b {
		o = append(o, math.Min(float64(v)/100, 1))
	}
	return o
}

// content says what is in a message: its kind, its words, and the rest. An empty kind
// means that there is nothing to show.
func (e *Engine) content(m *waE2E.Message) (kind, text string, d Data) {
	if m == nil {
		return
	}
	c := contextOf(m)
	if c != nil {
		d.Mentions = c.GetMentionedJID()
		if c.GetIsForwarded() {
			d.Forward = max(1, int(c.GetForwardingScore()))
		}
		if q := c.GetQuotedMessage(); q != nil && c.GetStanzaID() != "" {
			k, t, qd := e.content(q)
			d.Reply = &Reply{ID: c.GetStanzaID(), Who: c.GetParticipant(), Kind: k, Text: qd.short(k, t)}
			if r := c.GetRemoteJID(); r == statusID {
				d.Reply.Chat = statusID
			}
			if qd.Media != nil {
				d.Reply.Thumb = qd.Media.Thumb
			}
		}
	}
	switch {
	case m.GetConversation() != "":
		return "text", m.GetConversation(), d
	case m.ExtendedTextMessage != nil:
		x := m.ExtendedTextMessage
		if u := x.GetMatchedText(); u != "" && (x.GetTitle() != "" || x.GetDescription() != "" || len(x.GetJPEGThumbnail()) > 0) {
			d.Link = &Link{URL: linkOf(u), Title: x.GetTitle(), Text: x.GetDescription(), Thumb: e.thumb(x.GetJPEGThumbnail())}
		}
		if x.BackgroundArgb != nil {
			d.Colour = fmt.Sprintf("#%06x", x.GetBackgroundArgb()&0xffffff)
		}
		return "text", x.GetText(), d
	case m.ImageMessage != nil:
		x := m.ImageMessage
		d.Media = &Media{Mime: x.GetMimetype(), Hash: hex.EncodeToString(x.GetFileSHA256()), Size: int64(x.GetFileLength()), W: int(x.GetWidth()), H: int(x.GetHeight()), Thumb: e.thumb(x.GetJPEGThumbnail())}
		return "photo", x.GetCaption(), d
	case m.VideoMessage != nil || m.PtvMessage != nil:
		x := m.VideoMessage
		if x == nil {
			x = m.PtvMessage
		}
		d.Media = &Media{Mime: x.GetMimetype(), Hash: hex.EncodeToString(x.GetFileSHA256()), Size: int64(x.GetFileLength()), W: int(x.GetWidth()), H: int(x.GetHeight()), Secs: float64(x.GetSeconds()), Gif: x.GetGifPlayback(), Round: m.PtvMessage != nil, Thumb: e.thumb(x.GetJPEGThumbnail())}
		return "film", x.GetCaption(), d
	case m.AudioMessage != nil:
		x := m.AudioMessage
		d.Media = &Media{Mime: x.GetMimetype(), Hash: hex.EncodeToString(x.GetFileSHA256()), Size: int64(x.GetFileLength()), Secs: float64(x.GetSeconds()), Wave: wave(x.GetWaveform())}
		if x.GetPTT() {
			return "voice", "", d
		}
		return "sound", x.GetCaption(), d
	case m.DocumentMessage != nil:
		x := m.DocumentMessage
		n := x.GetFileName()
		if n == "" {
			n = x.GetTitle()
		}
		d.Media = &Media{Name: n, Mime: x.GetMimetype(), Hash: hex.EncodeToString(x.GetFileSHA256()), Size: int64(x.GetFileLength()), Pages: int(x.GetPageCount()), Thumb: e.thumb(x.GetJPEGThumbnail())}
		return "file", x.GetCaption(), d
	case m.StickerMessage != nil:
		x := m.StickerMessage
		d.Media = &Media{Mime: x.GetMimetype(), Hash: hex.EncodeToString(x.GetFileSHA256()), Size: int64(x.GetFileLength()), W: int(x.GetWidth()), H: int(x.GetHeight()), Moves: x.GetIsAnimated()}
		return "sticker", "", d
	case m.ContactMessage != nil:
		d.People = []Card{card(m.ContactMessage.GetDisplayName(), m.ContactMessage.GetVcard())}
		return "person", "", d
	case m.ContactsArrayMessage != nil:
		for _, x := range m.ContactsArrayMessage.GetContacts() {
			d.People = append(d.People, card(x.GetDisplayName(), x.GetVcard()))
		}
		return "person", "", d
	case m.LocationMessage != nil:
		x := m.LocationMessage
		d.Place = &Place{Lat: x.GetDegreesLatitude(), Lon: x.GetDegreesLongitude(), Name: x.GetName(), Text: x.GetAddress(), Live: x.GetIsLive()}
		return "place", x.GetComment(), d
	case m.LiveLocationMessage != nil:
		x := m.LiveLocationMessage
		d.Place = &Place{Lat: x.GetDegreesLatitude(), Lon: x.GetDegreesLongitude(), Live: true}
		return "place", x.GetCaption(), d
	case pollOf(m) != nil:
		x := pollOf(m)
		d.Poll = &Poll{Name: x.GetName(), Many: int(x.GetSelectableOptionsCount())}
		for _, o := range x.GetOptions() {
			d.Poll.Options = append(d.Poll.Options, o.GetOptionName())
		}
		return "poll", "", d
	case m.EventMessage != nil:
		x := m.EventMessage
		d.Event = &Event{Name: x.GetName(), Text: x.GetDescription(), Start: x.GetStartTime(), End: x.GetEndTime(), Off: x.GetIsCanceled(), Place: strings.TrimSpace(x.GetLocation().GetName() + " " + x.GetLocation().GetAddress())}
		return "event", "", d
	case m.GroupInviteMessage != nil:
		x := m.GroupInviteMessage
		d.Invite = &Invite{Group: x.GetGroupJID(), Name: x.GetGroupName(), Code: x.GetInviteCode(), Till: x.GetInviteExpiration()}
		return "invite", x.GetCaption(), d
	case m.GetCallLogMesssage() != nil:
		x := m.GetCallLogMesssage()
		t := "Voice call"
		if x.GetIsVideo() {
			t = "Video call"
		}
		switch x.GetCallOutcome() {
		case waE2E.CallLogMessage_MISSED, waE2E.CallLogMessage_SILENCED_BY_DND, waE2E.CallLogMessage_SILENCED_UNKNOWN_CALLER:
			t = "Missed " + strings.ToLower(t)
		}
		d.Note = &Note{Text: t}
		d.Media = &Media{Secs: float64(x.GetDurationSecs())}
		return "call", "", d
	case m.GetTemplateMessage() != nil:
		x := m.GetTemplateMessage().GetHydratedTemplate()
		if x == nil {
			x = m.GetTemplateMessage().GetHydratedFourRowTemplate()
		}
		return "text", lines(x.GetHydratedTitleText(), x.GetHydratedContentText(), x.GetHydratedFooterText()), d
	case m.GetButtonsMessage() != nil:
		x := m.GetButtonsMessage()
		t := lines(x.GetText(), x.GetContentText(), x.GetFooterText())
		for _, b := range x.GetButtons() {
			t += "\n- " + b.GetButtonText().GetDisplayText()
		}
		return "text", t, d
	case m.GetListMessage() != nil:
		x := m.GetListMessage()
		return "text", lines(x.GetTitle(), x.GetDescription(), x.GetFooterText()), d
	case m.GetInteractiveMessage() != nil:
		x := m.GetInteractiveMessage()
		return "text", lines(x.GetHeader().GetTitle(), x.GetBody().GetText(), x.GetFooter().GetText()), d
	case m.GetButtonsResponseMessage() != nil:
		return "text", m.GetButtonsResponseMessage().GetSelectedDisplayText(), d
	case m.GetListResponseMessage() != nil:
		return "text", m.GetListResponseMessage().GetTitle(), d
	case m.GetTemplateButtonReplyMessage() != nil:
		return "text", m.GetTemplateButtonReplyMessage().GetSelectedDisplayText(), d
	case m.GetInteractiveResponseMessage() != nil:
		return "text", m.GetInteractiveResponseMessage().GetBody().GetText(), d
	case m.GetProductMessage() != nil, m.GetOrderMessage() != nil, m.GetInvoiceMessage() != nil, m.GetSendPaymentMessage() != nil, m.GetRequestPaymentMessage() != nil,
		m.GetStickerPackMessage() != nil, m.GetNewsletterAdminInviteMessage() != nil, m.GetScheduledCallCreationMessage() != nil, m.GetPlaceholderMessage() != nil, m.GetRichResponseMessage() != nil:
		return "other", "", d
	}
	return "", "", d
}

func lines(l ...string) string {
	var o []string
	for _, s := range l {
		if s = strings.TrimSpace(s); s != "" {
			o = append(o, s)
		}
	}
	return strings.Join(o, "\n")
}

// short is what is shown of a message that is answered to.
func (d *Data) short(kind, text string) string {
	switch {
	case text != "":
		return cut(text, 400)
	case d.Media != nil && kind == "file":
		return d.Media.Name
	case d.Poll != nil:
		return d.Poll.Name
	case len(d.People) > 0:
		return d.People[0].Name
	case d.Place != nil:
		return d.Place.Name
	case d.Event != nil:
		return d.Event.Name
	}
	return ""
}

// take reads one message from WhatsApp. past: it comes with the history, so nobody is told.
func (e *Engine) take(s *Store, ev *events.Message, past bool) {
	m := ev.Message
	if m == nil {
		return
	}
	chat := e.canon(ev.Info.Chat)
	if ev.Info.IsIncomingBroadcast() && ev.Info.Chat != types.StatusBroadcastJID {
		chat = e.canon(ev.Info.Sender)
	}
	who := e.canon(ev.Info.Sender)
	if ev.Info.IsFromMe {
		who = e.me()
	}
	at := ev.Info.Timestamp.Unix()
	if !ev.Info.IsFromMe && ev.Info.PushName != "" && ev.Info.PushName != "-" {
		if s.one("SELECT push FROM people WHERE id = ?", who) != ev.Info.PushName {
			e.person(s, who, "", "", ev.Info.PushName, "")
		}
	}
	if x := m.GetSecretEncryptedMessage(); x != nil && e.wire != nil && e.wire.cli != nil {
		if o, err := e.wire.cli.DecryptSecretEncryptedMessage(e.ctx, ev); err == nil && o != nil {
			if o.GetProtocolMessage() != nil {
				m = o
			} else {
				e.edit(s, chat, x.GetTargetMessageKey().GetID(), o, past)
				return
			}
		} else {
			return
		}
	}
	if p := m.GetProtocolMessage(); p != nil {
		id := p.GetKey().GetID()
		switch p.GetType() {
		case waE2E.ProtocolMessage_REVOKE:
			e.revoked(s, chat, id, past)
		case waE2E.ProtocolMessage_MESSAGE_EDIT:
			e.edit(s, chat, id, p.GetEditedMessage(), past)
		case waE2E.ProtocolMessage_EPHEMERAL_SETTING:
			e.timed(s, chat, who, int64(p.GetEphemeralExpiration()), at, ev.Info.ID, past)
		}
		return
	}
	if ev.IsEdit { // an edit that is unwrapped already
		e.edit(s, chat, ev.Info.ID, m, past)
		return
	}
	if r := m.GetReactionMessage(); r != nil {
		e.react(s, chat, r.GetKey().GetID(), who, r.GetText(), at, past)
		return
	}
	if m.GetEncReactionMessage() != nil {
		if e.wire != nil && e.wire.cli != nil {
			if r, err := e.wire.cli.DecryptReaction(e.ctx, ev); err == nil {
				e.react(s, chat, m.GetEncReactionMessage().GetTargetMessageKey().GetID(), who, r.GetText(), at, past)
			}
		}
		return
	}
	if u := m.GetPollUpdateMessage(); u != nil {
		if e.wire != nil && e.wire.cli != nil {
			if v, err := e.wire.cli.DecryptPollVote(e.ctx, ev); err == nil {
				e.voted(s, chat, u.GetPollCreationMessageKey().GetID(), who, v.GetSelectedOptions(), at, past)
			}
		}
		return
	}
	if p := m.GetPinInChatMessage(); p != nil {
		till := int64(0)
		if p.GetType() == waE2E.PinInChatMessage_PIN_FOR_ALL {
			till = at + max(int64(m.GetMessageContextInfo().GetMessageAddOnDurationInSecs()), 24*3600)
		}
		s.set("UPDATE messages SET pin = ? WHERE chat = ? AND id = ?", till, chat, p.GetKey().GetID())
		if !past {
			e.tellMsg(s.msg(chat, p.GetKey().GetID()), false)
			e.tell("pins", M{"chat": chat})
		}
		return
	}
	kind, text, d := e.content(m)
	if ev.IsViewOnce {
		// what may be seen once is seen on the phone, as in every other computer program
		kind, text, d.Media, d.Link = "once", "", nil, nil
	}
	if kind == "" {
		return
	}
	d.From = ev.Info.Sender.ToNonAD().String()
	d.Push = ev.Info.PushName
	if in := ev.Info.Chat.ToNonAD().String(); in != chat {
		d.In = in
	}
	d.Server = int(ev.Info.ServerID)
	if d.Invite != nil {
		d.Invite.From = d.From
	}
	x := &Msg{Chat: chat, ID: ev.Info.ID, Sender: who, Me: ev.Info.IsFromMe, Time: at, Kind: kind, Text: text, Data: d, Seen: past || ev.Info.IsFromMe}
	if x.Me {
		x.Status = 1
	}
	if kind != "once" {
		x.Raw, _ = proto.Marshal(m)
	}
	if c := contextOf(m); c.GetExpiration() > 0 && chat != statusID {
		x.Till = at + int64(c.GetExpiration())
		x.Data.Timer = int64(c.GetExpiration())
	}
	if w := ev.SourceWebMsg; w != nil {
		x.Star = w.GetStarred()
		if x.Me {
			x.Status = max(int(w.GetStatus())-1, 1)
		}
	}
	e.arrive(s, x, past)
}

// arrive puts a message into its chat, and tells of it.
func (e *Engine) arrive(s *Store, x *Msg, past bool) {
	if x.Till > 0 && x.Till < now() {
		return
	}
	c := s.needs(x.Chat)
	fresh, err := s.put(x)
	if err != nil || c == nil {
		e.tell("fault", M{"text": "A message could not be kept"})
		return
	}
	if x.Kind == "sticker" && x.Raw != nil && !x.Gone {
		s.set("INSERT INTO stickers (hash, path, raw, time) VALUES (?, '', ?, ?) ON CONFLICT(hash) DO UPDATE SET time = MAX(time, excluded.time), raw = excluded.raw", x.Data.Media.Hash, x.Raw, x.Time)
	}
	if x.Time > c.Time {
		s.set("UPDATE chats SET time = ? WHERE id = ?", x.Time, x.Chat)
	}
	if past {
		return
	}
	if c.Hidden {
		s.set("UPDATE chats SET hidden = 0 WHERE id = ?", x.Chat)
	}
	if !fresh {
		e.tellMsg(x, false)
		return
	}
	e.mu.Lock()
	seen := e.open == x.Chat && e.front
	for k := range e.typing {
		if strings.HasPrefix(k, x.Chat+"\x00"+x.Sender+"\x00") {
			delete(e.typing, k)
		}
	}
	e.mu.Unlock()
	call := false
	if x.Me {
		if c.Unread > 0 || c.Marked { // written on the phone: it has been read there
			s.set("UPDATE chats SET unread = 0, marked = 0, called = 0 WHERE id = ?", x.Chat)
			s.set("UPDATE messages SET seen = 1 WHERE chat = ? AND seen = 0", x.Chat)
		}
	} else if x.Kind != "note" {
		for _, m := range x.Data.Mentions {
			call = call || e.canonText(m) == e.me()
		}
		call = call || x.Data.Reply != nil && e.canonText(x.Data.Reply.Who) == e.me()
		if !seen {
			s.set("UPDATE chats SET unread = unread + 1, called = MAX(called, ?) WHERE id = ?", call, x.Chat)
		}
	}
	e.tellMsg(x, true)
	e.tellChat(x.Chat)
	if x.Chat == statusID {
		e.tell("statuses", nil)
		return
	}
	if seen && !x.Me {
		go e.read(x.Chat)
	}
	quiet := (c.Muted < 0 || c.Muted > now()) && !call || c.Archived || c.Kind == "channel"
	if !x.Me && x.Kind != "note" && !quiet && !seen && now()-x.Time < 600 {
		l := e.line1(x)
		l["chat"], l["title"], l["pic"], l["group"] = x.Chat, e.name(x.Chat), e.face(x.Chat), c.Kind == "group"
		e.tell("ring", l)
	}
	if e.auto(x) {
		go e.fetch(x.Chat, x.ID)
	}
}

// edit changes the words of a message.
func (e *Engine) edit(s *Store, chat, id string, m *waE2E.Message, past bool) {
	o := s.msg(chat, id)
	if o == nil || o.Gone || m == nil {
		return
	}
	kind, text, d := e.content(m)
	if kind == "" {
		return
	}
	o.Text, o.Edited = text, true
	o.Data.Mentions, o.Data.Link = d.Mentions, d.Link
	if kind == "text" && o.Kind == "text" {
		o.Raw, _ = proto.Marshal(m)
	}
	s.put(o)
	if !past {
		e.tellMsg(o, false)
		e.tellChat(chat)
	}
}

// revoked: deleted for everybody. What was in it goes from here too.
func (e *Engine) revoked(s *Store, chat, id string, past bool) {
	o := s.msg(chat, id)
	if o == nil {
		return
	}
	if o.Data.Media != nil && o.Data.Media.Path != "" && e.db.num("SELECT COUNT(*) FROM messages WHERE data LIKE ? AND n != ?", "%"+o.Data.Media.Hash+"%", o.N) == 0 {
		e.drop(o.Data.Media.Path)
	}
	s.set("UPDATE messages SET gone = 1, text = '', plain = '', raw = NULL, star = 0, pin = 0, data = ? WHERE n = ?", `{"from":"`+o.Data.From+`"}`, o.N)
	s.set("DELETE FROM reactions WHERE chat = ? AND id = ?", chat, id)
	if !past {
		e.tellMsg(s.msg(chat, id), false)
		e.tellChat(chat)
		if chat == statusID {
			e.tell("statuses", nil)
		}
	}
}

func (e *Engine) react(s *Store, chat, id, who, emoji string, at int64, past bool) {
	if emoji == "" {
		s.set("DELETE FROM reactions WHERE chat = ? AND id = ? AND sender = ?", chat, id, who)
	} else {
		s.set("INSERT INTO reactions VALUES (?, ?, ?, ?, ?) ON CONFLICT(chat, id, sender) DO UPDATE SET emoji = excluded.emoji, time = excluded.time", chat, id, who, emoji, at)
	}
	if past {
		return
	}
	m := s.msg(chat, id)
	e.tellMsg(m, false)
	c := s.chat(chat)
	if m != nil && m.Me && who != e.me() && emoji != "" && c != nil && !(c.Muted < 0 || c.Muted > now()) && now()-at < 600 {
		e.mu.Lock()
		seen := e.open == chat && e.front
		e.mu.Unlock()
		if !seen {
			l := e.line1(m)
			l["chat"], l["title"], l["pic"], l["emoji"], l["who"] = chat, e.name(chat), e.face(chat), emoji, strings.TrimPrefix(e.first(who), "~")
			e.tell("ring", l)
		}
	}
}

func (e *Engine) voted(s *Store, chat, id, who string, picks [][]byte, at int64, past bool) {
	l := []string{}
	for _, p := range picks {
		l = append(l, hex.EncodeToString(p))
	}
	b, _ := json.Marshal(l)
	s.set("INSERT INTO votes VALUES (?, ?, ?, ?, ?) ON CONFLICT(chat, id, sender) DO UPDATE SET picks = excluded.picks, time = excluded.time WHERE excluded.time >= time", chat, id, who, string(b), at)
	if !past {
		e.tellMsg(s.msg(chat, id), false)
	}
}

// timed: messages of this chat vanish after a while.
func (e *Engine) timed(s *Store, chat, who string, secs, at int64, id string, past bool) {
	c := s.needs(chat)
	if c == nil || c.TimerAt > at {
		return
	}
	s.set("UPDATE chats SET timer = ?, timerset = ? WHERE id = ?", secs, at, chat)
	n := &Note{Text: "{} turned off disappearing messages", Args: []string{who}}
	if secs > 0 {
		n = &Note{Text: "{} turned on disappearing messages. New messages vanish after {}", Args: []string{who, "secs:" + fmt.Sprint(secs)}}
	}
	e.arrive(s, &Msg{Chat: chat, ID: id, Sender: who, Me: who == e.me(), Time: at, Kind: "note", Seen: true, Data: Data{Note: n}}, past)
}

// noted puts a line into the middle of a chat.
func (e *Engine) noted(chat, key string, at time.Time, text string, args ...string) {
	e.arrive(e.db, &Msg{Chat: chat, ID: fmt.Sprintf("note-%s-%d", key, at.Unix()), Sender: chat, Time: at.Unix(), Kind: "note", Seen: true, Data: Data{Note: &Note{Text: text, Args: args}}}, false)
}

// vanish deletes what has run out.
func (e *Engine) vanish() {
	l := e.db.msgs("WHERE till > 0 AND till < ? LIMIT 500", now())
	if len(l) == 0 {
		return
	}
	chats := map[string]bool{}
	for _, m := range l {
		chats[m.Chat] = true
		e.db.erase("n = ?", m.N)
		e.tell("gone", M{"chat": m.Chat, "id": m.ID})
	}
	for c := range chats {
		e.tellChat(c)
	}
}
