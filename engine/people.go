package main

import (
	"strings"

	"go.mau.fi/whatsmeow/types"
)

// canon gives every person one id: the known number if there is one, without the device.
func (e *Engine) canon(j types.JID) string {
	j = j.ToNonAD()
	if j.Server == types.LegacyUserServer {
		j.Server = types.DefaultUserServer
	}
	if j.Server != types.HiddenUserServer {
		return j.String()
	}
	s := j.String()
	e.mu.Lock()
	t, ok := e.twins[s]
	e.mu.Unlock()
	if ok {
		return t
	}
	if e.wire != nil && e.wire.cli != nil && e.wire.cli.Store.LIDs != nil {
		if p, err := e.wire.cli.Store.LIDs.GetPNForLID(e.ctx, j); err == nil && !p.IsEmpty() {
			t = p.ToNonAD().String()
			e.mu.Lock()
			e.twins[s] = t
			e.mu.Unlock()
			return t
		}
		if own := e.wire.cli.Store.GetLID(); !own.IsEmpty() && own.User == j.User {
			return e.me()
		}
	}
	return s
}

func (e *Engine) canonText(s string) string {
	if s == "" {
		return ""
	}
	j, err := types.ParseJID(s)
	if err != nil {
		return s
	}
	return e.canon(j)
}

// me is my own id.
func (e *Engine) me() string {
	if e.demo {
		return demoMe
	}
	if e.wire != nil && e.wire.cli != nil && e.wire.cli.Store.ID != nil {
		return e.wire.cli.Store.ID.ToNonAD().String()
	}
	return ""
}

// name is what somebody is called here: as in the address book, or as they call
// themselves (with a wave before it), or their number.
func (e *Engine) name(id string) string {
	e.mu.Lock()
	n, ok := e.names[id]
	e.mu.Unlock()
	if ok {
		return n
	}
	n = e.nameNow(e.db, id)
	e.mu.Lock()
	e.names[id] = n
	e.mu.Unlock()
	return n
}

func (e *Engine) nameNow(s *Store, id string) string {
	switch kindOf(id) {
	case "group", "channel", "list", "status":
		if c := s.chat(id); c != nil && c.Name != "" {
			return c.Name
		}
		return map[string]string{"group": "Group", "channel": "Channel", "list": "Broadcast list", "status": "Status"}[kindOf(id)]
	}
	var name, push, firm, ph string
	s.x.QueryRow("SELECT name, push, firm, phone FROM people WHERE id = ?", id).Scan(&name, &push, &firm, &ph)
	switch {
	case name != "":
		return name
	case firm != "":
		return firm
	case push != "":
		return "~" + push
	case ph != "":
		return ph
	case strings.HasSuffix(id, "@lid"):
		if c := s.chat(id); c != nil && c.Name != "" {
			return c.Name
		}
		return "Somebody"
	}
	return phone(strings.SplitN(id, "@", 2)[0])
}

// first is the short name.
func (e *Engine) first(id string) string {
	if id == e.me() {
		return "You"
	}
	if f := e.db.one("SELECT first FROM people WHERE id = ? AND name != ''", id); f != "" {
		return f
	}
	n := e.name(id)
	if strings.HasPrefix(n, "+") {
		return n
	}
	return strings.SplitN(n, " ", 2)[0]
}

// person keeps what is learnt of somebody. Empty fields say nothing.
func (e *Engine) person(s *Store, id, name, first, push, firm string) {
	if id == "" || kindOf(id) != "person" {
		return
	}
	s.set(`INSERT INTO people (id, name, first, push, firm) VALUES (?, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET
		name = CASE WHEN excluded.name != '' THEN excluded.name ELSE name END, first = CASE WHEN excluded.first != '' THEN excluded.first ELSE first END,
		push = CASE WHEN excluded.push != '' THEN excluded.push ELSE push END, firm = CASE WHEN excluded.firm != '' THEN excluded.firm ELSE firm END`, id, name, first, push, firm)
	e.mu.Lock()
	delete(e.names, id)
	e.mu.Unlock()
}

func (e *Engine) forget(id string) {
	e.mu.Lock()
	delete(e.names, id)
	e.mu.Unlock()
}

// mentions gives the names behind the numbers that a text speaks of.
func (e *Engine) mentions(d *Data) (who, ids map[string]string) {
	if len(d.Mentions) == 0 {
		return nil, nil
	}
	who, ids = map[string]string{}, map[string]string{}
	for _, m := range d.Mentions {
		n := strings.SplitN(m, "@", 2)[0]
		id := e.canonText(m)
		ids[n] = id
		if id == e.me() {
			who[n] = "You"
		} else {
			who[n] = strings.TrimPrefix(e.name(id), "~")
		}
	}
	return who, ids
}

// face is the picture of a person or a group, if it is here.
func (e *Engine) face(id string) string { return e.db.one("SELECT path FROM faces WHERE id = ?", id) }

// tint gives everybody in a group their own colour.
func tint(id string) int {
	h := uint32(2166136261)
	for i := 0; i < len(id); i++ {
		h = (h ^ uint32(id[i])) * 16777619
	}
	return int(h>>7) % 12
}
