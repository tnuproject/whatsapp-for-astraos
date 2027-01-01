package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"math"
	"math/rand"
	"os"
	"strings"
	"time"
)

// The demo: people and groups that do not exist, for trying the app without WhatsApp.

const (
	demoMe      = "393330000001@s.whatsapp.net"
	demoChannel = "120363000000000009@newsletter"
	demoGroup   = "120363000000000001@g.us"
)

func num(n int) string { return fmt.Sprintf("3933300000%02d@s.whatsapp.net", n) }

// scene paints a landscape. The same seed gives the same one.
func scene(w, h int, seed int64) *image.RGBA {
	r := rand.New(rand.NewSource(seed))
	o := image.NewRGBA(image.Rect(0, 0, w, h))
	hue := r.Float64()
	at := func(h, s, v float64) color.RGBA {
		h = math.Mod(h+1, 1) * 6
		f := func(n float64) uint8 {
			k := math.Mod(n+h, 6)
			return uint8(255 * (v - v*s*math.Max(0, math.Min(math.Min(k, 4-k), 1))))
		}
		return color.RGBA{f(5), f(3), f(1), 255}
	}
	mix := func(a, b color.RGBA, t float64) color.RGBA {
		m := func(x, y uint8) uint8 { return uint8(float64(x) + (float64(y)-float64(x))*t) }
		return color.RGBA{m(a.R, b.R), m(a.G, b.G), m(a.B, b.B), 255}
	}
	top, low := at(hue, 0.55, 0.62), at(hue+0.42, 0.42, 0.98)
	sx, sy, sr := float64(w)*(0.2+0.6*r.Float64()), float64(h)*(0.22+0.2*r.Float64()), float64(min(w, h))*0.085
	type hill struct {
		y, a, b, p, q float64
		c             color.RGBA
	}
	var hills []hill
	for i := 0; i < 4; i++ {
		t := float64(i) / 3
		hills = append(hills, hill{y: 0.48 + 0.14*float64(i), a: 0.05 + 0.03*r.Float64(), b: 0.015, p: r.Float64() * 6, q: 1.5 + 2*r.Float64(), c: at(hue+0.05*t, 0.35+0.35*t, 0.62-0.42*t)})
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			fx, fy := float64(x)/float64(w), float64(y)/float64(h)
			c := mix(top, low, math.Min(1, fy*1.7))
			d := math.Hypot(float64(x)-sx, float64(y)-sy)
			c = mix(c, color.RGBA{255, 244, 214, 255}, math.Max(0, math.Min(1, sr-d+0.5)))
			if d > sr {
				c = mix(c, color.RGBA{255, 236, 200, 255}, 0.55*math.Exp(-(d-sr)/(sr*1.6)))
			}
			for _, l := range hills {
				e := (l.y + l.a*math.Sin(l.p+fx*6.28*l.q) + l.b*math.Sin(l.p*3+fx*6.28*l.q*3.7)) * float64(h)
				if t := math.Max(0, math.Min(1, float64(y)-e+0.5)); t > 0 {
					c = mix(c, l.c, t)
				}
			}
			_ = fy
			o.SetRGBA(x, y, c)
		}
	}
	return o
}

// hum makes a sound that rises and falls like somebody talking.
func hum(secs float64) []byte {
	const rate = 16000
	n := int(secs * rate)
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+2*n))
	b.WriteString("WAVEfmt ")
	binary.Write(&b, binary.LittleEndian, []uint16{16, 0, 1, 1, rate & 0xffff, rate >> 16, (rate * 2) & 0xffff, (rate * 2) >> 16, 2, 16})
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(2*n))
	ph := 0.0
	for i := 0; i < n; i++ {
		t := float64(i) / rate
		env := math.Pow(math.Abs(math.Sin(t*5.1)), 0.7) * (0.45 + 0.55*math.Abs(math.Sin(t*1.3+0.4)))
		ph += 2 * math.Pi * (150 + 45*math.Sin(t*2.7) + 20*math.Sin(t*7.3)) / rate
		v := (math.Sin(ph) + 0.5*math.Sin(2*ph) + 0.25*math.Sin(3*ph)) * env * 6500
		binary.Write(&b, binary.LittleEndian, int16(v))
	}
	return b.Bytes()
}

func (e *Engine) demoPicture(w, h int, seed int64) *Media {
	img := scene(w, h, seed)
	b, _ := jpegOf(img, 88)
	t := e.at("work", fmt.Sprintf("demo-%d.jpg", seed))
	os.WriteFile(t, b, 0o600)
	d := &Media{Mime: "image/jpeg", W: w, H: h}
	d.Path, d.Hash, d.Size, _ = e.adopt(t, ".jpg")
	s, _ := jpegOf(fit(img, 100), 60)
	d.Thumb = e.thumb(s)
	return d
}

func (e *Engine) demoVoice(secs float64) *Media {
	b := hum(secs)
	t := e.at("work", "demo.wav")
	os.WriteFile(t, b, 0o600)
	d := &Media{Mime: "audio/wav", Secs: secs, Wave: peaks(b[44:], 64)}
	d.Path, d.Hash, d.Size, _ = e.adopt(t, ".wav")
	return d
}

// stage sets the demo up.
func (e *Engine) stage() {
	e.db.tx(func(s *Store) error {
		for i, n := range []string{"Marta Rinaldi", "Leo Conti", "Sofia Greco", "Noah Weber", "Emma Laurent", "Luca Ferri", "Giulia Moretti", "Tom Baker", "Nonna", "Davide Serra", "Irene Costa"} {
			e.person(s, num(i+10), n, strings.SplitN(n, " ", 2)[0], "", "")
			s.set("UPDATE people SET saved = 1, about = ? WHERE id = ?", []string{"At the lake 🏞️", "Busy", "Hey there! I am using WhatsApp.", "Coffee first", "Paris ↔ Milan", "", "🎻", "In a meeting", "", "Out running", "Reading"}[i], num(i+10))
		}
		e.person(s, num(30), "", "", "Paolo B.", "")
		e.person(s, demoMe, "", "", "Ada", "")
		s.set("UPDATE people SET about = 'Building things' WHERE id = ?", demoMe)
		return nil
	})
	for i, k := range map[int]int64{10: 3, 12: 8, 14: 15, 16: 21, 17: 29} {
		b, _ := jpegOf(scene(320, 320, k), 88)
		p := e.at("faces", fmt.Sprintf("demo-%d.jpg", i))
		os.WriteFile(p, b, 0o600)
		e.db.set("INSERT INTO faces VALUES (?, 'demo', ?, ?)", num(i), p, now())
	}
	b, _ := jpegOf(scene(320, 320, 44), 88)
	p := e.at("faces", "demo-group.jpg")
	os.WriteFile(p, b, 0o600)
	e.db.set("INSERT INTO faces VALUES (?, 'demo', ?, ?)", demoGroup, p, now())

	day := time.Now()
	morning := time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, day.Location()).Unix()
	base := now()
	n := 0
	say := func(chat, who string, ago int64, kind, text string, d Data) *Msg {
		n++
		m := &Msg{Chat: chat, ID: fmt.Sprintf("DEMO%04d", n), Sender: who, Me: who == demoMe, Time: base - ago, Kind: kind, Text: text, Data: d, Seen: true}
		if m.Me {
			m.Status = 3
		}
		e.db.needs(chat)
		e.db.put(m)
		e.db.set("UPDATE chats SET time = MAX(time, ?) WHERE id = ?", m.Time, chat)
		return m
	}
	const hour, dayS = 3600, 86400
	marta, leo, sofia, noah, emma, luca, giulia, tom, nonna, davide, irene := num(10), num(11), num(12), num(13), num(14), num(15), num(16), num(17), num(18), num(19), num(20)

	// a long chat with everything in it
	for i := 40; i > 0; i-- {
		who, t := marta, []string{"Did you see the light this morning?", "We should go back to the lake", "I found the old map 🗺️", "The train leaves at eight, I think", "Bring the good camera"}[i%5]
		if i%3 == 0 {
			who, t = demoMe, []string{"Yes! It was wonderful", "Let me check the calendar", "On my way", "Sure 👍"}[i%4]
		}
		say(marta, who, 3*dayS+int64(i)*900, "text", t, Data{})
	}
	say(marta, marta, 26*hour, "text", "Look what I found in the drawer", Data{})
	pic := say(marta, marta, 26*hour-60, "photo", "The lake, two summers ago", Data{Media: e.demoPicture(1200, 800, 7)})
	e.db.set("INSERT INTO reactions VALUES (?, ?, ?, ?, ?)", marta, pic.ID, demoMe, "❤️", base)
	say(marta, demoMe, 25*hour, "text", "What a *beautiful* evening that was. I still have the _whole_ album somewhere", Data{Reply: &Reply{ID: pic.ID, Who: marta, Kind: "photo", Text: pic.Text, Thumb: pic.Data.Media.Thumb}})
	say(marta, marta, 24*hour, "voice", "", Data{Media: e.demoVoice(9.4)})
	say(marta, demoMe, 5*hour, "text", "Shall we go on Saturday? The weather looks good: https://astraos.it", Data{Link: &Link{URL: "https://astraos.it", Title: "astraOS", Text: "A desktop that is all yours", Thumb: e.demoPicture(600, 315, 12).Path}})
	say(marta, marta, 4*hour, "place", "", Data{Place: &Place{Lat: 45.9857, Lon: 9.2612, Name: "Bellagio", Text: "Lake Como, Italy"}})
	q := say(marta, marta, 2*hour, "poll", "", Data{Poll: &Poll{Name: "What do we bring?", Many: 0, Options: []string{"Sandwiches", "Cake 🍰", "Fruit"}}})
	e.db.set("INSERT INTO votes VALUES (?, ?, ?, ?, ?)", marta, q.ID, marta, `["`+optionHash("Cake 🍰")+`"]`, base)
	say(marta, demoMe, 1800, "text", "Perfect. I'll take the first train", Data{})
	say(marta, marta, 1200, "text", "😍", Data{})
	last := say(marta, marta, 900, "text", "See you at the station at 8:15 then!", Data{})
	_ = last
	e.db.set("UPDATE chats SET pinned = ?, unread = 0, liked = 1 WHERE id = ?", base, marta)

	// a group
	g := &Group{ID: demoGroup, Name: "Mountain weekend", About: "Hut, snowshoes, cheese. In this order.", Owner: leo, Made: base - 40*dayS, People: []Member{{ID: leo, Admin: true, Chief: true}, {ID: demoMe, Admin: true}, {ID: sofia}, {ID: noah}, {ID: emma}, {ID: num(30)}}}
	e.keepGroup(g)
	say(demoGroup, leo, 9*dayS, "note", "", Data{Note: &Note{Text: "{} made the group “{}”", Args: []string{leo, g.Name}}})
	say(demoGroup, leo, 9*dayS-60, "text", "The hut is booked! *Friday to Sunday*. Bring:\n- warm socks\n- a torch\n- cheese 🧀", Data{})
	say(demoGroup, sofia, 2*dayS, "text", "I can take three people in the car", Data{})
	say(demoGroup, noah, 2*dayS-120, "text", "One seat for me please!", Data{Reply: &Reply{ID: "DEMO0000", Who: sofia, Kind: "text", Text: "I can take three people in the car"}})
	say(demoGroup, num(30), 2*dayS-300, "text", "Can I bring my dog?", Data{})
	x := say(demoGroup, emma, 7*hour, "photo", "", Data{Media: e.demoPicture(900, 1200, 19)})
	e.db.set("INSERT INTO reactions VALUES (?, ?, ?, '😮', 1), (?, ?, ?, '😮', 2), (?, ?, ?, '❤️', 3)", demoGroup, x.ID, leo, demoGroup, x.ID, sofia, demoGroup, x.ID, demoMe)
	say(demoGroup, emma, 7*hour-20, "photo", "", Data{Media: e.demoPicture(1200, 900, 23)})
	say(demoGroup, demoMe, 6*hour, "file", "", Data{Media: e.demoFile("Route and huts.pdf")})
	v := say(demoGroup, leo, 3*hour, "event", "", Data{Event: &Event{Name: "Departure", Text: "We meet in front of the station", Place: "Milano Centrale", Start: morning + 3*dayS + 7*hour}})
	_ = v
	say(demoGroup, sofia, 400, "text", "@393330000001 did you pack the torch?", Data{Mentions: []string{demoMe}})
	e.db.set("UPDATE chats SET unread = 3, called = 1 WHERE id = ?", demoGroup)
	e.db.set("UPDATE messages SET seen = 0 WHERE chat = ? AND time > ?", demoGroup, base-3*hour-1)

	// others
	say(leo, demoMe, 28*hour, "text", "The draft is in the shared folder", Data{})
	say(leo, leo, 27*hour, "film", "How it moves now", Data{Media: &Media{Mime: "video/mp4", W: 1280, H: 720, Secs: 42, Size: 18_400_000, Hash: strings.Repeat("ab", 32), Thumb: e.demoPicture(480, 270, 31).Path}})
	say(leo, demoMe, 26*hour, "text", "Wow, that is *so* smooth", Data{})
	say(sofia, sofia, 3*hour, "text", "Dinner at ours on Thursday?", Data{})
	say(sofia, demoMe, 2*hour, "voice", "", Data{Media: e.demoVoice(4.2)})
	say(sofia, sofia, 3000, "text", "Great!! I'll cook 🍝", Data{})
	e.db.set("UPDATE chats SET unread = 1 WHERE id = ?", sofia)
	say(giulia, giulia, 30*hour, "person", "", Data{People: []Card{card("Tom Baker", writeCard("Tom Baker", tom))}})
	say(giulia, demoMe, 29*hour, "text", "Thank you!", Data{})
	say(nonna, nonna, 2*dayS, "text", "Have you eaten?", Data{})
	d := say(nonna, demoMe, 2*dayS-600, "text", "Yes, nonna ❤️", Data{})
	d.Status = 4
	say(tom, tom, 4*dayS, "text", "I sent the wrong file, sorry", Data{})
	w := say(tom, tom, 4*dayS-100, "text", "", Data{})
	e.db.set("UPDATE messages SET gone = 1 WHERE n = ?", w.N)
	e.db.set("UPDATE chats SET muted = -1 WHERE id = ?", tom)
	say(davide, davide, 6*dayS, "text", "Same time tomorrow? 🏃", Data{})
	say(irene, irene, 20*dayS, "text", "The book is on your desk", Data{})
	e.db.set("UPDATE chats SET archived = 1 WHERE id = ?", irene)
	say(luca, demoMe, 8*dayS, "text", "Happy birthday Luca! 🎉", Data{})
	say(demoMe, demoMe, 5*dayS, "text", "Shopping: milk, bread, light bulbs", Data{})
	for i := range 6 {
		id := fmt.Sprintf("3933300010%02d@s.whatsapp.net", i)
		e.person(e.db, id, []string{"Anna Riva", "Marco Villa", "Chiara Neri", "Hans Keller", "Lucía Vega", "Pierre Blanc"}[i], "", "", "")
		say(id, id, int64(10+i)*dayS, "text", []string{"Thanks again for the help", "See you on Monday", "👍", "I will send it tonight", "¡Hasta pronto!", "Merci beaucoup"}[i], Data{})
	}

	// a community
	c := &Group{ID: "120363000000000005@g.us", Name: "Via Roma 12", Whole: true, Owner: giulia, Made: base - 200*dayS, People: []Member{{ID: giulia, Admin: true, Chief: true}, {ID: demoMe}, {ID: luca}}}
	e.keepGroup(c)
	e.db.set("UPDATE chats SET hidden = 1 WHERE id = ?", c.ID)
	a := &Group{ID: "120363000000000006@g.us", Name: "Via Roma 12: announcements", Parent: c.ID, Main: true, Announce: true, Owner: giulia, Made: c.Made, People: c.People}
	e.keepGroup(a)
	say(a.ID, giulia, 5*hour, "text", "The lift is being repaired *tomorrow morning*", Data{})
	yard := &Group{ID: "120363000000000007@g.us", Name: "Courtyard and garden", Parent: c.ID, Owner: luca, Made: c.Made, People: c.People}
	e.keepGroup(yard)
	say(yard.ID, luca, 50*hour, "text", "The roses are out 🌹", Data{})

	// a channel
	e.db.needs(demoChannel)
	e.db.set("UPDATE chats SET name = 'Night Sky', closed = 1, unread = 1 WHERE id = ?", demoChannel)
	e.db.keep("channel/"+demoChannel, "48213\nsubscriber\ntrue\n0029VaDEMO\nWhat there is to see up there tonight")
	say(demoChannel, demoChannel, 30*hour, "text", "Jupiter is right above the moon this evening. No telescope needed!", Data{Views: 18200, Taps: map[string]int{"😮": 210, "❤️": 96}, Server: 1})
	say(demoChannel, demoChannel, 6*hour, "photo", "Last night, from the hills", Data{Media: e.demoPicture(1200, 800, 52), Views: 9100, Taps: map[string]int{"❤️": 312, "🔭": 40}, Server: 2})

	// statuses and calls
	for i, t := range []struct {
		who  string
		seed int64
		text string
		seen bool
	}{{marta, 61, "Good morning from here", false}, {marta, 62, "", false}, {emma, 63, "Paris in the rain", false}, {tom, 64, "", true}} {
		m := say(statusID, t.who, int64(9-i)*hour/2, "photo", t.text, Data{Media: e.demoPicture(720, 1280, t.seed)})
		e.db.set("UPDATE messages SET seen = ? WHERE n = ?", t.seen, m.N)
	}
	say(statusID, noah, 2*hour, "text", "One should always carry a pencil", Data{Colour: "#0a7d6c"})
	e.db.set("UPDATE messages SET seen = 0 WHERE chat = ? AND sender = ?", statusID, noah)
	for i, l := range []struct {
		who       string
		film, me  bool
		res       string
		ago, secs int64
	}{{sofia, false, false, "missed", 4 * hour, 0}, {marta, true, true, "taken", 27 * hour, 1260}, {nonna, false, false, "taken", 2 * dayS, 340}, {leo, false, false, "refused", 5 * dayS, 0}} {
		e.db.set("INSERT INTO calls VALUES (?, ?, ?, ?, ?, ?, ?, ?)", fmt.Sprint("demo", i), l.who, l.who, l.film, l.me, l.res, base-l.ago, l.secs)
	}
	for i := range 6 {
		b := e.demoSticker(int64(70 + i))
		h := hex.EncodeToString([]byte{byte(i), 1, 2, 3})
		p := e.at("media", "sticker-"+h+".png")
		os.WriteFile(p, b, 0o600)
		e.db.set("INSERT INTO stickers VALUES (?, ?, NULL, ?, 0)", h, p, base-int64(i))
	}
}

func (e *Engine) demoFile(name string) *Media {
	t := e.at("work", "demo.pdf")
	os.WriteFile(t, []byte("%PDF-1.4\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj\n2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj\n3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 595 842]>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF\n"), 0o600)
	d := &Media{Name: name, Mime: "application/pdf", Pages: 4}
	d.Path, d.Hash, _, _ = e.adopt(t, ".pdf")
	d.Size = 1_240_000
	return d
}

// demoSticker draws a face with a mood.
func (e *Engine) demoSticker(seed int64) []byte {
	const n = 256
	r := rand.New(rand.NewSource(seed))
	o := image.NewNRGBA(image.Rect(0, 0, n, n))
	c := scene(8, 8, seed).RGBAAt(4, 1)
	smile := r.Float64()*1.6 - 0.4
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			fx, fy := float64(x)-n/2, float64(y)-n/2
			d := math.Hypot(fx, fy)
			a := math.Max(0, math.Min(1, 116-d))
			v := color.NRGBA{255, 255, 255, uint8(255 * a)}
			if d < 104 {
				v = color.NRGBA{c.R/2 + 110, c.G/2 + 110, c.B/2 + 90, 255}
			}
			eye := math.Min(math.Hypot((fx-36)/11, (fy+22)/16), math.Hypot((fx+36)/11, (fy+22)/16))
			mouth := math.Abs(fy - (34 + smile*(18-fx*fx/90)))
			if eye < 1 || math.Abs(fx) < 40 && mouth < 5 {
				v = color.NRGBA{40, 30, 50, 255}
			}
			o.SetNRGBA(x, y, v)
		}
	}
	return pngOf(o)
}

// act: in the demo messages arrive at once, and sometimes somebody answers.
func (e *Engine) act(m *Msg) {
	step := func(wait time.Duration, st int) {
		time.Sleep(wait)
		e.db.set("UPDATE messages SET status = ? WHERE n = ?", st, m.N)
		e.tell("status", M{"chat": m.Chat, "id": m.ID, "status": st})
	}
	step(250*time.Millisecond, 1)
	e.tellChat(m.Chat)
	go func() {
		if m.Chat == statusID || m.Chat == demoMe || kindOf(m.Chat) == "channel" {
			return
		}
		step(500*time.Millisecond, 2)
		step(900*time.Millisecond, 3)
		who := m.Chat
		if g := e.group(m.Chat); g != nil {
			if who = g.People[0].ID; who == demoMe && len(g.People) > 1 {
				who = g.People[1].ID
			}
			if g.Announce {
				return
			}
		}
		if m.Text == "" || m.Data.Forward > 0 {
			return
		}
		e.typed(m.Chat, who, true, "")
		time.Sleep(1600 * time.Millisecond)
		e.typed(m.Chat, who, false, "")
		t := []string{"Sounds good!", "Ha, exactly 😄", "Let me think about it", "Yes, count me in", "Tell me more"}[len(m.Text)%5]
		e.arrive(e.db, &Msg{Chat: m.Chat, ID: e.newID(), Sender: who, Time: now(), Kind: "text", Text: t}, false)
	}()
}
