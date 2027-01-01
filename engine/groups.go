package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

// Group is what is known of a group or a community.
type Group struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	About    string   `json:"about,omitempty"`
	AboutID  string   `json:"aboutID,omitempty"`
	Owner    string   `json:"owner,omitempty"`
	Made     int64    `json:"made,omitempty"`
	Locked   bool     `json:"locked,omitempty"`   // only admins change name, picture and so on
	Announce bool     `json:"announce,omitempty"` // only admins write
	Approve  bool     `json:"approve,omitempty"`  // admins let people in
	Adders   bool     `json:"adders,omitempty"`   // only admins add people
	Timer    int64    `json:"timer,omitempty"`
	Parent   string   `json:"parent,omitempty"` // the community that it belongs to
	Whole    bool     `json:"whole,omitempty"`  // it is a community itself
	Main     bool     `json:"main,omitempty"`   // the announcements of a community
	Hidden   bool     `json:"hidden,omitempty"` // people are named by hidden numbers
	People   []Member `json:"people,omitempty"`
}

// Member is somebody in a group. As is how WhatsApp names them there.
type Member struct {
	ID    string `json:"id"`
	As    string `json:"as,omitempty"`
	Admin bool   `json:"admin,omitempty"`
	Chief bool   `json:"chief,omitempty"`
}

func (g *Group) member(id string) *Member {
	for i := range g.People {
		if g.People[i].ID == id {
			return &g.People[i]
		}
	}
	return nil
}

// twin remembers which known number is behind a hidden one.
func (e *Engine) twin(lid, pn types.JID) {
	if lid.IsEmpty() || pn.IsEmpty() || lid.Server != types.HiddenUserServer || pn.Server != types.DefaultUserServer {
		return
	}
	e.mu.Lock()
	e.twins[lid.ToNonAD().String()] = pn.ToNonAD().String()
	e.mu.Unlock()
}

func (e *Engine) grouped(v *types.GroupInfo) *Group {
	e.twin(v.OwnerJID, v.OwnerPN)
	g := &Group{ID: v.JID.ToNonAD().String(), Name: v.Name, About: v.Topic, AboutID: v.TopicID, Owner: e.canon(v.OwnerJID), Locked: v.IsLocked, Announce: v.IsAnnounce,
		Approve: v.IsJoinApprovalRequired, Adders: v.MemberAddMode == types.GroupMemberAddModeAdmin, Whole: v.IsParent, Main: v.IsDefaultSubGroup, Hidden: v.AddressingMode == types.AddressingModeLID}
	if v.OwnerJID.IsEmpty() {
		g.Owner = ""
	}
	if !v.GroupCreated.IsZero() {
		g.Made = v.GroupCreated.Unix()
	}
	if v.IsEphemeral {
		g.Timer = int64(v.DisappearingTimer)
	}
	if !v.LinkedParentJID.IsEmpty() {
		g.Parent = v.LinkedParentJID.String()
	}
	for _, p := range v.Participants {
		if p.Error != 0 {
			continue
		}
		e.twin(p.LID, p.PhoneNumber)
		e.twin(p.JID, p.PhoneNumber)
		g.People = append(g.People, Member{ID: e.canon(p.JID), As: p.JID.ToNonAD().String(), Admin: p.IsAdmin || p.IsSuperAdmin, Chief: p.IsSuperAdmin})
	}
	return g
}

// keepGroup writes a group down, and what of it the chat shows.
func (e *Engine) keepGroup(g *Group) {
	b, err := json.Marshal(g)
	if err != nil {
		return
	}
	e.db.needs(g.ID)
	e.db.set("INSERT INTO groups VALUES (?, ?, ?) ON CONFLICT(id) DO UPDATE SET data = excluded.data, time = excluded.time", g.ID, string(b), now())
	closed := false
	if g.Announce {
		me := g.member(e.me())
		closed = me == nil || !me.Admin
	}
	e.db.set("UPDATE chats SET name = ?, parent = ?, closed = ?, away = 0, timer = ? WHERE id = ?", g.Name, g.Parent, closed, g.Timer, g.ID)
	e.mu.Lock()
	e.groups[g.ID] = g
	delete(e.names, g.ID)
	e.mu.Unlock()
}

func (e *Engine) group(id string) *Group {
	if kindOf(id) != "group" {
		return nil
	}
	e.mu.Lock()
	g := e.groups[id]
	e.mu.Unlock()
	if g != nil {
		return g
	}
	s := e.db.one("SELECT data FROM groups WHERE id = ?", id)
	if s == "" {
		return nil
	}
	g = &Group{}
	if json.Unmarshal([]byte(s), g) != nil {
		return nil
	}
	e.mu.Lock()
	e.groups[id] = g
	e.mu.Unlock()
	return g
}

// askGroup asks WhatsApp about a group again.
func (e *Engine) askGroup(id string) (*Group, error) {
	if e.demo {
		return e.group(id), nil
	}
	c, err := e.cli()
	if err != nil {
		return nil, err
	}
	j, err := types.ParseJID(id)
	if err != nil {
		return nil, err
	}
	v, err := c.GetGroupInfo(e.ctx, j)
	if err != nil {
		return nil, err
	}
	g := e.grouped(v)
	e.keepGroup(g)
	return g, nil
}

// allGroups learns the groups that I am in, and which I am not in any more.
func (e *Engine) allGroups() {
	c, err := e.cli()
	if err != nil {
		return
	}
	l, err := c.GetJoinedGroups(e.ctx)
	if err != nil {
		return
	}
	in := map[string]bool{}
	for _, v := range l {
		g := e.grouped(v)
		in[g.ID] = true
		e.keepGroup(g)
	}
	for _, id := range e.db.col("SELECT id FROM chats WHERE kind = 'group' AND away = 0") {
		if !in[id] {
			e.db.set("UPDATE chats SET away = 1 WHERE id = ?", id)
		}
	}
	e.tell("chats", nil)
}

func (e *Engine) joined(v *types.GroupInfo) {
	g := e.grouped(v)
	e.keepGroup(g)
	if c := e.db.chat(g.ID); c != nil && c.Time == 0 {
		at := now()
		if g.Made > 0 && at-g.Made < 86400 {
			at = g.Made
		}
		e.db.set("UPDATE chats SET time = ? WHERE id = ?", at, g.ID)
	}
	go e.look(g.ID, false)
	e.tellChat(g.ID)
}

// regroup: something changed in a group.
func (e *Engine) regroup(v *events.GroupInfo) {
	id := v.JID.ToNonAD().String()
	e.db.needs(id)
	by := ""
	if v.Sender != nil {
		if v.SenderPN != nil {
			e.twin(*v.Sender, *v.SenderPN)
		}
		by = e.canon(*v.Sender)
	}
	say := func(k, text string, args ...string) { e.noted(id, k, v.Timestamp, text, args...) }
	g := e.group(id)
	if g == nil {
		g = &Group{ID: id}
	}
	g2 := *g
	g2.People = append([]Member{}, g.People...)
	g = &g2
	if v.Name != nil {
		g.Name = v.Name.Name
		say("name", "{} named the group “{}”", by, g.Name)
	}
	if v.Topic != nil {
		g.About, g.AboutID = v.Topic.Topic, v.Topic.TopicID
		if v.Topic.TopicDeleted {
			g.About = ""
		}
		say("about", "{} changed the description of the group", by)
	}
	if v.Locked != nil && g.Locked != v.Locked.IsLocked {
		if g.Locked = v.Locked.IsLocked; g.Locked {
			say("lock", "{} lets only admins change the group", by)
		} else {
			say("lock", "{} lets everybody change the group", by)
		}
	}
	if v.Announce != nil && g.Announce != v.Announce.IsAnnounce {
		if g.Announce = v.Announce.IsAnnounce; g.Announce {
			say("announce", "{} lets only admins write", by)
		} else {
			say("announce", "{} lets everybody write", by)
		}
	}
	if v.Ephemeral != nil {
		g.Timer = 0
		if v.Ephemeral.IsEphemeral {
			g.Timer = int64(v.Ephemeral.DisappearingTimer)
		}
		e.timed(e.db, id, by, g.Timer, v.Timestamp.Unix(), fmt.Sprintf("note-timer-%d", v.Timestamp.Unix()), false)
	}
	if v.MembershipApprovalMode != nil {
		g.Approve = v.MembershipApprovalMode.IsJoinApprovalRequired
	}
	var came, went []string
	for _, j := range v.Join {
		p := e.canon(j)
		if g.member(p) == nil {
			g.People = append(g.People, Member{ID: p, As: j.ToNonAD().String()})
		}
		came = append(came, p)
	}
	for _, j := range v.Leave {
		p := e.canon(j)
		for i := range g.People {
			if g.People[i].ID == p {
				g.People = append(g.People[:i], g.People[i+1:]...)
				break
			}
		}
		went = append(went, p)
	}
	for i, p := range came {
		k := fmt.Sprintf("in%d", i)
		switch {
		case v.JoinReason == "invite" || by == "" || by == p:
			say(k, "{} joined with the link", p)
		default:
			say(k, "{} added {}", by, p)
		}
	}
	for i, p := range went {
		k := fmt.Sprintf("out%d", i)
		if by == "" || by == p {
			say(k, "{} left", p)
		} else {
			say(k, "{} removed {}", by, p)
		}
	}
	for i, j := range v.Promote {
		p := e.canon(j)
		if m := g.member(p); m != nil {
			m.Admin = true
		}
		say(fmt.Sprintf("up%d", i), "{} is an admin now", p)
	}
	for i, j := range v.Demote {
		p := e.canon(j)
		if m := g.member(p); m != nil {
			m.Admin, m.Chief = false, false
		}
		say(fmt.Sprintf("down%d", i), "{} is no admin any more", p)
	}
	if v.NewInviteLink != nil {
		say("link", "{} changed the link of the group", by)
	}
	if v.Link != nil && v.Link.Type == types.GroupLinkChangeTypeParent {
		g.Parent = v.Link.Group.JID.String()
	}
	if v.Unlink != nil && v.Unlink.Type == types.GroupLinkChangeTypeParent {
		g.Parent = ""
	}
	e.keepGroup(g)
	out := v.Delete != nil
	for _, p := range went {
		out = out || p == e.me()
	}
	if out {
		e.db.set("UPDATE chats SET away = 1 WHERE id = ?", id)
	}
	e.tell("group", M{"chat": id})
	e.tellChat(id)
}

func (e *Engine) memberRow(g *Group, p Member) M {
	return M{"id": p.ID, "name": e.name(p.ID), "pic": e.face(p.ID), "tint": tint(p.ID), "admin": p.Admin, "chief": p.Chief, "me": p.ID == e.me(), "about": e.db.one("SELECT about FROM people WHERE id = ?", p.ID)}
}

func (e *Engine) groupRow(g *Group) M {
	me := g.member(e.me())
	admin := me != nil && me.Admin
	l := make([]M, 0, len(g.People))
	for _, p := range g.People {
		l = append(l, e.memberRow(g, p))
	}
	sort.SliceStable(l, func(i, j int) bool {
		rank := func(m M) int {
			switch {
			case m["me"].(bool):
				return 0
			case m["admin"].(bool):
				return 1
			case strings.HasPrefix(m["name"].(string), "+"), strings.HasPrefix(m["name"].(string), "~"):
				return 3
			}
			return 2
		}
		if a, b := rank(l[i]), rank(l[j]); a != b {
			return a < b
		}
		return fold(l[i]["name"].(string)) < fold(l[j]["name"].(string))
	})
	r := M{"id": g.ID, "name": g.Name, "about": g.About, "made": g.Made, "locked": g.Locked, "announce": g.Announce, "approve": g.Approve, "adders": g.Adders,
		"timer": g.Timer, "parent": g.Parent, "whole": g.Whole, "main": g.Main, "people": l, "admin": admin, "in": me != nil, "pic": e.face(g.ID), "tint": tint(g.ID),
		"mayChange": me != nil && (admin || !g.Locked), "mayAdd": me != nil && (admin || !g.Adders)}
	if g.Owner != "" {
		r["owner"] = strings.TrimPrefix(e.name(g.Owner), "~")
		if g.Owner == e.me() {
			r["owner"] = "You"
		}
	}
	if g.Parent != "" {
		r["parentName"] = e.name(g.Parent)
	}
	return r
}

// jids reads ids of people. In a group they get the name that is used there.
func (e *Engine) jids(l []string, g *Group) ([]types.JID, error) {
	o := make([]types.JID, 0, len(l))
	for _, s := range l {
		if g != nil {
			if m := g.member(s); m != nil && m.As != "" {
				s = m.As
			}
		}
		j, err := types.ParseJID(s)
		if err != nil {
			return nil, err
		}
		o = append(o, j)
	}
	return o, nil
}

// net does something at WhatsApp. In the demo it is always done.
func (e *Engine) net(f func(*whatsmeow.Client) error) error {
	if e.demo {
		return nil
	}
	c, err := e.cli()
	if err != nil {
		return err
	}
	return f(c)
}

// inviteCode finds the code in a link.
func inviteCode(s string) string {
	s = strings.TrimSpace(s)
	for _, p := range []string{"chat.whatsapp.com/invite/", "chat.whatsapp.com/", "whatsapp.com/channel/"} {
		if i := strings.Index(s, p); i >= 0 {
			s = s[i+len(p):]
		}
	}
	return strings.FieldsFunc(s+" ", func(r rune) bool { return r == '?' || r == '/' || r == '#' || r == ' ' })[0]
}

func (e *Engine) needGroup(id string) (*Group, types.JID, error) {
	j, err := types.ParseJID(id)
	if err != nil {
		return nil, j, err
	}
	g := e.group(id)
	if g == nil {
		if g, err = e.askGroup(id); err != nil {
			return nil, j, err
		}
	}
	if g == nil {
		return nil, j, word("It was not found")
	}
	return g, j, nil
}

func init() {
	add(map[string]Act{
		// group {chat, fresh}
		"group": func(e *Engine, a Args) (any, error) {
			g := e.group(a.s("chat"))
			if g == nil || a.b("fresh") {
				n, err := e.askGroup(a.s("chat"))
				if err != nil && g == nil {
					return nil, err
				}
				if n != nil {
					g = n
				}
			}
			if g == nil {
				return nil, word("It was not found")
			}
			return e.groupRow(g), nil
		},
		// newgroup {name, people, pic, timer, community: is it one?, parent}
		"newgroup": func(e *Engine, a Args) (any, error) {
			name := strings.TrimSpace(a.s("name"))
			if name == "" {
				return nil, word("The group needs a name")
			}
			var g *Group
			if e.demo {
				g = &Group{ID: fmt.Sprintf("1203630%d@g.us", time.Now().UnixNano()%1e11), Name: name, Owner: e.me(), Made: now(), Whole: a.b("community"), Parent: a.s("parent"), Timer: a.n("timer"), People: []Member{{ID: e.me(), Admin: true, Chief: true}}}
				for _, p := range a.list("people") {
					g.People = append(g.People, Member{ID: p})
				}
				e.keepGroup(g)
				e.db.set("UPDATE chats SET time = ? WHERE id = ?", now(), g.ID)
				e.noted(g.ID, "made", time.Now(), "{} made the group “{}”", e.me(), name)
			} else {
				c, err := e.cli()
				if err != nil {
					return nil, err
				}
				who, err := e.jids(a.list("people"), nil)
				if err != nil {
					return nil, err
				}
				q := whatsmeow.ReqCreateGroup{Name: name, Participants: who, GroupParent: types.GroupParent{IsParent: a.b("community")}}
				if t := a.n("timer"); t > 0 {
					q.GroupEphemeral = types.GroupEphemeral{IsEphemeral: true, DisappearingTimer: uint32(t)}
				}
				if p := a.s("parent"); p != "" {
					if q.GroupLinkedParent.LinkedParentJID, err = types.ParseJID(p); err != nil {
						return nil, err
					}
				}
				v, err := c.CreateGroup(e.ctx, q)
				if err != nil {
					return nil, err
				}
				g = e.grouped(v)
				e.joined(v)
			}
			if p := a.s("pic"); p != "" {
				if err := e.setFace(g.ID, p); err != nil {
					e.tell("fault", M{"text": plain(err)})
				}
			}
			if t := strings.TrimSpace(a.s("about")); t != "" {
				j, _ := types.ParseJID(g.ID)
				if e.net(func(c *whatsmeow.Client) error { return c.SetGroupDescription(e.ctx, j, t) }) == nil {
					g.About = t
					e.keepGroup(g)
				}
			}
			e.tellChat(g.ID)
			return M{"id": g.ID}, nil
		},
		// setgroup {chat, name | about | pic | locked | announce | approve | adders}
		"setgroup": func(e *Engine, a Args) (any, error) {
			g, j, err := e.needGroup(a.s("chat"))
			if err != nil {
				return nil, err
			}
			n := *g
			do := func(k string, f func(*whatsmeow.Client) error, done func()) {
				if err == nil && a.has(k) {
					if err = e.net(f); err == nil {
						done()
					}
				}
			}
			do("name", func(c *whatsmeow.Client) error { return c.SetGroupName(e.ctx, j, a.s("name")) }, func() { n.Name = a.s("name") })
			do("about", func(c *whatsmeow.Client) error { return c.SetGroupDescription(e.ctx, j, a.s("about")) }, func() { n.About = a.s("about") })
			do("locked", func(c *whatsmeow.Client) error { return c.SetGroupLocked(e.ctx, j, a.b("locked")) }, func() { n.Locked = a.b("locked") })
			do("announce", func(c *whatsmeow.Client) error { return c.SetGroupAnnounce(e.ctx, j, a.b("announce")) }, func() { n.Announce = a.b("announce") })
			do("approve", func(c *whatsmeow.Client) error { return c.SetGroupJoinApprovalMode(e.ctx, j, a.b("approve")) }, func() { n.Approve = a.b("approve") })
			do("adders", func(c *whatsmeow.Client) error {
				m := types.GroupMemberAddModeAllMember
				if a.b("adders") {
					m = types.GroupMemberAddModeAdmin
				}
				return c.SetGroupMemberAddMode(e.ctx, j, m)
			}, func() { n.Adders = a.b("adders") })
			e.keepGroup(&n)
			if err == nil && a.has("pic") {
				err = e.setFace(n.ID, a.s("pic"))
			}
			e.tell("group", M{"chat": n.ID})
			e.tellChat(n.ID)
			return nil, err
		},
		// members {chat, who, what: add|remove|promote|demote}
		"members": func(e *Engine, a Args) (any, error) {
			g, j, err := e.needGroup(a.s("chat"))
			if err != nil {
				return nil, err
			}
			who, err := e.jids(a.list("who"), g)
			if err != nil {
				return nil, err
			}
			bad := []string{}
			if e.demo {
				n := *g
				n.People = nil
				for _, m := range g.People {
					for _, w := range a.list("who") {
						if m.ID == w {
							switch a.s("what") {
							case "remove":
								m.ID = ""
							case "promote":
								m.Admin = true
							case "demote":
								m.Admin = false
							}
						}
					}
					if m.ID != "" {
						n.People = append(n.People, m)
					}
				}
				for _, w := range a.list("who") {
					if a.s("what") == "add" && n.member(w) == nil {
						n.People = append(n.People, Member{ID: w})
					}
				}
				e.keepGroup(&n)
				e.tell("group", M{"chat": n.ID})
				return bad, nil
			}
			err = e.net(func(c *whatsmeow.Client) error {
				l, err := c.UpdateGroupParticipants(e.ctx, j, who, whatsmeow.ParticipantChange(a.s("what")))
				for _, p := range l {
					if p.Error != 0 {
						bad = append(bad, strings.TrimPrefix(e.name(e.canon(p.JID)), "~"))
					}
				}
				return err
			})
			if err != nil {
				return nil, err
			}
			_, err = e.askGroup(g.ID)
			e.tell("group", M{"chat": g.ID})
			return bad, err
		},
		"leave": func(e *Engine, a Args) (any, error) {
			g, j, err := e.needGroup(a.s("chat"))
			if err != nil {
				return nil, err
			}
			if err := e.net(func(c *whatsmeow.Client) error { return c.LeaveGroup(e.ctx, j) }); err != nil {
				return nil, err
			}
			n := *g
			n.People = nil
			for _, m := range g.People {
				if m.ID != e.me() {
					n.People = append(n.People, m)
				}
			}
			e.keepGroup(&n)
			e.db.set("UPDATE chats SET away = 1 WHERE id = ?", g.ID)
			e.tellChat(g.ID)
			return nil, nil
		},
		// link {chat, reset}: the invitation of a group
		"link": func(e *Engine, a Args) (any, error) {
			if e.demo {
				return "https://chat.whatsapp.com/DEMOdemoDEMOdemoDEMO00", nil
			}
			_, j, err := e.needGroup(a.s("chat"))
			if err != nil {
				return nil, err
			}
			c, err := e.cli()
			if err != nil {
				return nil, err
			}
			return c.GetGroupInviteLink(e.ctx, j, a.b("reset"))
		},
		// invited {link} or {chat, id}: what is behind an invitation
		"invited": func(e *Engine, a Args) (any, error) {
			if e.demo {
				return M{"id": "", "name": "Book club", "about": "One book a month", "people": 12, "in": false, "approve": false}, nil
			}
			c, err := e.cli()
			if err != nil {
				return nil, err
			}
			var v *types.GroupInfo
			if m := e.db.msg(a.s("chat"), a.s("id")); m != nil && m.Data.Invite != nil {
				i := m.Data.Invite
				j, err := types.ParseJID(i.Group)
				if err != nil {
					return nil, err
				}
				by, _ := types.ParseJID(i.From)
				if v, err = c.GetGroupInfoFromInvite(e.ctx, j, by, i.Code, i.Till); err != nil {
					return nil, err
				}
			} else if v, err = c.GetGroupInfoFromLink(e.ctx, inviteCode(a.s("link"))); err != nil {
				return nil, err
			}
			ch := e.db.chat(v.JID.String())
			return M{"id": v.JID.String(), "name": v.Name, "about": v.Topic, "people": max(v.ParticipantCount, len(v.Participants)), "in": ch != nil && !ch.Away && e.group(ch.ID) != nil, "approve": v.IsJoinApprovalRequired}, nil
		},
		"join": func(e *Engine, a Args) (any, error) {
			if e.demo {
				return nil, word("This is only a demonstration")
			}
			c, err := e.cli()
			if err != nil {
				return nil, err
			}
			if m := e.db.msg(a.s("chat"), a.s("id")); m != nil && m.Data.Invite != nil {
				i := m.Data.Invite
				j, err := types.ParseJID(i.Group)
				if err != nil {
					return nil, err
				}
				by, _ := types.ParseJID(i.From)
				if err := c.JoinGroupWithInvite(e.ctx, j, by, i.Code, i.Till); err != nil {
					return nil, err
				}
				_, err = e.askGroup(j.String())
				return M{"id": j.String()}, err
			}
			j, err := c.JoinGroupWithLink(e.ctx, inviteCode(a.s("link")))
			if err != nil {
				return nil, err
			}
			return M{"id": j.String()}, nil
		},
		// requests {chat}: who wants to come in; answer {chat, who, yes}
		"requests": func(e *Engine, a Args) (any, error) {
			o := []M{}
			if e.demo {
				return o, nil
			}
			_, j, err := e.needGroup(a.s("chat"))
			if err != nil {
				return nil, err
			}
			c, err := e.cli()
			if err != nil {
				return nil, err
			}
			l, err := c.GetGroupRequestParticipants(e.ctx, j)
			for _, p := range l {
				id := e.canon(p.JID)
				o = append(o, M{"id": id, "as": p.JID.String(), "name": e.name(id), "pic": e.face(id), "tint": tint(id), "time": p.RequestedAt.Unix()})
			}
			return o, err
		},
		"answer": func(e *Engine, a Args) (any, error) {
			_, j, err := e.needGroup(a.s("chat"))
			if err != nil {
				return nil, err
			}
			who, err := e.jids(a.list("who"), nil)
			if err != nil {
				return nil, err
			}
			do := whatsmeow.ParticipantChangeReject
			if a.b("yes") {
				do = whatsmeow.ParticipantChangeApprove
			}
			return nil, e.net(func(c *whatsmeow.Client) error {
				_, err := c.UpdateGroupRequestParticipants(e.ctx, j, who, do)
				return err
			})
		},
		// communities: each with the chats of the groups in it that one is in
		"communities": func(e *Engine, _ Args) (any, error) {
			o := []M{}
			for _, c := range e.db.chats("WHERE kind = 'group' AND away = 0 ORDER BY time DESC") {
				g := e.group(c.ID)
				if g == nil || !g.Whole {
					continue
				}
				l := []M{}
				for _, x := range e.db.chats("WHERE parent = ? AND away = 0 ORDER BY time DESC", c.ID) {
					r, n := e.chatRow(x), e.group(x.ID)
					if r["main"] = n != nil && n.Main; n != nil && n.Main {
						l = append([]M{r}, l...)
					} else {
						l = append(l, r)
					}
				}
				r := e.chatRow(c)
				r["groups"], r["people"] = l, len(g.People)
				o = append(o, r)
			}
			return o, nil
		},
		// community {chat}: the groups in it
		"community": func(e *Engine, a Args) (any, error) {
			o := []M{}
			row := func(id, name string, main bool) M {
				c := e.db.chat(id)
				return M{"id": id, "name": name, "main": main, "in": c != nil && !c.Away && e.group(id) != nil, "pic": e.face(id), "tint": tint(id)}
			}
			if e.demo {
				for _, c := range e.db.chats("WHERE parent = ?", a.s("chat")) {
					g := e.group(c.ID)
					o = append(o, row(c.ID, e.name(c.ID), g != nil && g.Main))
				}
				return o, nil
			}
			_, j, err := e.needGroup(a.s("chat"))
			if err != nil {
				return nil, err
			}
			c, err := e.cli()
			if err != nil {
				return nil, err
			}
			l, err := c.GetSubGroups(e.ctx, j)
			for _, t := range l {
				o = append(o, row(t.JID.String(), t.Name, t.IsDefaultSubGroup))
			}
			return o, err
		},
		// tie {parent, chat, on}: put a group into a community, or take it out
		"tie": func(e *Engine, a Args) (any, error) {
			g, j, err := e.needGroup(a.s("chat"))
			if err != nil {
				return nil, err
			}
			p, err := types.ParseJID(a.s("parent"))
			if err != nil {
				return nil, err
			}
			if err := e.net(func(c *whatsmeow.Client) error {
				if a.b("on") {
					return c.LinkGroup(e.ctx, p, j)
				}
				return c.UnlinkGroup(e.ctx, p, j)
			}); err != nil {
				return nil, err
			}
			n := *g
			n.Parent = ""
			if a.b("on") {
				n.Parent = p.String()
			}
			e.keepGroup(&n)
			e.tell("group", M{"chat": g.ID})
			return nil, nil
		},
	})
}

// setFace gives a group, or me, another picture. No path takes it away.
func (e *Engine) setFace(id, path string) error {
	var b []byte
	if path != "" {
		img, err := e.open1(path)
		if err != nil {
			return err
		}
		if b, err = jpegOf(square(img, 640), 88); err != nil {
			return err
		}
	}
	j, err := types.ParseJID(id)
	if err != nil {
		return err
	}
	if id == e.me() {
		j = types.EmptyJID
	}
	if err := e.net(func(c *whatsmeow.Client) error { _, err := c.SetGroupPhoto(e.ctx, j, b); return err }); err != nil {
		return err
	}
	file := ""
	if b != nil {
		file = e.at("faces", fmt.Sprintf("%s-%d.jpg", safe(id), time.Now().UnixNano()))
		if err := os.WriteFile(file, b, 0o600); err != nil {
			return err
		}
	}
	e.setFacePath(id, "", file)
	return nil
}
