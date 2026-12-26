package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waCommon"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
	"google.golang.org/protobuf/proto"
)

func (e *Engine) at(p ...string) string { return filepath.Join(append([]string{e.dir}, p...)...) }

// safe makes an id fit for the name of a file.
func safe(id string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, id)
}

func (e *Engine) setFacePath(id, pic, path string) {
	old := e.face(id)
	e.db.set("INSERT INTO faces VALUES (?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET pic = excluded.pic, path = excluded.path, time = excluded.time", id, pic, path, now())
	if old != "" && old != path {
		e.drop(old)
	}
	e.tell("face", M{"id": id, "pic": path})
}

// look fetches the picture of somebody. big gives the large one, only for looking at it.
func (e *Engine) look(id string, big bool) error {
	_, err := e.lookAt(id, big)
	return err
}

func (e *Engine) lookAt(id string, big bool) (string, error) {
	if e.demo {
		return e.face(id), nil
	}
	c, err := e.cli()
	if err != nil {
		return "", err
	}
	j, err := types.ParseJID(id)
	if err != nil {
		return "", err
	}
	q := &whatsmeow.GetProfilePictureParams{Preview: !big}
	if g := e.group(id); g != nil {
		q.IsCommunity = g.Whole
	}
	if !big && e.face(id) != "" && there(e.face(id)) {
		q.ExistingID = e.db.one("SELECT pic FROM faces WHERE id = ?", id)
	}
	p, err := c.GetProfilePictureInfo(e.ctx, j, q)
	if err != nil {
		if strings.Contains(err.Error(), "not set") || strings.Contains(err.Error(), "hidden") || strings.Contains(err.Error(), "not-authorized") {
			e.setFacePath(id, "", "")
			return "", nil
		}
		return "", err
	}
	if p == nil { // the same as before
		e.db.set("UPDATE faces SET time = ? WHERE id = ?", now(), id)
		return e.face(id), nil
	}
	b, err := get(e.ctx, p.URL, 8<<20)
	if err != nil {
		return "", err
	}
	if big {
		f := e.at("work", "face-"+safe(id)+".jpg")
		return f, os.WriteFile(f, b, 0o600)
	}
	f := e.at("faces", safe(id)+"-"+safe(p.ID)+".jpg")
	if err := os.WriteFile(f, b, 0o600); err != nil {
		return "", err
	}
	e.setFacePath(id, p.ID, f)
	return f, nil
}

// blocks learns who is blocked.
func (e *Engine) blocks() {
	c, err := e.cli()
	if err != nil {
		return
	}
	l, err := c.GetBlocklist(e.ctx, "")
	if err != nil || l == nil {
		return
	}
	e.db.tx(func(s *Store) error {
		s.set("UPDATE people SET blocked = 0")
		for _, i := range l.Items {
			who := i.PN
			if who.IsEmpty() {
				who = i.LID
			}
			if who.IsEmpty() {
				continue
			}
			id := e.canon(who)
			e.person(s, id, "", "", "", "")
			s.set("UPDATE people SET blocked = 1 WHERE id = ?", id)
		}
		return nil
	})
	e.tell("privacy", nil)
}

func (e *Engine) personRow(id string) M {
	var name, about, ph string
	var saved, blocked bool
	e.db.x.QueryRow("SELECT name, about, phone, saved, blocked FROM people WHERE id = ?", id).Scan(&name, &about, &ph, &saved, &blocked)
	if ph == "" && !strings.HasSuffix(id, "@lid") {
		ph = phone(strings.SplitN(id, "@", 2)[0])
	}
	return M{"id": id, "name": e.name(id), "about": about, "phone": ph, "saved": saved, "blocked": blocked, "pic": e.face(id), "tint": tint(id), "me": id == e.me()}
}

// span says up to where a chat is meant, as WhatsApp wants it with archiving and clearing.
func (e *Engine) span(chat string) (time.Time, *waCommon.MessageKey) {
	l := e.db.msgs("WHERE chat = ? AND kind NOT IN ('note', 'quiet') ORDER BY time DESC, n DESC LIMIT 1", chat)
	if len(l) == 0 {
		return time.Now(), nil
	}
	return time.Unix(l[0].Time, 0), e.keyOf(l[0])
}

func (e *Engine) keyOf(m *Msg) *waCommon.MessageKey {
	k := &waCommon.MessageKey{RemoteJID: proto.String(e.rawChat(m).String()), FromMe: proto.Bool(m.Me), ID: proto.String(m.ID)}
	if kindOf(m.Chat) == "group" && !m.Me {
		k.Participant = proto.String(e.rawFrom(m).String())
	}
	return k
}

// chatJID is how WhatsApp itself names a chat with its settings.
func (e *Engine) chatJID(chat string) (types.JID, error) {
	j, err := types.ParseJID(chat)
	if err != nil || j.Server != types.DefaultUserServer || e.demo {
		return j, err
	}
	// chats have moved to hidden numbers: the last message tells which one is used
	if l := e.db.msgs("WHERE chat = ? AND kind NOT IN ('note', 'quiet') ORDER BY time DESC, n DESC LIMIT 1", chat); len(l) > 0 {
		return e.rawChat(l[0]), nil
	}
	return j, nil
}

func (e *Engine) patch(chat string, f func(types.JID) appstate.PatchInfo) error {
	j, err := e.chatJID(chat)
	if err != nil {
		return err
	}
	return e.net(func(c *whatsmeow.Client) error { return c.SendAppState(e.ctx, f(j)) })
}

// onoff changes one thing of a chat, there and here.
func (e *Engine) onoff(chat, col string, v any, f func(types.JID) appstate.PatchInfo) (any, error) {
	if err := e.patch(chat, f); err != nil {
		return nil, err
	}
	e.db.needs(chat)
	err := e.db.set("UPDATE chats SET "+col+" = ? WHERE id = ?", v, chat)
	e.tellChat(chat)
	return nil, err
}

var privacies = map[string]types.PrivacySettingType{"add": types.PrivacySettingTypeGroupAdd, "last": types.PrivacySettingTypeLastSeen, "about": types.PrivacySettingTypeStatus, "pic": types.PrivacySettingTypeProfile,
	"receipts": types.PrivacySettingTypeReadReceipts, "online": types.PrivacySettingTypeOnline, "calls": types.PrivacySettingTypeCallAdd, "messages": types.PrivacySettingTypeMessages}

func init() {
	add(map[string]Act{
		// people {find}: the address book, then groups with that name
		"people": func(e *Engine, a Args) (any, error) {
			f, o := fold(strings.TrimSpace(a.s("find"))), []M{}
			for _, id := range e.db.col("SELECT id FROM people WHERE name != '' AND id NOT LIKE '%@lid'") {
				if id == e.me() || f != "" && !strings.Contains(fold(e.name(id)), f) && (digits(f) == "" || !strings.Contains(id, digits(f))) {
					continue
				}
				o = append(o, e.personRow(id))
			}
			sort.SliceStable(o, func(i, j int) bool { return fold(o[i]["name"].(string)) < fold(o[j]["name"].(string)) })
			return o, nil
		},
		// number {phone}: is somebody with this number there?
		"number": func(e *Engine, a Args) (any, error) {
			n := digits(a.s("phone"))
			if len(n) < 6 {
				return nil, word("Write the number with the code of the country, such as +39")
			}
			if e.demo {
				return e.personRow(n + "@s.whatsapp.net"), nil
			}
			c, err := e.cli()
			if err != nil {
				return nil, err
			}
			l, err := c.IsOnWhatsApp(e.ctx, []string{"+" + n})
			if err != nil {
				return nil, err
			}
			for _, r := range l {
				if r.IsIn {
					if !r.PhoneNumber.IsEmpty() {
						e.twin(r.JID, r.PhoneNumber)
					}
					id := e.canon(r.JID)
					firm := ""
					if r.VerifiedName != nil && r.VerifiedName.Details != nil {
						firm = r.VerifiedName.Details.GetVerifiedName()
					}
					e.person(e.db, id, "", "", "", firm)
					go e.look(id, false)
					return e.personRow(id), nil
				}
			}
			return nil, word("This number is not on WhatsApp")
		},
		// person {id}: everything about somebody
		"person": func(e *Engine, a Args) (any, error) {
			id := a.s("id")
			if !e.demo {
				if c, err := e.cli(); err == nil {
					if j, err := types.ParseJID(id); err == nil {
						if l, err := c.GetUserInfo(e.ctx, []types.JID{j}); err == nil {
							for _, i := range l {
								e.person(e.db, id, "", "", "", "")
								e.db.set("UPDATE people SET about = ? WHERE id = ?", i.Status, id)
							}
						}
					}
				}
			}
			r := e.personRow(id)
			shared := []M{}
			for _, c := range e.db.chats("WHERE kind = 'group' AND away = 0 ORDER BY time DESC") {
				if g := e.group(c.ID); g != nil && g.member(id) != nil && g.member(e.me()) != nil {
					shared = append(shared, M{"id": c.ID, "name": e.name(c.ID), "pic": e.face(c.ID), "tint": tint(c.ID), "people": len(g.People)})
				}
			}
			r["shared"] = shared
			return r, nil
		},
		// firm {id}: what a business says of itself
		"firm": func(e *Engine, a Args) (any, error) {
			c, err := e.cli()
			if err != nil {
				return M{}, nil
			}
			j, err := types.ParseJID(a.s("id"))
			if err != nil {
				return nil, err
			}
			p, err := c.GetBusinessProfile(e.ctx, j)
			if err != nil || p == nil {
				return M{}, nil
			}
			cat := []string{}
			for _, x := range p.Categories {
				cat = append(cat, x.Name)
			}
			return M{"address": p.Address, "mail": p.Email, "kinds": strings.Join(cat, ", ")}, nil
		},
		"face": func(e *Engine, a Args) (any, error) { return e.lookAt(a.s("id"), a.b("big")) },
		// contact {id, name, first}: into the address book of the phone. No name takes it out.
		"contact": func(e *Engine, a Args) (any, error) {
			id, name := a.s("id"), strings.TrimSpace(a.s("name"))
			j, err := types.ParseJID(id)
			if err != nil {
				return nil, err
			}
			first := strings.TrimSpace(a.s("first"))
			if first == "" {
				first = strings.SplitN(name, " ", 2)[0]
			}
			if name == "" {
				return nil, word("Write a name")
			}
			err = e.net(func(c *whatsmeow.Client) error {
				return c.SendAppState(e.ctx, appstate.PatchInfo{Type: appstate.WAPatchCriticalUnblockLow, Mutations: []appstate.MutationInfo{{Index: []string{appstate.IndexContact, j.String()}, Version: 2,
					Value: &waSyncAction.SyncActionValue{ContactAction: &waSyncAction.ContactAction{FullName: proto.String(name), FirstName: proto.String(first), SaveOnPrimaryAddressbook: proto.Bool(true)}}}}})
			})
			if err != nil {
				return nil, err
			}
			e.person(e.db, id, name, first, "", "")
			e.db.set("UPDATE people SET saved = 1 WHERE id = ?", id)
			e.tellChat(id)
			return e.personRow(id), nil
		},
		// block {id, on}
		"block": func(e *Engine, a Args) (any, error) {
			j, err := types.ParseJID(a.s("id"))
			if err != nil {
				return nil, err
			}
			do := events.BlocklistChangeActionUnblock
			if a.b("on") {
				do = events.BlocklistChangeActionBlock
			}
			if err := e.net(func(c *whatsmeow.Client) error { _, err := c.UpdateBlocklist(e.ctx, j, do, ""); return err }); err != nil {
				return nil, err
			}
			e.person(e.db, a.s("id"), "", "", "", "")
			err = e.db.set("UPDATE people SET blocked = ? WHERE id = ?", a.b("on"), a.s("id"))
			e.tell("privacy", nil)
			return nil, err
		},
		"blocked": func(e *Engine, a Args) (any, error) {
			o := []M{}
			for _, id := range e.db.col("SELECT id FROM people WHERE blocked = 1") {
				o = append(o, e.personRow(id))
			}
			return o, nil
		},
		// me {name | about | pic}: what others see of me
		"me": func(e *Engine, a Args) (any, error) {
			id := e.me()
			if id == "" {
				return nil, word("This computer is not linked")
			}
			if n := strings.TrimSpace(a.s("name")); n != "" {
				if err := e.net(func(c *whatsmeow.Client) error { return c.SendAppState(e.ctx, appstate.BuildSettingPushName(n)) }); err != nil {
					return nil, err
				}
				if e.demo {
					e.db.keep("name", n)
				} else {
					e.wire.cli.Store.PushName = n
					e.wire.cli.Store.Save(e.ctx)
				}
			}
			if a.has("about") {
				t := a.s("about")
				if err := e.net(func(c *whatsmeow.Client) error { return c.SetStatusMessage(e.ctx, types.SetStatusInput{Text: &t}) }); err != nil {
					return nil, err
				}
				e.person(e.db, id, "", "", "", "")
				e.db.set("UPDATE people SET about = ? WHERE id = ?", t, id)
			}
			if a.has("pic") {
				if err := e.setFace(id, a.s("pic")); err != nil {
					return nil, err
				}
			}
			if a.b("fresh") && !e.demo {
				if c, err := e.cli(); err == nil {
					j, _ := types.ParseJID(id)
					if l, err := c.GetUserInfo(e.ctx, []types.JID{j}); err == nil {
						for _, i := range l {
							e.person(e.db, id, "", "", "", "")
							e.db.set("UPDATE people SET about = ? WHERE id = ?", i.Status, id)
						}
					}
				}
			}
			r := e.personRow(id)
			r["name"] = e.pushName()
			return r, nil
		},
		// privacy {what, to}: without an order it only tells
		"privacy": func(e *Engine, a Args) (any, error) {
			if e.demo {
				if a.has("what") {
					e.db.keep("privacy-"+a.s("what"), a.s("to"))
				}
				r := M{}
				for k := range privacies {
					r[k] = e.db.setting("privacy-"+k, "all")
				}
				return r, nil
			}
			c, err := e.cli()
			if err != nil {
				return nil, err
			}
			if a.has("what") {
				k, ok := privacies[a.s("what")]
				if !ok {
					return nil, fmt.Errorf("no such setting: %s", a.s("what"))
				}
				if _, err := c.SetPrivacySetting(e.ctx, k, types.PrivacySetting(a.s("to"))); err != nil {
					return nil, err
				}
			}
			p, err := c.TryFetchPrivacySettings(e.ctx, a.b("fresh"))
			if err != nil {
				return nil, err
			}
			return M{"add": p.GroupAdd, "last": p.LastSeen, "about": p.Status, "pic": p.Profile, "receipts": p.ReadReceipts, "online": p.Online, "calls": p.CallAdd, "messages": p.Messages}, nil
		},
		// timer {chat, secs}: without a chat for all new ones
		"timer": func(e *Engine, a Args) (any, error) {
			secs, chat := a.n("secs"), a.s("chat")
			if chat == "" {
				if err := e.net(func(c *whatsmeow.Client) error {
					return c.SetDefaultDisappearingTimer(e.ctx, time.Duration(secs)*time.Second)
				}); err != nil {
					return nil, err
				}
				return nil, e.db.keep("timer", fmt.Sprint(secs))
			}
			j, err := types.ParseJID(chat)
			if err != nil {
				return nil, err
			}
			at := time.Now()
			if err := e.net(func(c *whatsmeow.Client) error {
				return c.SetDisappearingTimer(e.ctx, j, time.Duration(secs)*time.Second, at)
			}); err != nil {
				return nil, err
			}
			if kindOf(chat) != "group" || e.demo { // a group tells by itself
				e.timed(e.db, chat, e.me(), secs, at.Unix(), fmt.Sprintf("note-timer-%d", at.Unix()), false)
			}
			e.tellChat(chat)
			return nil, nil
		},
		// mute {chat, till}: seconds since 1970, -1 for always, 0 for no more
		"mute": func(e *Engine, a Args) (any, error) {
			t := a.n("till")
			if kindOf(a.s("chat")) == "channel" {
				j, err := types.ParseJID(a.s("chat"))
				if err != nil {
					return nil, err
				}
				if err := e.net(func(c *whatsmeow.Client) error { return c.NewsletterToggleMute(e.ctx, j, t != 0) }); err != nil {
					return nil, err
				}
				e.db.set("UPDATE chats SET muted = ? WHERE id = ?", t, a.s("chat"))
				e.tellChat(a.s("chat"))
				return nil, nil
			}
			return e.onoff(a.s("chat"), "muted", t, func(j types.JID) appstate.PatchInfo {
				if t == 0 {
					return appstate.BuildMuteAbs(j, false, nil)
				}
				end := int64(-1)
				if t > 0 {
					end = t * 1000
				}
				return appstate.BuildMuteAbs(j, true, &end)
			})
		},
		"pin": func(e *Engine, a Args) (any, error) {
			v := int64(0)
			if a.b("on") {
				if e.db.num("SELECT COUNT(*) FROM chats WHERE pinned > 0 AND hidden = 0") >= 3 && !e.demo {
					return nil, word("Only three chats can be pinned")
				}
				v = now()
			}
			return e.onoff(a.s("chat"), "pinned", v, func(j types.JID) appstate.PatchInfo { return appstate.BuildPin(j, a.b("on")) })
		},
		"archive": func(e *Engine, a Args) (any, error) {
			at, k := e.span(a.s("chat"))
			if a.b("on") {
				e.db.set("UPDATE chats SET pinned = 0 WHERE id = ?", a.s("chat"))
			}
			return e.onoff(a.s("chat"), "archived", a.b("on"), func(j types.JID) appstate.PatchInfo { return appstate.BuildArchive(j, a.b("on"), at, k) })
		},
		"unread": func(e *Engine, a Args) (any, error) {
			at, k := e.span(a.s("chat"))
			return e.onoff(a.s("chat"), "marked", true, func(j types.JID) appstate.PatchInfo { return appstate.BuildMarkChatAsRead(j, false, at, k) })
		},
		// clear {chat, keep: the starred ones}
		"clear": func(e *Engine, a Args) (any, error) {
			chat := a.s("chat")
			at, k := e.span(chat)
			star := "1"
			if a.b("keep") {
				star = "0"
			}
			if err := e.patch(chat, func(j types.JID) appstate.PatchInfo {
				r := &waSyncAction.SyncActionMessageRange{LastMessageTimestamp: proto.Int64(at.Unix())}
				if k != nil {
					r.Messages = []*waSyncAction.SyncActionMessage{{Key: k, Timestamp: proto.Int64(at.Unix())}}
				}
				return appstate.PatchInfo{Type: appstate.WAPatchRegularHigh, Mutations: []appstate.MutationInfo{{Index: []string{appstate.IndexClearChat, j.String(), star, "0"}, Version: 6,
					Value: &waSyncAction.SyncActionValue{ClearChatAction: &waSyncAction.ClearChatAction{MessageRange: r}}}}}
			}); err != nil {
				return nil, err
			}
			w := "chat = ?"
			if a.b("keep") {
				w += " AND star = 0"
			}
			e.sweep(w, chat)
			e.db.set("UPDATE chats SET unread = 0, marked = 0, called = 0 WHERE id = ?", chat)
			e.tell("cleared", M{"chat": chat})
			e.tellChat(chat)
			return nil, nil
		},
		"remove": func(e *Engine, a Args) (any, error) {
			chat := a.s("chat")
			at, k := e.span(chat)
			if err := e.patch(chat, func(j types.JID) appstate.PatchInfo { return appstate.BuildDeleteChat(j, at, k, true) }); err != nil {
				return nil, err
			}
			e.sweep("chat = ?", chat)
			e.db.set("UPDATE chats SET hidden = 1, unread = 0, marked = 0, pinned = 0, draft = '' WHERE id = ?", chat)
			e.tell("removed", M{"chat": chat})
			return nil, nil
		},
	})
}

// sweep deletes messages with the files that nobody else needs.
func (e *Engine) sweep(where string, a ...any) {
	files := map[string]bool{}
	for _, m := range e.db.msgs("WHERE "+where, a...) {
		if d := m.Data.Media; d != nil && d.Path != "" {
			files[d.Path] = true
		}
	}
	e.db.erase(where, a...)
	for f := range files {
		if e.db.num("SELECT COUNT(*) FROM messages WHERE data LIKE ?", "%"+filepath.Base(f)+"%") == 0 {
			e.drop(f)
		}
	}
}
