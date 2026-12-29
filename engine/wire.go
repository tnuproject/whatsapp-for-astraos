package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waCompanionReg"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waHistorySync"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/proto/waWeb"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	waLog "go.mau.fi/whatsmeow/util/log"
	"google.golang.org/protobuf/proto"
)

// Wire is the line to WhatsApp.
type Wire struct {
	cli   *whatsmeow.Client
	box   *sqlstore.Container
	state string
	pair  context.CancelFunc
	mu    sync.Mutex
	waits map[string]chan *events.MediaRetry
	code  chan string
}

type logger struct{ of string }

func (l logger) out(k, s string, a ...any) {
	fmt.Fprintf(os.Stderr, "%s [%s] %s\n", k, l.of, fmt.Sprintf(s, a...))
}
func (l logger) Errorf(s string, a ...any) { l.out("fault", s, a...) }
func (l logger) Warnf(s string, a ...any) {
	if os.Getenv("WHATSASTRA_LOG") != "" {
		l.out("warning", s, a...)
	}
}
func (l logger) Infof(s string, a ...any) {
	if os.Getenv("WHATSASTRA_LOG") != "" {
		l.out("info", s, a...)
	}
}
func (l logger) Debugf(string, ...any)     {}
func (l logger) Sub(m string) waLog.Logger { return logger{l.of + "/" + m} }

func (e *Engine) state(s, text string) {
	if e.wire != nil {
		e.wire.mu.Lock()
		e.wire.state = s
		e.wire.mu.Unlock()
	}
	m := M{"state": s}
	if text != "" {
		m["text"] = text
	}
	if id := e.me(); id != "" {
		m["me"], m["name"], m["phone"], m["pic"] = id, e.pushName(), phone(strings.SplitN(id, "@", 2)[0]), e.face(id)
	}
	e.tell("state", m)
}

func (e *Engine) pushName() string {
	if e.demo {
		return e.db.setting("name", "Ada")
	}
	if e.wire != nil && e.wire.cli != nil {
		return e.wire.cli.Store.PushName
	}
	return ""
}

// connect opens the line. Without a linked phone it shows a code to scan.
func (e *Engine) connect() error {
	e.wire = &Wire{waits: map[string]chan *events.MediaRetry{}, code: make(chan string, 1)}
	go e.clock()
	if e.demo {
		e.state("online", "")
		return nil
	}
	store.SetOSInfo("WhatsApp (for astraOS)", [3]uint32{27, 0, 0})
	store.DeviceProps.PlatformType = waCompanionReg.DeviceProps_DESKTOP.Enum()
	store.DeviceProps.RequireFullSync = proto.Bool(false)
	box, err := sqlstore.New(e.ctx, "sqlite", "file:"+filepath.Join(e.dir, "keys.db")+pragmas, logger{"keys"})
	if err != nil {
		return err
	}
	e.wire.box = box
	return e.dial()
}

func (e *Engine) dial() error {
	dev, err := e.wire.box.GetFirstDevice(e.ctx)
	if err != nil {
		return err
	}
	cli := whatsmeow.NewClient(dev, logger{"line"})
	cli.EnableAutoReconnect = true
	cli.InitialAutoReconnect = true
	cli.AutoTrustIdentity = true
	cli.EmitAppStateEventsOnFullSync = true
	cli.UseRetryMessageStore = true
	cli.GetMessageForRetry = func(_, to types.JID, id types.MessageID) *waE2E.Message {
		if m := e.db.msg(e.canon(to), id); m != nil && m.Raw != nil {
			x := &waE2E.Message{}
			if proto.Unmarshal(m.Raw, x) == nil {
				return x
			}
		}
		return nil
	}
	cli.AddEventHandler(func(ev any) { e.guard("events", func() { e.event(ev) }) })
	e.wire.cli = cli
	if cli.Store.ID == nil {
		return e.link()
	}
	e.state("connecting", "")
	e.meet()
	return cli.Connect()
}

// link shows codes until a phone has scanned one.
func (e *Engine) link() error {
	ctx, stop := context.WithCancel(e.ctx)
	e.wire.mu.Lock()
	if e.wire.pair != nil {
		e.wire.pair()
	}
	e.wire.pair = stop
	e.wire.mu.Unlock()
	ch, err := e.wire.cli.GetQRChannel(ctx)
	if err != nil {
		return err
	}
	e.state("pairing", "")
	if err := e.wire.cli.Connect(); err != nil {
		return err
	}
	go e.guard("link", func() {
		for it := range ch {
			switch it.Event {
			case "code":
				e.tell("qr", M{"code": it.Code, "secs": it.Timeout.Seconds()})
				select {
				case e.wire.code <- it.Code:
				default:
				}
			case "success":
				e.tell("qr", M{"code": "", "done": true})
			case "timeout":
				// nobody scanned one of them: there are new ones when somebody asks
				e.tell("qr", M{"code": "", "done": true})
				e.state("pairing", "")
			case "err-client-outdated":
				e.state("outdated", "")
			case "err-scanned-without-multidevice":
				e.tell("fault", M{"text": "Turn on linked devices in WhatsApp on your phone, then scan again"})
			case "error":
				e.state("late", plain(it.Error))
			default:
				e.state("late", "")
			}
		}
	})
	return nil
}

// meet learns the people that the keys' database knows.
func (e *Engine) meet() {
	all, err := e.wire.cli.Store.Contacts.GetAllContacts(e.ctx)
	if err != nil {
		return
	}
	e.db.tx(func(s *Store) error {
		for j, c := range all {
			e.person(s, e.canon(j), c.FullName, c.FirstName, c.PushName, c.BusinessName)
			if c.FullName != "" {
				s.set("UPDATE people SET saved = 1 WHERE id = ?", e.canon(j))
			}
			if c.RedactedPhone != "" {
				s.set("UPDATE people SET phone = ? WHERE id = ?", c.RedactedPhone, e.canon(j))
			}
		}
		return nil
	})
}

func (e *Engine) cli() (*whatsmeow.Client, error) {
	if e.wire == nil || e.wire.cli == nil {
		return nil, word("WhatsApp cannot be reached")
	}
	if !e.wire.cli.IsLoggedIn() {
		return nil, word("WhatsApp cannot be reached")
	}
	return e.wire.cli, nil
}

func (e *Engine) event(ev any) {
	s := e.db
	switch v := ev.(type) {
	case *events.Connected:
		e.state("online", "")
		go e.guard("settle", e.settle)
	case *events.PairSuccess:
		e.state("syncing", "")
	case *events.KeepAliveTimeout:
		if v.ErrorCount == 1 {
			e.state("connecting", "")
		}
	case *events.KeepAliveRestored:
		e.state("online", "")
	case *events.Disconnected:
		if e.wire.cli.Store.ID != nil {
			e.state("connecting", "")
		}
	case *events.StreamReplaced:
		e.state("replaced", "")
	case *events.ClientOutdated:
		e.state("outdated", "")
	case *events.TemporaryBan:
		e.state("banned", fmt.Sprint(v.Expire.Hours()))
	case *events.LoggedOut:
		e.wipe()
		e.state("out", "")
		go func() {
			time.Sleep(time.Second)
			e.dial()
		}()
	case *events.ConnectFailure:
		e.tell("fault", M{"text": "WhatsApp did not let this computer in", "more": v.Reason.String()})
	case *events.Message:
		e.take(s, v, false)
	case *events.UndecryptableMessage:
		if v.UnavailableType == events.UnavailableTypeViewOnce {
			x := &Msg{Chat: e.canon(v.Info.Chat), ID: v.Info.ID, Sender: e.canon(v.Info.Sender), Me: v.Info.IsFromMe, Time: v.Info.Timestamp.Unix(), Kind: "once"}
			e.arrive(s, x, false)
		} else if v.DecryptFailMode != events.DecryptFailHide && s.msg(e.canon(v.Info.Chat), v.Info.ID) == nil {
			x := &Msg{Chat: e.canon(v.Info.Chat), ID: v.Info.ID, Sender: e.canon(v.Info.Sender), Me: v.Info.IsFromMe, Time: v.Info.Timestamp.Unix(), Kind: "waits", Seen: true}
			x.Data.From = v.Info.Sender.ToNonAD().String()
			e.arrive(s, x, true)
			e.tellMsg(s.msg(x.Chat, x.ID), true)
		}
	case *events.Receipt:
		e.receipt(v)
	case *events.HistorySync:
		e.history(v.Data)
	case *events.ChatPresence:
		e.typed(e.canon(v.Chat), e.canon(v.Sender), v.State == types.ChatPresenceComposing, string(v.Media))
	case *events.Presence:
		m := M{"id": e.canon(v.From), "online": !v.Unavailable}
		if !v.LastSeen.IsZero() {
			m["last"] = v.LastSeen.Unix()
		}
		e.tell("presence", m)
	case *events.OfflineSyncCompleted:
		e.unite()
		e.tell("chats", nil)
	case *events.Contact:
		id := e.canon(v.JID)
		if v.Action == nil {
			s.set("UPDATE people SET name = '', first = '', saved = 0 WHERE id = ?", id)
			e.forget(id)
		} else {
			e.person(s, id, v.Action.GetFullName(), v.Action.GetFirstName(), "", "")
			s.set("UPDATE people SET saved = 1 WHERE id = ?", id)
		}
		if !v.FromFullSync {
			e.tellChat(id)
		}
	case *events.PushName:
		e.person(s, e.canon(v.JID), "", "", v.NewPushName, "")
		e.tellChat(e.canon(v.JID))
	case *events.BusinessName:
		e.person(s, e.canon(v.JID), "", "", "", v.NewBusinessName)
	case *events.PushNameSetting:
		e.state(e.wire.state, "")
	case *events.Pin:
		at := int64(0)
		if v.Action.GetPinned() {
			at = v.Timestamp.Unix()
		}
		e.change(v.JID, v.FromFullSync, "pinned", at)
	case *events.Archive:
		e.change(v.JID, v.FromFullSync, "archived", v.Action.GetArchived())
	case *events.Mute:
		till := int64(0)
		if v.Action.GetMuted() {
			if till = v.Action.GetMuteEndTimestamp(); till > 0 {
				till /= 1000
			} else {
				till = -1
			}
		}
		e.change(v.JID, v.FromFullSync, "muted", till)
	case *events.MarkChatAsRead:
		if v.FromFullSync {
			return
		}
		if v.Action.GetRead() {
			s.set("UPDATE messages SET seen = 1 WHERE chat = ? AND seen = 0", e.canon(v.JID))
			s.set("UPDATE chats SET unread = 0, marked = 0, called = 0 WHERE id = ?", e.canon(v.JID))
			e.tellChat(e.canon(v.JID))
		} else {
			e.change(v.JID, false, "marked", true)
		}
	case *events.Star:
		s.set("UPDATE messages SET star = ? WHERE chat = ? AND id = ?", v.Action.GetStarred(), e.canon(v.ChatJID), v.MessageID)
		if !v.FromFullSync {
			e.tellMsg(s.msg(e.canon(v.ChatJID), v.MessageID), false)
		}
	case *events.DeleteForMe:
		e.lose(e.canon(v.ChatJID), v.MessageID)
	case *events.ClearChat:
		if v.FromFullSync {
			return
		}
		s.erase("chat = ? AND time <= ?", e.canon(v.JID), v.Timestamp.Unix())
		e.tell("cleared", M{"chat": e.canon(v.JID)})
		e.tellChat(e.canon(v.JID))
	case *events.DeleteChat:
		if v.FromFullSync {
			return
		}
		id := e.canon(v.JID)
		s.erase("chat = ? AND time <= ?", id, v.Timestamp.Unix())
		s.set("UPDATE chats SET hidden = 1, unread = 0, marked = 0 WHERE id = ?", id)
		e.tell("removed", M{"chat": id})
	case *events.AppStateSyncComplete:
		e.tell("chats", nil)
	case *events.Picture:
		id := e.canon(v.JID)
		s.set("DELETE FROM faces WHERE id = ?", id)
		if !v.Remove {
			go e.look(id, false)
		} else {
			e.tell("face", M{"id": id, "pic": ""})
		}
		if kindOf(id) == "group" && !v.Author.IsEmpty() {
			e.noted(id, "pic", v.Timestamp, "{} changed the picture of the group", v.Author.String())
		}
	case *events.UserAbout:
		s.set("UPDATE people SET about = ? WHERE id = ?", v.Status, e.canon(v.JID))
	case *events.JoinedGroup:
		e.joined(&v.GroupInfo)
	case *events.GroupInfo:
		e.regroup(v)
	case *events.Blocklist:
		go e.blocks()
	case *events.PrivacySettings:
		e.tell("privacy", nil)
	case *events.MediaRetry:
		e.wire.mu.Lock()
		c := e.wire.waits[v.MessageID]
		e.wire.mu.Unlock()
		if c != nil {
			select {
			case c <- v:
			default:
			}
		}
	case *events.CallOffer:
		e.called(v.BasicCallMeta, hasChild(v.Data, "video"), false)
	case *events.CallOfferNotice:
		e.called(v.BasicCallMeta, v.Media == "video", v.Type == "group")
	case *events.CallAccept:
		s.set("UPDATE calls SET result = 'taken' WHERE id = ?", v.CallID)
		e.tell("call", M{"id": v.CallID, "over": true})
	case *events.CallTerminate:
		if s.one("SELECT result FROM calls WHERE id = ?", v.CallID) == "rings" {
			s.set("UPDATE calls SET result = 'missed' WHERE id = ?", v.CallID)
		}
		e.tell("call", M{"id": v.CallID, "over": true})
	case *events.NewsletterJoin, *events.NewsletterLeave, *events.NewsletterMuteChange:
		go e.channels()
	case *events.NewsletterLiveUpdate:
		e.channelNews(e.canon(v.JID), v.Messages)
	}
}

func (e *Engine) change(j types.JID, quiet bool, col string, v any) {
	id := e.canon(j)
	if quiet && e.db.chat(id) == nil {
		return
	}
	e.db.needs(id)
	e.db.set("UPDATE chats SET "+col+" = ? WHERE id = ?", v, id)
	if !quiet {
		e.tellChat(id)
	}
}

// lose: deleted here only.
func (e *Engine) lose(chat, id string) {
	m := e.db.msg(chat, id)
	if m == nil {
		return
	}
	e.db.erase("n = ?", m.N)
	e.tell("gone", M{"chat": chat, "id": id})
	e.tellChat(chat)
}

func (e *Engine) receipt(v *events.Receipt) {
	chat, who := e.canon(v.Chat), e.canon(v.Sender)
	if v.IsFromMe || who == e.me() {
		if v.Type == types.ReceiptTypeRead || v.Type == types.ReceiptTypeReadSelf { // read on another device of mine
			for _, id := range v.MessageIDs {
				e.db.set("UPDATE messages SET seen = 1 WHERE chat = ? AND id = ?", chat, id)
			}
			left := e.db.num("SELECT COUNT(*) FROM messages WHERE chat = ? AND seen = 0 AND me = 0 AND time > ?", chat, e.db.num("SELECT MAX(time) FROM messages WHERE chat = ? AND id = ?", chat, v.MessageIDs[0]))
			e.db.set("UPDATE chats SET unread = ?, marked = 0, called = CASE WHEN ? = 0 THEN 0 ELSE called END WHERE id = ?", left, left, chat)
			e.tellChat(chat)
		}
		return
	}
	st, col := 0, ""
	switch v.Type {
	case types.ReceiptTypeDelivered:
		st, col = 2, "got"
	case types.ReceiptTypeRead:
		st, col = 3, "read"
	case types.ReceiptTypePlayed:
		st, col = 4, "played"
	default:
		return
	}
	many := kindOf(chat) == "group" || chat == statusID
	for _, id := range v.MessageIDs {
		m := e.db.msg(chat, id)
		if m == nil || !m.Me {
			continue
		}
		e.db.set("INSERT INTO receipts (chat, id, who, "+col+") VALUES (?, ?, ?, ?) ON CONFLICT(chat, id, who) DO UPDATE SET "+col+" = excluded."+col, chat, id, who, v.Timestamp.Unix())
		now := st
		if many {
			now = e.common(chat, id)
		}
		if now > m.Status {
			m.Status = now
			e.db.set("UPDATE messages SET status = ? WHERE n = ?", now, m.N)
			e.tell("status", M{"chat": chat, "id": id, "status": now})
			if l := e.db.last(chat); l != nil && l.N == m.N {
				e.tellChat(chat)
			}
		}
	}
}

// common is how far a message got with everybody in the group.
func (e *Engine) common(chat, id string) int {
	n := int64(0)
	if g := e.group(chat); g != nil {
		n = int64(len(g.People)) - 1
	}
	if n <= 0 {
		return 1
	}
	if e.db.num("SELECT COUNT(*) FROM receipts WHERE chat = ? AND id = ? AND (read > 0 OR played > 0)", chat, id) >= n {
		return 3
	}
	if e.db.num("SELECT COUNT(*) FROM receipts WHERE chat = ? AND id = ?", chat, id) >= n {
		return 2
	}
	return 1
}

func (e *Engine) typed(chat, who string, on bool, media string) {
	if who == e.me() {
		return
	}
	what := "text"
	if media == "audio" {
		what = "voice"
	}
	e.mu.Lock()
	for k := range e.typing {
		if strings.HasPrefix(k, chat+"\x00"+who+"\x00") {
			delete(e.typing, k)
		}
	}
	if on {
		e.typing[chat+"\x00"+who+"\x00"+what] = time.Now()
	}
	e.mu.Unlock()
	e.tell("typing", M{"chat": chat, "who": strings.TrimPrefix(e.first(who), "~"), "typing": on, "what": what})
}

// history: the phone hands over what was written before.
func (e *Engine) history(h *waHistorySync.HistorySync) {
	if h == nil {
		return
	}
	for _, p := range h.GetPhoneNumberToLidMappings() {
		if a, err := types.ParseJID(p.GetLidJID()); err == nil {
			if b, err := types.ParseJID(p.GetPnJID()); err == nil && !b.IsEmpty() {
				e.mu.Lock()
				e.twins[a.ToNonAD().String()] = b.ToNonAD().String()
				e.mu.Unlock()
			}
		}
	}
	e.db.tx(func(s *Store) error {
		for _, p := range h.GetPushnames() {
			if n := p.GetPushname(); n != "" && n != "-" {
				e.person(s, e.canonText(p.GetID()), "", "", n, "")
			}
		}
		return nil
	})
	for _, c := range h.GetConversations() {
		if err := e.db.tx(func(s *Store) error { return e.conversation(s, c, h.GetSyncType()) }); err != nil {
			fmt.Fprintln(os.Stderr, "history:", err)
		}
	}
	e.db.tx(func(s *Store) error {
		for _, w := range h.GetStatusV3Messages() {
			if ev, err := e.wire.cli.ParseWebMessage(types.StatusBroadcastJID, w); err == nil && time.Since(ev.Info.Timestamp) < 24*time.Hour {
				e.take(s, ev, true)
				if m := s.msg(statusID, ev.Info.ID); m != nil {
					s.set("UPDATE messages SET seen = ? WHERE n = ?", w.GetStatusAlreadyViewed() || m.Me, m.N)
				}
			}
		}
		for _, c := range h.GetCallLogRecords() {
			e.pastCall(s, c)
		}
		return nil
	})
	e.unite()
	e.tell("sync", M{"progress": h.GetProgress(), "kind": strings.ToLower(h.GetSyncType().String())})
	e.tell("chats", nil)
}

func (e *Engine) conversation(s *Store, c *waHistorySync.Conversation, kind waHistorySync.HistorySync_HistorySyncType) error {
	j, err := types.ParseJID(c.GetID())
	if err != nil {
		return nil
	}
	if p := c.GetPnJID(); p != "" && j.Server == types.HiddenUserServer {
		if k, err := types.ParseJID(p); err == nil && !k.IsEmpty() {
			e.mu.Lock()
			e.twins[j.ToNonAD().String()] = k.ToNonAD().String()
			e.mu.Unlock()
			e.wire.cli.StoreLIDPNMapping(e.ctx, j, k)
		}
	}
	id := e.canon(j)
	was := s.chat(id)
	ch := s.needs(id)
	if ch == nil {
		return nil
	}
	if n := c.GetName(); n != "" && ch.Kind != "person" {
		s.set("UPDATE chats SET name = ? WHERE id = ?", n, id)
		e.forget(id)
	} else if n := lines(c.GetName(), c.GetDisplayName()); n != "" && ch.Kind == "person" && s.one("SELECT name FROM people WHERE id = ?", id) == "" && !strings.HasPrefix(n, "+") {
		s.set("UPDATE chats SET name = ? WHERE id = ?", strings.SplitN(n, "\n", 2)[0], id)
	}
	demand := kind == waHistorySync.HistorySync_ON_DEMAND || kind == waHistorySync.HistorySync_RECENT_CONVERSATIONS_ON_DEMAND
	if was == nil || !demand && was.Time == 0 {
		mute := int64(c.GetMuteEndTime())
		if mute > 1<<40 {
			mute /= 1000
		}
		if mute > now()+20*365*86400 {
			mute = -1
		}
		s.set("UPDATE chats SET unread = ?, marked = ?, called = ?, pinned = ?, archived = ?, muted = ?, timer = ?, timerset = ?, parent = ?, closed = ? WHERE id = ?",
			c.GetUnreadCount(), c.GetMarkedAsUnread(), c.GetUnreadMentionCount() > 0, c.GetPinned(), c.GetArchived(), mute, c.GetEphemeralExpiration(), c.GetEphemeralSettingTimestamp(), c.GetParentGroupID(), c.GetReadOnly(), id)
	}
	if demand && len(c.GetMessages()) == 0 || c.GetEndOfHistoryTransferType() == waHistorySync.Conversation_COMPLETE_AND_NO_MORE_MESSAGE_REMAIN_ON_PRIMARY {
		s.set("UPDATE chats SET whole = 1 WHERE id = ?", id)
	}
	l := c.GetMessages()
	for i := len(l) - 1; i >= 0; i-- { // the newest come first
		e.webMessage(s, j, id, l[i].GetMessage())
	}
	if t := int64(max(c.GetConversationTimestamp(), c.GetLastMsgTimestamp())); t > 0 && was == nil {
		s.set("UPDATE chats SET time = MAX(time, ?) WHERE id = ?", t, id)
	}
	if demand {
		e.tell("older", M{"chat": id, "n": len(l)})
	}
	return nil
}

func (e *Engine) webMessage(s *Store, j types.JID, id string, w *waWeb.WebMessageInfo) {
	if w == nil {
		return
	}
	if w.GetMessage() == nil {
		if n := stub(w); n != nil {
			who := w.GetParticipant()
			if who == "" {
				who = w.GetKey().GetParticipant()
			}
			if n.Args == nil || n.Args[0] == "" {
				n.Args = append([]string{who}, n.Args[min(len(n.Args), 1):]...)
			}
			e.arrive(s, &Msg{Chat: id, ID: w.GetKey().GetID(), Sender: e.canonText(who), Time: int64(w.GetMessageTimestamp()), Kind: "note", Seen: true, Data: Data{Note: n}}, true)
		} else if w.GetMessageStubType() == waWeb.WebMessageInfo_REVOKE {
			if ev, err := e.wire.cli.ParseWebMessage(j, w); err == nil {
				who := e.canon(ev.Info.Sender)
				e.arrive(s, &Msg{Chat: id, ID: ev.Info.ID, Sender: who, Me: ev.Info.IsFromMe, Time: ev.Info.Timestamp.Unix(), Kind: "text", Gone: true, Seen: true}, true)
			}
		}
		return
	}
	ev, err := e.wire.cli.ParseWebMessage(j, w)
	if err != nil {
		return
	}
	e.take(s, ev, true)
	for _, r := range w.GetReactions() {
		who := r.GetKey().GetParticipant()
		if r.GetKey().GetFromMe() {
			who = e.me()
		} else if who == "" {
			who = r.GetKey().GetRemoteJID()
		}
		e.react(s, id, ev.Info.ID, e.canonText(who), r.GetText(), r.GetSenderTimestampMS()/1000, true)
	}
	for _, p := range w.GetPollUpdates() {
		who := p.GetPollUpdateMessageKey().GetParticipant()
		if p.GetPollUpdateMessageKey().GetFromMe() {
			who = e.me()
		} else if who == "" {
			who = p.GetPollUpdateMessageKey().GetRemoteJID()
		}
		e.voted(s, id, ev.Info.ID, e.canonText(who), p.GetVote().GetSelectedOptions(), p.GetSenderTimestampMS()/1000, true)
	}
	for _, r := range w.GetUserReceipt() {
		s.set("INSERT OR IGNORE INTO receipts VALUES (?, ?, ?, ?, ?, ?)", id, ev.Info.ID, e.canonText(r.GetUserJID()), r.GetReceiptTimestamp(), r.GetReadTimestamp(), r.GetPlayedTimestamp())
	}
}

// stub: what happened in a group, as the history tells it. The first {} is who did it.
func stub(w *waWeb.WebMessageInfo) *Note {
	p := w.GetMessageStubParameters()
	a := func(i int) string {
		if i < len(p) {
			return p[i]
		}
		return ""
	}
	switch w.GetMessageStubType() {
	case waWeb.WebMessageInfo_GROUP_CREATE:
		return &Note{Text: "{} made the group “{}”", Args: []string{"", a(0)}}
	case waWeb.WebMessageInfo_GROUP_CHANGE_SUBJECT:
		return &Note{Text: "{} named the group “{}”", Args: []string{"", a(0)}}
	case waWeb.WebMessageInfo_GROUP_CHANGE_ICON:
		return &Note{Text: "{} changed the picture of the group"}
	case waWeb.WebMessageInfo_GROUP_CHANGE_DESCRIPTION:
		return &Note{Text: "{} changed the description of the group"}
	case waWeb.WebMessageInfo_GROUP_PARTICIPANT_ADD:
		return &Note{Text: "{} added {}", Args: []string{"", a(0)}}
	case waWeb.WebMessageInfo_GROUP_PARTICIPANT_REMOVE:
		return &Note{Text: "{} removed {}", Args: []string{"", a(0)}}
	case waWeb.WebMessageInfo_GROUP_PARTICIPANT_LEAVE:
		return &Note{Text: "{} left", Args: []string{a(0)}}
	case waWeb.WebMessageInfo_GROUP_PARTICIPANT_INVITE:
		return &Note{Text: "{} joined with the link", Args: []string{a(0)}}
	case waWeb.WebMessageInfo_CALL_MISSED_VOICE, waWeb.WebMessageInfo_CALL_MISSED_GROUP_VOICE:
		return &Note{Text: "Missed voice call"}
	case waWeb.WebMessageInfo_CALL_MISSED_VIDEO, waWeb.WebMessageInfo_CALL_MISSED_GROUP_VIDEO:
		return &Note{Text: "Missed video call"}
	}
	return nil
}

func (e *Engine) pastCall(s *Store, c *waSyncAction.CallLogRecord) {
	who := e.canonText(c.GetCallCreatorJID())
	chat := who
	if g := c.GetGroupJID(); g != "" {
		chat = g
	} else if !c.GetIsIncoming() && len(c.GetParticipants()) > 0 {
		chat = e.canonText(c.GetParticipants()[0].GetUserJID())
	}
	res := "taken"
	switch c.GetCallResult() {
	case waSyncAction.CallLogRecord_MISSED, waSyncAction.CallLogRecord_UNAVAILABLE, waSyncAction.CallLogRecord_ABANDONED:
		res = "missed"
	case waSyncAction.CallLogRecord_REJECTED, waSyncAction.CallLogRecord_CANCELLED, waSyncAction.CallLogRecord_FAILED:
		res = "refused"
	}
	t := c.GetStartTime()
	if t > 1<<40 {
		t /= 1000
	}
	s.set("INSERT OR IGNORE INTO calls VALUES (?, ?, ?, ?, ?, ?, ?, ?)", c.GetCallID(), chat, who, c.GetIsVideo(), !c.GetIsIncoming(), res, t, c.GetDuration())
}

// unite: when the number behind a hidden one gets known, its two chats become one.
func (e *Engine) unite() {
	for _, id := range e.db.col("SELECT id FROM chats WHERE id LIKE '%@lid'") {
		to := e.canonText(id)
		if to == id {
			continue
		}
		e.db.tx(func(s *Store) error {
			old := s.chat(id)
			s.needs(to)
			for _, t := range []string{"messages", "reactions", "votes", "receipts"} {
				s.set("UPDATE OR IGNORE "+t+" SET chat = ? WHERE chat = ?", to, id)
				s.set("DELETE FROM "+t+" WHERE chat = ?", id)
			}
			s.set("UPDATE messages SET sender = ? WHERE sender = ?", to, id)
			s.set("UPDATE chats SET time = MAX(time, ?), unread = unread + ?, pinned = MAX(pinned, ?), hidden = 0 WHERE id = ?", old.Time, old.Unread, old.Pinned, to)
			return s.set("DELETE FROM chats WHERE id = ?", id)
		})
		e.forget(to)
	}
	for _, id := range e.db.col("SELECT DISTINCT sender FROM messages WHERE sender LIKE '%@lid'") {
		if to := e.canonText(id); to != id {
			e.db.set("UPDATE messages SET sender = ? WHERE sender = ?", to, id)
			e.db.set("UPDATE OR IGNORE reactions SET sender = ? WHERE sender = ?", to, id)
		}
	}
}

// wipe: this computer is not linked any more, so nothing stays on it.
func (e *Engine) wipe() {
	for _, t := range []string{"chats", "messages", "reactions", "votes", "receipts", "people", "faces", "groups", "calls", "stickers"} {
		e.db.set("DELETE FROM " + t)
	}
	e.db.set("VACUUM")
	for _, d := range []string{"media", "faces", "work"} {
		os.RemoveAll(filepath.Join(e.dir, d))
		os.MkdirAll(filepath.Join(e.dir, d), 0o700)
	}
	e.mu.Lock()
	e.names, e.twins, e.groups, e.open = map[string]string{}, map[string]string{}, map[string]*Group{}, ""
	e.mu.Unlock()
}

// settle: what is asked once the line is there.
func (e *Engine) settle() {
	e.meet()
	e.presence()
	e.allGroups()
	e.channels()
	e.blocks()
	e.look(e.me(), false)
	e.state("online", "")
	for _, m := range e.db.msgs("WHERE me = 1 AND status = 0 AND kind != 'note' AND time < ?", now()-120) {
		e.mu.Lock()
		waits := e.out1[m.Chat+"/"+m.ID]
		e.mu.Unlock()
		if !waits { // the program ended before it went out
			e.db.set("UPDATE messages SET status = -1 WHERE n = ?", m.N)
		}
	}
	e.faces()
}

// faces fetches the pictures that are missing, slowly.
func (e *Engine) faces() {
	for _, c := range e.db.chats("WHERE hidden = 0 AND kind IN ('person', 'group') AND time > 0 ORDER BY pinned > 0 DESC, time DESC LIMIT 400") {
		if t := e.db.num("SELECT time FROM faces WHERE id = ?", c.ID); t > now()-3*86400 {
			continue
		}
		if e.look(c.ID, false) != nil && !e.wire.cli.IsConnected() {
			return
		}
		select {
		case <-e.ctx.Done():
			return
		case <-time.After(350 * time.Millisecond):
		}
	}
}

func (e *Engine) presence() {
	c, err := e.cli()
	if err != nil {
		return
	}
	e.mu.Lock()
	front := e.front
	e.mu.Unlock()
	if front {
		c.SendPresence(e.ctx, types.PresenceAvailable)
	} else {
		c.SendPresence(e.ctx, types.PresenceUnavailable)
	}
}

// clock does what has to be done from time to time.
func (e *Engine) clock() {
	t := time.NewTicker(20 * time.Second)
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-t.C:
			e.guard("clock", func() {
				e.vanish()
				e.db.erase("chat = ? AND time < ?", statusID, now()-86400)
			})
		}
	}
}

func init() {
	add(map[string]Act{
		"state": func(e *Engine, _ Args) (any, error) {
			e.wire.mu.Lock()
			s := e.wire.state
			e.wire.mu.Unlock()
			e.state(s, "")
			return M{"state": s, "demo": e.demo}, nil
		},
		// again: new codes after they ran out, or after another computer took the line
		"again": func(e *Engine, _ Args) (any, error) {
			if e.demo {
				return nil, nil
			}
			if e.wire.cli != nil {
				e.wire.cli.Disconnect()
			}
			return nil, e.dial()
		},
		// pair {phone}: a code to type on the phone, for whom the camera does not work
		"pair": func(e *Engine, a Args) (any, error) {
			if e.demo {
				return "ASTR-ADEM", nil
			}
			n := digits(a.s("phone"))
			if len(n) < 7 {
				return nil, word("Write the number with the code of the country, such as +39")
			}
			if !e.wire.cli.IsConnected() {
				if err := e.dial(); err != nil {
					return nil, err
				}
				select {
				case <-e.wire.code:
				case <-time.After(15 * time.Second):
					return nil, word("WhatsApp cannot be reached")
				}
			}
			c, err := e.wire.cli.PairPhone(e.ctx, n, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
			if err != nil {
				return nil, err
			}
			return c, nil
		},
		"logout": func(e *Engine, _ Args) (any, error) {
			if e.demo {
				return nil, word("This is only a demonstration")
			}
			if err := e.wire.cli.Logout(e.ctx); err != nil {
				return nil, err
			}
			e.wipe()
			e.state("out", "")
			return nil, e.dial()
		},
		// front {on, chat}: what the person has before them
		"front": func(e *Engine, a Args) (any, error) {
			e.mu.Lock()
			was, chat := e.front, a.s("chat")
			e.front, e.open = a.b("on"), chat
			e.mu.Unlock()
			if was != a.b("on") {
				go e.presence()
			}
			if chat != "" && a.b("on") {
				go e.read(chat)
				if e.demo && kindOf(chat) == "person" {
					on := chat == num(10)
					e.tell("presence", M{"id": chat, "online": on, "last": time.Now().Unix() - 2400})
				}
				if c, err := e.cli(); err == nil && kindOf(chat) == "person" {
					if j, err := types.ParseJID(chat); err == nil {
						go c.SubscribePresence(e.ctx, j)
					}
				}
			}
			return nil, nil
		},
		"read": func(e *Engine, a Args) (any, error) { return nil, e.read(a.s("chat")) },
		"settings": func(e *Engine, a Args) (any, error) {
			for _, k := range []string{"auto", "previews", "hd"} {
				if a.has(k) {
					e.db.keep(k, fmt.Sprint(a[k]))
				}
			}
			return M{"auto": e.db.setting("auto", "true") == "true", "previews": e.db.setting("previews", "true") == "true", "hd": e.db.setting("hd", "false") == "true"}, nil
		},
	})
}
