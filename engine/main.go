// The engine of WhatsApp (for astraOS): it talks to WhatsApp for the app in Lyra.
//
//	whatsastra-engine FOLDER [--demo] [--ffmpeg PROGRAM]
//
// Each line on the standard input is an order in JSON, {"ask": 1, "do": "chats", …};
// each line on the standard output is an answer, {"ask": 1, "ok": …} or {"ask": 1, "bad": "…"},
// or news, {"on": "msg", …}. Everything is kept in FOLDER. With --demo there is no
// WhatsApp at all: invented people answer, so that the app can be tried and tested.
//
// Copyright (C) 2026 The astraOS project. Licensed under the GNU GPL, version 3 or later.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"sort"
	"sync"
	"syscall"
	"time"

	"go.mau.fi/whatsmeow/types"
)

// M is a thing in JSON.
type M = map[string]any

// Engine holds everything that the acts need.
type Engine struct {
	dir  string
	demo bool
	db   *Store
	wire *Wire // the line to WhatsApp; without a client in the demo
	ctx  context.Context

	say  sync.Mutex
	out  *bufio.Writer
	mute bool // nobody listens (tests)
	tool string // ffmpeg, where it is not on the way (phones)
	news []M  // what was said, for tests

	mu     sync.Mutex
	open   string // the chat that is on the screen
	front  bool   // is the window in front?
	names  map[string]string
	twins  map[string]string // hidden numbers and the known ones
	groups map[string]*Group
	busy   map[string]bool // media on their way
	typing map[string]time.Time
	out1   map[string]bool      // messages that wait to go out
	rings  map[string]types.JID // calls, and where they come from

	queue chan func() // what is sent goes one after the other
}

// NewEngine opens the folder.
func NewEngine(ctx context.Context, dir string, demo bool) (*Engine, error) {
	for _, d := range []string{"", "media", "faces", "work"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	db, err := OpenStore(filepath.Join(dir, "chats.db"))
	if err != nil {
		return nil, err
	}
	e := &Engine{dir: dir, demo: demo, db: db, ctx: ctx, out: bufio.NewWriter(os.Stdout),
		names: map[string]string{}, twins: map[string]string{}, groups: map[string]*Group{},
		busy: map[string]bool{}, typing: map[string]time.Time{}, out1: map[string]bool{}, rings: map[string]types.JID{}, queue: make(chan func(), 256)}
	go func() {
		for f := range e.queue {
			e.guard("queue", f)
		}
	}()
	return e, nil
}

// guard keeps one fault from taking everything down.
func (e *Engine) guard(what string, f func()) {
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "fault in %s: %v\n%s\n", what, r, debug.Stack())
		}
	}()
	f()
}

func (e *Engine) line(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		fmt.Fprintln(os.Stderr, "json:", err)
		return
	}
	e.say.Lock()
	defer e.say.Unlock()
	if e.mute {
		if m, ok := v.(M); ok {
			e.news = append(e.news, m)
		}
		return
	}
	e.out.Write(b)
	e.out.WriteByte('\n')
	e.out.Flush()
}

// tell gives news to the app.
func (e *Engine) tell(on string, m M) {
	if m == nil {
		m = M{}
	}
	m["on"] = on
	e.line(m)
}

// Args are what an order brings along.
type Args map[string]any

func (a Args) s(k string) string { s, _ := a[k].(string); return s }
func (a Args) b(k string) bool   { b, _ := a[k].(bool); return b }
func (a Args) has(k string) bool { v, ok := a[k]; return ok && v != nil }
func (a Args) n(k string) int64 {
	switch v := a[k].(type) {
	case float64:
		return int64(v)
	case json.Number:
		n, _ := v.Int64()
		return n
	}
	return 0
}
func (a Args) f(k string) float64 { f, _ := a[k].(float64); return f }
func (a Args) list(k string) []string {
	l, _ := a[k].([]any)
	o := make([]string, 0, len(l))
	for _, v := range l {
		if s, ok := v.(string); ok {
			o = append(o, s)
		}
	}
	return o
}
func (a Args) things(k string) []Args {
	l, _ := a[k].([]any)
	var o []Args
	for _, v := range l {
		if m, ok := v.(map[string]any); ok {
			o = append(o, Args(m))
		}
	}
	return o
}

// Act is what can be ordered.
type Act func(*Engine, Args) (any, error)

var acts = map[string]Act{}

func add(m map[string]Act) {
	for k, f := range m {
		if _, there := acts[k]; there {
			panic("two acts are called " + k)
		}
		acts[k] = f
	}
}

func (e *Engine) do(a Args) {
	n := a["ask"] // (not "id": that is the name of a message, a person, a group)
	f, ok := acts[a.s("do")]
	if !ok {
		e.line(M{"ask": n, "bad": "unknown order: " + a.s("do")})
		return
	}
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "fault in %s: %v\n%s\n", a.s("do"), r, debug.Stack())
			e.line(M{"ask": n, "bad": "Something went wrong"})
		}
	}()
	v, err := f(e, a)
	if err != nil {
		e.line(M{"ask": n, "bad": plain(err)})
		return
	}
	if v == nil {
		v = true
	}
	e.line(M{"ask": n, "ok": v})
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--acts" {
		var l []string
		for k := range acts {
			l = append(l, k)
		}
		sort.Strings(l)
		for _, k := range l {
			fmt.Println(k)
		}
		return
	}
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "whatsastra-engine FOLDER [--demo] [--ffmpeg PROGRAM]")
		os.Exit(2)
	}
	demo, tool := false, ""
	for i := 2; i < len(os.Args); i++ {
		switch os.Args[i] {
		case "--demo":
			demo = true
		case "--ffmpeg":
			if i++; i < len(os.Args) {
				tool = os.Args[i]
			}
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if demo {
		// always the same people, always from the beginning
		os.RemoveAll(filepath.Join(os.Args[1], "demo"))
		os.Args[1] = filepath.Join(os.Args[1], "demo")
	}
	free, err := alone(os.Args[1])
	if err != nil {
		fmt.Println(`{"on":"state","state":"twice"}`)
		os.Exit(3)
	}
	defer free()
	e, err := NewEngine(ctx, os.Args[1], demo)
	if err != nil {
		b, _ := json.Marshal(M{"on": "state", "state": "broken", "text": plain(err)})
		fmt.Println(string(b))
		os.Exit(1)
	}
	e.tool = tool
	if demo {
		e.stage()
	}
	if err := e.connect(); err != nil {
		e.tell("state", M{"state": "broken", "text": plain(err)})
	}
	go func() {
		in := bufio.NewScanner(os.Stdin)
		in.Buffer(make([]byte, 1<<16), 1<<26)
		for in.Scan() {
			var a Args
			if json.Unmarshal(in.Bytes(), &a) == nil && a != nil {
				go e.do(a)
			}
		}
		stop() // the app is gone
	}()
	<-ctx.Done()
	e.close()
}

func (e *Engine) close() {
	if e.wire != nil && e.wire.cli != nil {
		e.wire.cli.Disconnect()
	}
	e.db.Close()
}

// alone sees to it that only one engine uses the folder.
func alone(dir string) (func(), error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("another one is running")
	}
	return func() { f.Close() }, nil
}
