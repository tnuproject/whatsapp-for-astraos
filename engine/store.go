package main

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type runner interface {
	Exec(string, ...any) (sql.Result, error)
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

// Store keeps chats and messages. x is the database, or one transaction in it.
type Store struct {
	db *sql.DB
	x  runner
}

const pragmas = "?_pragma=busy_timeout(15000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_txlock=immediate"

const schema = `
CREATE TABLE IF NOT EXISTS chats (
	id TEXT PRIMARY KEY, kind TEXT NOT NULL, name TEXT NOT NULL DEFAULT '', time INTEGER NOT NULL DEFAULT 0,
	unread INTEGER NOT NULL DEFAULT 0, marked INTEGER NOT NULL DEFAULT 0, called INTEGER NOT NULL DEFAULT 0,
	pinned INTEGER NOT NULL DEFAULT 0, archived INTEGER NOT NULL DEFAULT 0, muted INTEGER NOT NULL DEFAULT 0,
	timer INTEGER NOT NULL DEFAULT 0, timerset INTEGER NOT NULL DEFAULT 0, draft TEXT NOT NULL DEFAULT '',
	parent TEXT NOT NULL DEFAULT '', closed INTEGER NOT NULL DEFAULT 0, away INTEGER NOT NULL DEFAULT 0,
	hidden INTEGER NOT NULL DEFAULT 0, liked INTEGER NOT NULL DEFAULT 0, whole INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS messages (
	n INTEGER PRIMARY KEY AUTOINCREMENT, chat TEXT NOT NULL, id TEXT NOT NULL, sender TEXT NOT NULL, me INTEGER NOT NULL,
	time INTEGER NOT NULL, kind TEXT NOT NULL, text TEXT NOT NULL DEFAULT '', plain TEXT NOT NULL DEFAULT '',
	data TEXT NOT NULL DEFAULT '{}', raw BLOB, status INTEGER NOT NULL DEFAULT 0, star INTEGER NOT NULL DEFAULT 0,
	edited INTEGER NOT NULL DEFAULT 0, gone INTEGER NOT NULL DEFAULT 0, seen INTEGER NOT NULL DEFAULT 0,
	pin INTEGER NOT NULL DEFAULT 0, till INTEGER NOT NULL DEFAULT 0, UNIQUE(chat, id));
CREATE INDEX IF NOT EXISTS by_time ON messages(chat, time, n);
CREATE INDEX IF NOT EXISTS by_kind ON messages(kind, time);
CREATE INDEX IF NOT EXISTS by_star ON messages(star) WHERE star = 1;
CREATE INDEX IF NOT EXISTS by_till ON messages(till) WHERE till > 0;
CREATE TABLE IF NOT EXISTS reactions (chat TEXT, id TEXT, sender TEXT, emoji TEXT, time INTEGER, PRIMARY KEY(chat, id, sender)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS votes (chat TEXT, id TEXT, sender TEXT, picks TEXT, time INTEGER, PRIMARY KEY(chat, id, sender)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS receipts (chat TEXT, id TEXT, who TEXT, got INTEGER NOT NULL DEFAULT 0, read INTEGER NOT NULL DEFAULT 0, played INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(chat, id, who)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS people (id TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT '', first TEXT NOT NULL DEFAULT '', push TEXT NOT NULL DEFAULT '', firm TEXT NOT NULL DEFAULT '', phone TEXT NOT NULL DEFAULT '', about TEXT NOT NULL DEFAULT '', saved INTEGER NOT NULL DEFAULT 0, blocked INTEGER NOT NULL DEFAULT 0) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS faces (id TEXT PRIMARY KEY, pic TEXT NOT NULL DEFAULT '', path TEXT NOT NULL DEFAULT '', time INTEGER NOT NULL DEFAULT 0) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS groups (id TEXT PRIMARY KEY, data TEXT NOT NULL, time INTEGER NOT NULL) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS calls (id TEXT PRIMARY KEY, chat TEXT, who TEXT, video INTEGER, me INTEGER, result TEXT, time INTEGER, secs INTEGER) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS stickers (hash TEXT PRIMARY KEY, path TEXT, raw BLOB, time INTEGER, liked INTEGER NOT NULL DEFAULT 0) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value TEXT) WITHOUT ROWID;
`

// OpenStore opens the database, and makes it if there is none.
func OpenStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+pragmas)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db: db, x: db}, nil
}

// Close closes it.
func (s *Store) Close() { s.db.Close() }

// tx does several things as one.
func (s *Store) tx(f func(*Store) error) error {
	if _, in := s.x.(*sql.Tx); in {
		return f(s)
	}
	t, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer t.Rollback()
	if err := f(&Store{db: s.db, x: t}); err != nil {
		return err
	}
	return t.Commit()
}

func (s *Store) set(q string, a ...any) error { _, err := s.x.Exec(q, a...); return err }
func (s *Store) one(q string, a ...any) string {
	var v sql.NullString
	s.x.QueryRow(q, a...).Scan(&v)
	return v.String
}
func (s *Store) num(q string, a ...any) int64 {
	var v sql.NullInt64
	s.x.QueryRow(q, a...).Scan(&v)
	return v.Int64
}
func (s *Store) col(q string, a ...any) []string {
	r, err := s.x.Query(q, a...)
	if err != nil {
		return nil
	}
	defer r.Close()
	var o []string
	for r.Next() {
		var v sql.NullString
		if r.Scan(&v) == nil {
			o = append(o, v.String)
		}
	}
	return o
}

func (s *Store) setting(k, or string) string {
	var v string
	if s.x.QueryRow("SELECT value FROM settings WHERE key = ?", k).Scan(&v) != nil {
		return or
	}
	return v
}
func (s *Store) keep(k, v string) error {
	return s.set("INSERT INTO settings VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", k, v)
}

// Chat is one line in the list.
type Chat struct {
	ID, Kind, Name, Draft, Parent               string
	Time, Unread, Pinned, Muted, Timer, TimerAt int64
	Marked, Called, Archived, Closed, Away      bool
	Hidden, Liked, Whole                        bool
}

const chatCols = "id, kind, name, time, unread, marked, called, pinned, archived, muted, timer, timerset, draft, parent, closed, away, hidden, liked, whole"

func scanChat(r interface{ Scan(...any) error }) (*Chat, error) {
	c := &Chat{}
	err := r.Scan(&c.ID, &c.Kind, &c.Name, &c.Time, &c.Unread, &c.Marked, &c.Called, &c.Pinned, &c.Archived, &c.Muted, &c.Timer, &c.TimerAt, &c.Draft, &c.Parent, &c.Closed, &c.Away, &c.Hidden, &c.Liked, &c.Whole)
	return c, err
}

func (s *Store) chat(id string) *Chat {
	c, err := scanChat(s.x.QueryRow("SELECT "+chatCols+" FROM chats WHERE id = ?", id))
	if err != nil {
		return nil
	}
	return c
}

// needs gives the chat, and makes it if it is new.
func (s *Store) needs(id string) *Chat {
	if c := s.chat(id); c != nil {
		return c
	}
	s.set("INSERT OR IGNORE INTO chats (id, kind) VALUES (?, ?)", id, kindOf(id))
	return s.chat(id)
}

func (s *Store) chats(where string, a ...any) []*Chat {
	r, err := s.x.Query("SELECT "+chatCols+" FROM chats "+where, a...)
	if err != nil {
		return nil
	}
	defer r.Close()
	var o []*Chat
	for r.Next() {
		if c, err := scanChat(r); err == nil {
			o = append(o, c)
		}
	}
	return o
}

func kindOf(id string) string {
	switch {
	case id == statusID:
		return "status"
	case strings.HasSuffix(id, "@g.us"):
		return "group"
	case strings.HasSuffix(id, "@newsletter"):
		return "channel"
	case strings.HasSuffix(id, "@broadcast"):
		return "list"
	}
	return "person"
}

const statusID = "status@broadcast"

// Msg is one message. Status: -1 failed, 0 waits, 1 sent, 2 there, 3 read, 4 played.
type Msg struct {
	N, Time, Pin, Till     int64
	Chat, ID, Sender       string
	Kind, Text             string
	Me, Star, Edited, Gone bool
	Seen                   bool
	Status                 int
	Data                   Data
	Raw                    []byte
}

// Data is what only some messages have.
type Data struct {
	From     string         `json:"from,omitempty"` // the sender as WhatsApp names them
	In       string         `json:"in,omitempty"`   // the chat as WhatsApp names it, if not as here
	Push     string         `json:"push,omitempty"`
	Mentions []string       `json:"mentions,omitempty"`
	Reply    *Reply         `json:"reply,omitempty"`
	Forward  int            `json:"forward,omitempty"`
	Media    *Media         `json:"media,omitempty"`
	Link     *Link          `json:"link,omitempty"`
	Poll     *Poll          `json:"poll,omitempty"`
	People   []Card         `json:"people,omitempty"`
	Place    *Place         `json:"place,omitempty"`
	Event    *Event         `json:"event,omitempty"`
	Invite   *Invite        `json:"invite,omitempty"`
	Note     *Note          `json:"note,omitempty"`
	Colour   string         `json:"colour,omitempty"` // of a status in words
	Server   int            `json:"server,omitempty"` // the number of a message in a channel
	Views    int            `json:"views,omitempty"`
	Taps     map[string]int `json:"taps,omitempty"` // reactions in a channel
	Timer    int64          `json:"timer,omitempty"`
}

// Reply is what a message answers to.
type Reply struct {
	ID    string `json:"id"`
	Who   string `json:"who"`
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	Chat  string `json:"chat,omitempty"`
	Thumb string `json:"thumb,omitempty"`
}

// Media is a picture, a film, a sound, a sticker or a file.
type Media struct {
	Path  string    `json:"path,omitempty"`
	Thumb string    `json:"thumb,omitempty"`
	Name  string    `json:"name,omitempty"`
	Mime  string    `json:"mime,omitempty"`
	Hash  string    `json:"hash,omitempty"`
	Size  int64     `json:"size,omitempty"`
	W     int       `json:"w,omitempty"`
	H     int       `json:"h,omitempty"`
	Secs  float64   `json:"secs,omitempty"`
	Pages int       `json:"pages,omitempty"`
	Wave  []float64 `json:"wave,omitempty"`
	Gif   bool      `json:"gif,omitempty"`
	Moves bool      `json:"moves,omitempty"`
	Lost  bool      `json:"lost,omitempty"` // it is not on the servers any more
	Round bool      `json:"round,omitempty"` // a film of oneself, shown as a circle
	Once  bool      `json:"once,omitempty"` // whoever gets it can look at it one time
}

// Link is what a page says of itself.
type Link struct {
	URL   string `json:"url"`
	Title string `json:"title,omitempty"`
	Text  string `json:"text,omitempty"`
	Thumb string `json:"thumb,omitempty"`
}

// Poll is a question with answers to choose from.
type Poll struct {
	Name    string   `json:"name"`
	Many    int      `json:"many"` // how many may be chosen, 0 for any number
	Options []string `json:"options"`
}

// Card is somebody's address.
type Card struct {
	Name   string  `json:"name"`
	Phones []Phone `json:"phones"`
	Card   string  `json:"card,omitempty"`
}

// Phone is a number, and the chat with it if it is on WhatsApp.
type Phone struct {
	Number string `json:"number"`
	ID     string `json:"id,omitempty"`
}

// Place is somewhere on the map.
type Place struct {
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
	Name string  `json:"name,omitempty"`
	Text string  `json:"text,omitempty"`
	Live bool    `json:"live,omitempty"`
}

// Event is a date to keep.
type Event struct {
	Name  string `json:"name"`
	Text  string `json:"text,omitempty"`
	Place string `json:"place,omitempty"`
	Start int64  `json:"start"`
	End   int64  `json:"end,omitempty"`
	Off   bool   `json:"off,omitempty"`
}

// Invite leads into a group.
type Invite struct {
	Group string `json:"group"`
	Name  string `json:"name"`
	Code  string `json:"code"`
	Till  int64  `json:"till"`
	From  string `json:"from"`
}

// Note is a line in the middle: somebody came, went, or changed something.
// Text has a {} for each of Args; ids of people in Args are shown by name.
type Note struct {
	Text string   `json:"text"`
	Args []string `json:"args,omitempty"`
}

const msgCols = "n, chat, id, sender, me, time, kind, text, data, raw, status, star, edited, gone, seen, pin, till"

func scanMsg(r interface{ Scan(...any) error }) (*Msg, error) {
	m := &Msg{}
	var data string
	err := r.Scan(&m.N, &m.Chat, &m.ID, &m.Sender, &m.Me, &m.Time, &m.Kind, &m.Text, &data, &m.Raw, &m.Status, &m.Star, &m.Edited, &m.Gone, &m.Seen, &m.Pin, &m.Till)
	if err == nil {
		json.Unmarshal([]byte(data), &m.Data)
	}
	return m, err
}

func (s *Store) msg(chat, id string) *Msg {
	m, err := scanMsg(s.x.QueryRow("SELECT "+msgCols+" FROM messages WHERE chat = ? AND id = ?", chat, id))
	if err != nil {
		return nil
	}
	return m
}

func (s *Store) msgs(rest string, a ...any) []*Msg {
	r, err := s.x.Query("SELECT "+msgCols+" FROM messages "+rest, a...)
	if err != nil {
		return nil
	}
	defer r.Close()
	var o []*Msg
	for r.Next() {
		if m, err := scanMsg(r); err == nil {
			o = append(o, m)
		}
	}
	return o
}

// put keeps a message. A second one with the same id changes the first, but what is
// known already (a star, a file that is here) stays. It says whether it is new.
func (s *Store) put(m *Msg) (bool, error) {
	data, err := json.Marshal(m.Data)
	if err != nil {
		return false, err
	}
	old := s.msg(m.Chat, m.ID)
	if old == nil {
		r, err := s.x.Exec("INSERT INTO messages (chat, id, sender, me, time, kind, text, plain, data, raw, status, star, edited, gone, seen, pin, till) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
			m.Chat, m.ID, m.Sender, m.Me, m.Time, m.Kind, m.Text, fold(m.findable()), string(data), m.Raw, m.Status, m.Star, m.Edited, m.Gone, m.Seen, m.Pin, m.Till)
		if err != nil {
			return false, err
		}
		m.N, _ = r.LastInsertId()
		return true, nil
	}
	m.N = old.N
	if old.Gone {
		return false, nil
	}
	if a, b := old.Data.Media, m.Data.Media; a != nil && b != nil && b.Path == "" && a.Hash == b.Hash {
		b.Path = a.Path
		if b.Thumb == "" {
			b.Thumb = a.Thumb
		}
		data, _ = json.Marshal(m.Data)
	}
	if m.Status < old.Status {
		m.Status = old.Status
	}
	m.Star = m.Star || old.Star
	m.Seen = m.Seen || old.Seen
	return false, s.set("UPDATE messages SET sender = ?, me = ?, kind = ?, text = ?, plain = ?, data = ?, raw = ?, status = ?, star = ?, edited = ?, gone = ?, seen = ?, till = ? WHERE n = ?",
		m.Sender, m.Me, m.Kind, m.Text, fold(m.findable()), string(data), m.Raw, m.Status, m.Star, m.Edited || old.Edited, m.Gone, m.Seen, m.Till, m.N)
}

// data writes back what changed in Data.
func (s *Store) data(m *Msg) error {
	b, err := json.Marshal(m.Data)
	if err != nil {
		return err
	}
	return s.set("UPDATE messages SET data = ? WHERE n = ?", string(b), m.N)
}

// findable is what the search looks through.
func (m *Msg) findable() string {
	t := []string{m.Text}
	d := &m.Data
	if d.Media != nil && m.Kind == "file" {
		t = append(t, d.Media.Name)
	}
	if d.Link != nil {
		t = append(t, d.Link.Title)
	}
	if d.Poll != nil {
		t = append(t, d.Poll.Name)
		t = append(t, d.Poll.Options...)
	}
	for _, p := range d.People {
		t = append(t, p.Name)
	}
	if d.Place != nil {
		t = append(t, d.Place.Name, d.Place.Text)
	}
	if d.Event != nil {
		t = append(t, d.Event.Name, d.Event.Text)
	}
	return strings.TrimSpace(strings.Join(t, " "))
}

// last is the newest message of a chat that one would show in the list.
func (s *Store) last(chat string) *Msg {
	l := s.msgs("WHERE chat = ? AND kind != 'quiet' ORDER BY time DESC, n DESC LIMIT 1", chat)
	if len(l) == 0 {
		return nil
	}
	return l[0]
}

// erase takes messages away, with everything that hangs on them.
func (s *Store) erase(where string, a ...any) error {
	return s.tx(func(s *Store) error {
		for _, t := range []string{"reactions", "votes", "receipts"} {
			if err := s.set("DELETE FROM "+t+" WHERE (chat, id) IN (SELECT chat, id FROM messages WHERE "+where+")", a...); err != nil {
				return err
			}
		}
		return s.set("DELETE FROM messages WHERE "+where, a...)
	})
}

func now() int64 { return time.Now().Unix() }
