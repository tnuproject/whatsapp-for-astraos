package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/proto/waE2E"
	"go.mau.fi/whatsmeow/proto/waMmsRetry"
	"go.mau.fi/whatsmeow/types/events"
	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
	"google.golang.org/protobuf/proto"
)

func there(path string) bool {
	if path == "" {
		return false
	}
	s, err := os.Stat(path)
	return err == nil && s.Mode().IsRegular()
}

// drop deletes a file, but only one of ours.
func (e *Engine) drop(path string) {
	r, err := filepath.Rel(e.dir, path)
	if err != nil || strings.HasPrefix(r, "..") || !(strings.HasPrefix(r, "media"+string(filepath.Separator)) || strings.HasPrefix(r, "faces"+string(filepath.Separator)) || strings.HasPrefix(r, "work"+string(filepath.Separator))) {
		return
	}
	os.Remove(path)
}

// thumb keeps the small picture that comes along with a message.
func (e *Engine) thumb(b []byte) string {
	if len(b) < 64 {
		return ""
	}
	h := sha256.Sum256(b)
	p := e.at("media", "t-"+hex.EncodeToString(h[:10])+".jpg")
	if !there(p) && os.WriteFile(p, b, 0o600) != nil {
		return ""
	}
	return p
}

// kinds of files, for a computer that has no list of its own
var mimes = map[string]string{".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".gif": "image/gif", ".webp": "image/webp", ".heic": "image/heic", ".avif": "image/avif", ".bmp": "image/bmp", ".tif": "image/tiff", ".tiff": "image/tiff", ".svg": "image/svg+xml",
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/quicktime", ".mkv": "video/x-matroska", ".webm": "video/webm", ".avi": "video/x-msvideo", ".3gp": "video/3gpp",
	".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".aac": "audio/aac", ".ogg": "audio/ogg", ".opus": "audio/ogg", ".oga": "audio/ogg", ".flac": "audio/flac", ".wav": "audio/wav", ".amr": "audio/amr",
	".pdf": "application/pdf", ".txt": "text/plain", ".md": "text/markdown", ".csv": "text/csv", ".zip": "application/zip", ".vcf": "text/vcard", ".json": "application/json", ".html": "text/html",
	".doc": "application/msword", ".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document", ".xls": "application/vnd.ms-excel", ".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".ppt": "application/vnd.ms-powerpoint", ".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation", ".odt": "application/vnd.oasis.opendocument.text", ".ods": "application/vnd.oasis.opendocument.spreadsheet", ".odp": "application/vnd.oasis.opendocument.presentation"}

func mimeOf(path string) string {
	x := strings.ToLower(filepath.Ext(path))
	if m := mimes[x]; m != "" {
		return m
	}
	if m := mime.TypeByExtension(x); m != "" {
		return strings.SplitN(m, ";", 2)[0]
	}
	f, err := os.Open(path)
	if err != nil {
		return "application/octet-stream"
	}
	defer f.Close()
	b := make([]byte, 512)
	n, _ := f.Read(b)
	return strings.SplitN(http.DetectContentType(b[:n]), ";", 2)[0]
}

func extOf(m *Media) string {
	if x := strings.ToLower(filepath.Ext(m.Name)); x != "" && len(x) < 9 && strings.Trim(x[1:], "abcdefghijklmnopqrstuvwxyz0123456789") == "" {
		return x
	}
	t := strings.TrimSpace(strings.SplitN(m.Mime, ";", 2)[0])
	switch t {
	case "image/jpeg":
		return ".jpg"
	case "audio/ogg":
		return ".ogg"
	case "video/mp4":
		return ".mp4"
	case "audio/mp4":
		return ".m4a"
	case "audio/mpeg":
		return ".mp3"
	case "image/webp":
		return ".webp"
	}
	best := ""
	for x, v := range mimes {
		if v == t && (best == "" || x < best) {
			best = x
		}
	}
	if best == "" {
		return ".bin"
	}
	return best
}

// auto: is this fetched without asking?
func (e *Engine) auto(m *Msg) bool {
	d := m.Data.Media
	if d == nil || d.Path != "" || m.Gone || m.Kind == "call" {
		return false
	}
	switch m.Kind {
	case "sticker", "voice":
		return d.Size < 8<<20
	case "photo":
		return d.Size < 16<<20 && e.db.setting("auto", "true") == "true"
	case "film":
		return d.Gif && d.Size < 16<<20 && e.db.setting("auto", "true") == "true"
	}
	return false
}

type part interface {
	whatsmeow.DownloadableMessage
	GetMediaKey() []byte
}

// fileOf is the file in a message, and what sets a new place where it lies.
func fileOf(x *waE2E.Message) (part, func(string)) {
	switch {
	case x.ImageMessage != nil:
		return x.ImageMessage, func(p string) { x.ImageMessage.DirectPath, x.ImageMessage.URL = &p, nil }
	case x.VideoMessage != nil:
		return x.VideoMessage, func(p string) { x.VideoMessage.DirectPath, x.VideoMessage.URL = &p, nil }
	case x.PtvMessage != nil:
		return x.PtvMessage, func(p string) { x.PtvMessage.DirectPath, x.PtvMessage.URL = &p, nil }
	case x.AudioMessage != nil:
		return x.AudioMessage, func(p string) { x.AudioMessage.DirectPath, x.AudioMessage.URL = &p, nil }
	case x.DocumentMessage != nil:
		return x.DocumentMessage, func(p string) { x.DocumentMessage.DirectPath, x.DocumentMessage.URL = &p, nil }
	case x.StickerMessage != nil:
		return x.StickerMessage, func(p string) { x.StickerMessage.DirectPath, x.StickerMessage.URL = &p, nil }
	}
	return nil, nil
}

// fetch brings the file of a message here.
func (e *Engine) fetch(chat, id string) (string, error) {
	m := e.db.msg(chat, id)
	if m == nil || m.Data.Media == nil {
		return "", word("This message is not here")
	}
	d := m.Data.Media
	if there(d.Path) {
		return d.Path, nil
	}
	if e.demo || m.Raw == nil {
		return "", word("This file is not here")
	}
	k := chat + "/" + id
	e.mu.Lock()
	busy := e.busy[k]
	e.busy[k] = true
	e.mu.Unlock()
	if busy {
		return "", nil
	}
	e.tellMsg(m, false)
	p, err := e.bring(m)
	e.mu.Lock()
	delete(e.busy, k)
	e.mu.Unlock()
	n := e.db.msg(chat, id)
	if n == nil || n.Data.Media == nil {
		return "", nil
	}
	if err == nil {
		n.Data.Media.Path, n.Data.Media.Lost = p, false
	} else if errors.Is(err, whatsmeow.ErrMediaNotAvailableOnPhone) || errors.Is(err, errLost) {
		n.Data.Media.Lost, err = true, word("This file is not on WhatsApp's servers any more")
	}
	e.db.data(n)
	if m.Kind == "sticker" && err == nil {
		e.db.set("UPDATE stickers SET path = ? WHERE hash = ?", p, d.Hash)
	}
	e.tellMsg(n, false)
	return p, err
}

var errLost = errors.New("lost")

func (e *Engine) bring(m *Msg) (string, error) {
	d := m.Data.Media
	// the same file may be here from another message
	name := d.Hash
	if name == "" {
		name = safe(m.ID)
	}
	path := e.at("media", name+extOf(d))
	if there(path) {
		return path, nil
	}
	c, err := e.cli()
	if err != nil {
		return "", err
	}
	x := &waE2E.Message{}
	if err := proto.Unmarshal(m.Raw, x); err != nil {
		return "", err
	}
	f, move := fileOf(x)
	if f == nil {
		return "", word("This file is not here")
	}
	b, err := c.Download(e.ctx, f)
	if errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith404) || errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith410) || errors.Is(err, whatsmeow.ErrMediaDownloadFailedWith403) || errors.Is(err, whatsmeow.ErrNoURLPresent) {
		// too old for the servers: the phone may put it there again
		var p string
		if p, err = e.beg(c, m, f.GetMediaKey()); err != nil {
			return "", err
		}
		move(p)
		b, err = c.Download(e.ctx, f)
	}
	if err != nil && !errors.Is(err, whatsmeow.ErrFileLengthMismatch) {
		return "", err
	}
	return path, writeWhole(path, b)
}

func writeWhole(path string, b []byte) error {
	t := path + ".part"
	if err := os.WriteFile(t, b, 0o600); err != nil {
		return err
	}
	return os.Rename(t, path)
}

func (e *Engine) beg(c *whatsmeow.Client, m *Msg, key []byte) (string, error) {
	w := make(chan *events.MediaRetry, 1)
	e.wire.mu.Lock()
	e.wire.waits[m.ID] = w
	e.wire.mu.Unlock()
	defer func() {
		e.wire.mu.Lock()
		delete(e.wire.waits, m.ID)
		e.wire.mu.Unlock()
	}()
	if err := c.SendMediaRetryReceipt(e.ctx, e.infoOf(m), key); err != nil {
		return "", err
	}
	select {
	case v := <-w:
		n, err := whatsmeow.DecryptMediaRetryNotification(v, key)
		if err != nil {
			return "", err
		}
		if n.GetResult() != waMmsRetry.MediaRetryNotification_SUCCESS || n.GetDirectPath() == "" {
			return "", errLost
		}
		return n.GetDirectPath(), nil
	case <-time.After(40 * time.Second):
		return "", word("The phone does not answer. Open WhatsApp on it and try again")
	case <-e.ctx.Done():
		return "", e.ctx.Err()
	}
}

// run starts ffmpeg or ffprobe, politely.
func (e *Engine) run(prog string, args ...string) ([]byte, error) {
	ctx, stop := context.WithTimeout(e.ctx, 20*time.Minute)
	defer stop()
	if prog == "ffmpeg" && e.tool != "" {
		prog = e.tool
	}
	c := exec.CommandContext(ctx, prog, args...)
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	var out, bad bytes.Buffer
	c.Stdout, c.Stderr = &out, &bad
	if err := c.Start(); err != nil {
		return nil, word("This file cannot be prepared here: ffmpeg is missing")
	}
	syscall.Setpriority(syscall.PRIO_PROCESS, c.Process.Pid, 10)
	if err := c.Wait(); err != nil {
		l := strings.Split(strings.TrimSpace(bad.String()), "\n")
		fmt.Fprintln(os.Stderr, prog+":", l[len(l)-1])
		return nil, word("This file cannot be read")
	}
	return out.Bytes(), nil
}

type probe struct {
	Secs        float64
	W, H, Turn  int
	Film, Sound string // the codecs
	Format      string
}

// what ffmpeg says of a file when it is given nothing to do
var saysLong = regexp.MustCompile(`Duration: (\d+):(\d+):(\d+(?:\.\d+)?)`)
var saysFrom = regexp.MustCompile(`(?m)^Input #0, (\S+), from`)
var saysFilm = regexp.MustCompile(`(?m)^\s*Stream #0:\d+.*?: Video: (\w+)[^\n]*?, (yuv\w+|gray\w*|rgb\w*|gbr\w*|pal8|bgr\w*|nv\w+|p0\w+)[^\n]*?, (\d{2,5})x(\d{2,5})([^\n]*)`)
var saysSound = regexp.MustCompile(`(?m)^\s*Stream #0:\d+.*?: Audio: (\w+)`)
var saysTurn = regexp.MustCompile(`rotation of (-?\d+(?:\.\d+)?) degrees`)

// said reads that: where ffprobe is not (phones), ffmpeg alone has to do.
func said(s string) (p probe) {
	if m := saysLong.FindStringSubmatch(s); m != nil {
		h, _ := strconv.ParseFloat(m[1], 64)
		n, _ := strconv.ParseFloat(m[2], 64)
		x, _ := strconv.ParseFloat(m[3], 64)
		p.Secs = h*3600 + n*60 + x
	}
	if m := saysFrom.FindStringSubmatch(s); m != nil {
		p.Format = m[1]
	}
	for _, m := range saysFilm.FindAllStringSubmatch(s, -1) {
		if strings.Contains(m[5], "attached pic") {
			continue
		}
		p.Film = m[1]
		p.W, _ = strconv.Atoi(m[3])
		p.H, _ = strconv.Atoi(m[4])
		if m[2] != "yuv420p" && m[2] != "yuvj420p" {
			p.Film += "/" + m[2]
		}
		if t := saysTurn.FindStringSubmatch(s); t != nil {
			f, _ := strconv.ParseFloat(t[1], 64)
			p.Turn = int(math.Abs(f)) % 360
		}
		break
	}
	if m := saysSound.FindStringSubmatch(s); m != nil {
		p.Sound = m[1]
	}
	if p.Turn == 90 || p.Turn == 270 {
		p.W, p.H = p.H, p.W
	}
	return p
}

func (e *Engine) probe(path string) (probe, error) {
	var p probe
	if e.tool != "" {
		ctx, stop := context.WithTimeout(e.ctx, time.Minute)
		defer stop()
		b, _ := exec.CommandContext(ctx, e.tool, "-hide_banner", "-i", path).CombinedOutput() // (it always complains that nothing is asked for)
		if p = said(string(b)); p.Format == "" {
			return p, word("This file cannot be read")
		}
		return p, nil
	}
	b, err := e.run("ffprobe", "-v", "error", "-of", "json", "-show_format", "-show_streams", path)
	if err != nil {
		return p, err
	}
	var r struct {
		Format struct {
			Name string `json:"format_name"`
			Secs string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			Type  string `json:"codec_type"`
			Codec string `json:"codec_name"`
			W     int    `json:"width"`
			H     int    `json:"height"`
			Pix   string `json:"pix_fmt"`
			Side  []struct {
				Turn float64 `json:"rotation"`
			} `json:"side_data_list"`
			Disp struct {
				Cover int `json:"attached_pic"`
			} `json:"disposition"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return p, err
	}
	p.Secs, _ = strconv.ParseFloat(r.Format.Secs, 64)
	p.Format = r.Format.Name
	for _, s := range r.Streams {
		if s.Type == "video" && s.Disp.Cover == 0 && p.Film == "" {
			p.Film, p.W, p.H = s.Codec, s.W, s.H
			if s.Pix != "yuv420p" && s.Pix != "yuvj420p" {
				p.Film += "/" + s.Pix
			}
			for _, d := range s.Side {
				p.Turn = int(math.Abs(d.Turn)) % 360
			}
		}
		if s.Type == "audio" && p.Sound == "" {
			p.Sound = s.Codec
		}
	}
	if p.Turn == 90 || p.Turn == 270 {
		p.W, p.H = p.H, p.W
	}
	return p, nil
}

// open1 reads a picture and turns it the right way up.
func (e *Engine) open1(path string) (image.Image, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, word("This file cannot be read")
	}
	if c, _, err := image.DecodeConfig(bytes.NewReader(b)); err == nil && c.Width*c.Height > 200e6 {
		return nil, word("This picture is too large")
	}
	img, _, err := image.Decode(bytes.NewReader(b))
	if err != nil { // HEIC, AVIF and others
		t := e.at("work", fmt.Sprintf("open-%d.png", time.Now().UnixNano()))
		defer os.Remove(t)
		if _, err := e.run("ffmpeg", "-v", "error", "-y", "-i", path, "-frames:v", "1", t); err != nil {
			return nil, word("This picture cannot be read")
		}
		if b, err = os.ReadFile(t); err != nil {
			return nil, err
		}
		img, _, err = image.Decode(bytes.NewReader(b))
		return img, err
	}
	return upright(img, turnOf(b)), nil
}

// turnOf reads from a photo how the camera was held (1 to 8, as in Exif).
func turnOf(b []byte) int {
	if len(b) < 4 || b[0] != 0xff || b[1] != 0xd8 {
		return 1
	}
	for i := 2; i+4 <= len(b) && b[i] == 0xff; {
		n := int(b[i+2])<<8 | int(b[i+3])
		if b[i+1] == 0xda || n < 2 || i+2+n > len(b) {
			return 1
		}
		if s := b[i+4 : i+2+n]; b[i+1] == 0xe1 && len(s) > 14 && string(s[:6]) == "Exif\x00\x00" {
			t := s[6:]
			u16 := func(o int) int {
				if o < 0 || o+2 > len(t) {
					return 0
				}
				if t[0] == 'I' {
					return int(t[o]) | int(t[o+1])<<8
				}
				return int(t[o])<<8 | int(t[o+1])
			}
			u32 := func(o int) int {
				if t[0] == 'I' {
					return u16(o) | u16(o+2)<<16
				}
				return u16(o)<<16 | u16(o+2)
			}
			d := u32(4)
			for k := 0; k < u16(d); k++ {
				if o := d + 2 + 12*k; u16(o) == 0x112 {
					if v := u16(o + 8); v >= 1 && v <= 8 {
						return v
					}
				}
			}
			return 1
		}
		i += 2 + n
	}
	return 1
}

func upright(img image.Image, how int) image.Image {
	if how < 2 {
		return img
	}
	r := img.Bounds()
	w, h := r.Dx(), r.Dy()
	src := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.Draw(src, src.Bounds(), img, r.Min, draw.Src)
	W, H := w, h
	if how > 4 {
		W, H = h, w
	}
	o := image.NewNRGBA(image.Rect(0, 0, W, H))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var a, b int
			switch how {
			case 2:
				a, b = w-1-x, y
			case 3:
				a, b = w-1-x, h-1-y
			case 4:
				a, b = x, h-1-y
			case 5:
				a, b = y, x
			case 6:
				a, b = h-1-y, x
			case 7:
				a, b = h-1-y, w-1-x
			case 8:
				a, b = y, w-1-x
			}
			copy(o.Pix[o.PixOffset(a, b):][:4], src.Pix[src.PixOffset(x, y):][:4])
		}
	}
	return o
}

// fit makes a picture no longer than n on its long side, on white where it is clear.
func fit(img image.Image, n int) *image.RGBA {
	r := img.Bounds()
	w, h := r.Dx(), r.Dy()
	if m := max(w, h); m > n {
		w, h = max(1, w*n/m), max(1, h*n/m)
	}
	o := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(o, o.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.CatmullRom.Scale(o, o.Bounds(), img, r, draw.Over, nil)
	return o
}

// square cuts out the middle.
func square(img image.Image, n int) image.Image {
	r := img.Bounds()
	s := min(r.Dx(), r.Dy())
	x, y := r.Min.X+(r.Dx()-s)/2, r.Min.Y+(r.Dy()-s)/2
	o := image.NewRGBA(image.Rect(0, 0, min(n, s), min(n, s)))
	draw.Draw(o, o.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.CatmullRom.Scale(o, o.Bounds(), img, image.Rect(x, y, x+s, y+s), draw.Over, nil)
	return o
}

func jpegOf(img image.Image, q int) ([]byte, error) {
	var b bytes.Buffer
	err := jpeg.Encode(&b, img, &jpeg.Options{Quality: q})
	return b.Bytes(), err
}

func sum(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, word("This file cannot be read")
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n, err
}

// adopt moves a finished file to where the files of messages are.
func (e *Engine) adopt(tmp, ext string) (path, hash string, size int64, err error) {
	if hash, size, err = sum(tmp); err != nil {
		return
	}
	path = e.at("media", hash+ext)
	return path, hash, size, os.Rename(tmp, path)
}

func copyFile(from, to string) error {
	i, err := os.Open(from)
	if err != nil {
		return word("This file cannot be read")
	}
	defer i.Close()
	o, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = io.Copy(o, i); err != nil {
		o.Close()
		return err
	}
	return o.Close()
}

// pack makes a message out of a file. as: auto (what it is), file (just as it is), gif, sticker, voice.
func (e *Engine) pack(chat, path, as, text string, hd bool) (*Msg, error) {
	s, err := os.Stat(path)
	if err != nil || !s.Mode().IsRegular() {
		return nil, word("This file cannot be read")
	}
	if s.Size() == 0 {
		return nil, word("This file is empty")
	}
	if s.Size() > 2<<30 {
		return nil, word("Files can have 2 GB at most")
	}
	tmp := func(x string) string { return e.at("work", fmt.Sprintf("send-%d%s", time.Now().UnixNano(), x)) }
	kind := mimeOf(path)
	if as == "" || as == "auto" {
		switch {
		case strings.HasPrefix(kind, "image/") && kind != "image/svg+xml":
			as = "photo"
			if kind == "image/gif" {
				as = "gif"
			}
		case strings.HasPrefix(kind, "video/"):
			as = "film"
		case strings.HasPrefix(kind, "audio/"):
			as = "sound"
		default:
			as = "file"
		}
	}
	m := e.draft1(chat, as, strings.TrimSpace(text))
	d := &Media{Mime: kind}
	m.Data.Media = d
	switch as {
	case "photo":
		img, err := e.open1(path)
		if err != nil {
			return nil, err
		}
		n := 1600
		if hd || e.db.setting("hd", "false") == "true" {
			n = 4096
		}
		o := fit(img, n)
		b, err := jpegOf(o, 87)
		if err != nil {
			return nil, err
		}
		t := tmp(".jpg")
		if err := os.WriteFile(t, b, 0o600); err != nil {
			return nil, err
		}
		d.Mime, d.W, d.H = "image/jpeg", o.Bounds().Dx(), o.Bounds().Dy()
		if d.Path, d.Hash, d.Size, err = e.adopt(t, ".jpg"); err != nil {
			return nil, err
		}
		if b, err := jpegOf(fit(o, 100), 60); err == nil {
			d.Thumb = e.thumb(b)
		}
	case "sticker":
		t := tmp(".webp")
		if kind == "image/webp" {
			if err := copyFile(path, t); err != nil {
				return nil, err
			}
			b, _ := os.ReadFile(path)
			d.Moves = bytes.Contains(b[:min(len(b), 64)], []byte("ANIM"))
		} else if _, err := e.run("ffmpeg", "-v", "error", "-y", "-i", path, "-vf", "scale=512:512:force_original_aspect_ratio=decrease,format=rgba,pad=512:512:(ow-iw)/2:(oh-ih)/2:color=0x00000000", "-frames:v", "1", "-c:v", "libwebp", "-quality", "85", t); err != nil {
			return nil, err
		}
		m.Text = ""
		d.Mime, d.W, d.H = "image/webp", 512, 512
		if d.Path, d.Hash, d.Size, err = e.adopt(t, ".webp"); err != nil {
			return nil, err
		}
	case "film", "gif", "note":
		d.Round = as == "note"
		if d.Round {
			m.Text = ""
		}
		if err := e.film(d, path, tmp(".mp4"), as == "gif"); err != nil {
			return nil, err
		}
		m.Kind = "film"
	case "voice":
		t := tmp(".ogg")
		if _, err := e.run("ffmpeg", "-v", "error", "-y", "-i", path, "-vn", "-ac", "1", "-ar", "48000", "-c:a", "libopus", "-b:a", "32k", "-application", "voip", "-map_metadata", "-1", t); err != nil {
			return nil, err
		}
		p, err := e.probe(t)
		if err != nil {
			return nil, err
		}
		raw, err := e.run("ffmpeg", "-v", "error", "-i", t, "-f", "s16le", "-ac", "1", "-ar", "8000", "-")
		if err != nil {
			return nil, err
		}
		m.Text = ""
		d.Mime, d.Secs, d.Wave = "audio/ogg; codecs=opus", p.Secs, peaks(raw, 64)
		if d.Path, d.Hash, d.Size, err = e.adopt(t, ".ogg"); err != nil {
			return nil, err
		}
	default:
		d.Name = filepath.Base(path)
		x := strings.ToLower(filepath.Ext(path))
		t := tmp(x)
		if err := copyFile(path, t); err != nil {
			return nil, err
		}
		if as == "sound" {
			if p, err := e.probe(t); err == nil {
				d.Secs = p.Secs
			}
		} else {
			m.Kind = "file"
			if strings.HasPrefix(kind, "image/") {
				if img, err := e.open1(path); err == nil {
					if b, err := jpegOf(fit(img, 160), 60); err == nil {
						d.Thumb = e.thumb(b)
					}
				}
			}
		}
		if d.Path, d.Hash, d.Size, err = e.adopt(t, x); err != nil {
			return nil, err
		}
	}
	return m, nil
}

func (e *Engine) film(d *Media, path, t string, gif bool) error {
	p, err := e.probe(path)
	if err != nil {
		return err
	}
	if p.Film == "" {
		return word("There is no picture in this film")
	}
	a := []string{"-v", "error", "-y", "-i", path, "-map", "0:v:0", "-map_metadata", "-1", "-movflags", "+faststart"}
	if !gif {
		a = append(a, "-map", "0:a:0?")
	}
	if d.Round {
		// (a square from the middle, a minute at most)
		a = append(a, "-t", "60", "-vf", "crop='min(iw,ih)':'min(iw,ih)',scale=480:480,format=yuv420p", "-c:v", "libx264", "-preset", "veryfast", "-crf", "24", "-c:a", "aac", "-b:a", "96k", "-ac", "1")
	} else if p.Film == "h264" && (p.Sound == "" || p.Sound == "aac") && strings.Contains(p.Format, "mp4") && max(p.W, p.H) <= 1920 && !gif {
		a = append(a, "-c", "copy")
	} else {
		a = append(a, "-vf", "scale='if(gt(iw,ih),min(1280,iw),-2)':'if(gt(iw,ih),-2,min(1280,ih))',scale=trunc(iw/2)*2:trunc(ih/2)*2,format=yuv420p", "-c:v", "libx264", "-preset", "veryfast", "-crf", "24", "-c:a", "aac", "-b:a", "128k", "-ac", "2")
	}
	if gif {
		a = append(a, "-an")
	}
	if _, err := e.run("ffmpeg", append(a, t)...); err != nil {
		return err
	}
	if p, err = e.probe(t); err != nil {
		return err
	}
	d.Mime, d.W, d.H, d.Secs, d.Gif = "video/mp4", p.W, p.H, p.Secs, gif
	j := t + ".jpg"
	defer os.Remove(j)
	if _, err := e.run("ffmpeg", "-v", "error", "-y", "-ss", fmt.Sprintf("%.2f", math.Min(p.Secs/4, 1)), "-i", t, "-frames:v", "1", j); err == nil {
		if img, err := e.open1(j); err == nil {
			if b, err := jpegOf(fit(img, 480), 70); err == nil {
				d.Thumb = e.thumb(b)
			}
		}
	}
	d.Path, d.Hash, d.Size, err = e.adopt(t, ".mp4")
	return err
}

// peaks draws a sound with n strokes from 0 to 1.
func peaks(raw []byte, n int) []float64 {
	o := make([]float64, n)
	k := len(raw) / 2
	if k == 0 {
		return o
	}
	top := 0.0
	for i := range o {
		a, b := k*i/n, k*(i+1)/n
		s := 0.0
		for j := a; j < b; j++ {
			v := float64(int16(uint16(raw[2*j])|uint16(raw[2*j+1])<<8)) / 32768
			s += v * v
		}
		if b > a {
			o[i] = math.Sqrt(s / float64(b-a))
		}
		top = math.Max(top, o[i])
	}
	if top > 0 {
		for i := range o {
			o[i] = math.Round(o[i]/top*100) / 100
		}
	}
	return o
}

// small is a thumbnail that is small enough to go along with a message.
func (e *Engine) small(path string) []byte {
	if path == "" {
		return nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	if len(b) < 9000 {
		return b
	}
	img, err := e.open1(path)
	if err != nil {
		return nil
	}
	b, _ = jpegOf(fit(img, 100), 60)
	return b
}

// composeFile uploads the file of a message and says where it is.
func (e *Engine) composeFile(c *whatsmeow.Client, m *Msg, ctx *waE2E.ContextInfo) (*waE2E.Message, string, error) {
	d := m.Data.Media
	if d == nil || !there(d.Path) {
		return nil, "", word("This file is not here")
	}
	b, err := os.ReadFile(d.Path)
	if err != nil {
		return nil, "", err
	}
	kind := map[string]whatsmeow.MediaType{"photo": whatsmeow.MediaImage, "sticker": whatsmeow.MediaImage, "film": whatsmeow.MediaVideo, "sound": whatsmeow.MediaAudio, "voice": whatsmeow.MediaAudio, "file": whatsmeow.MediaDocument}[m.Kind]
	var u whatsmeow.UploadResponse
	if kindOf(m.Chat) == "channel" {
		u, err = c.UploadNewsletter(e.ctx, b, kind)
	} else {
		u, err = c.Upload(e.ctx, b, kind)
	}
	if err != nil {
		return nil, "", err
	}
	x := &waE2E.Message{}
	at, thumb := proto.Int64(now()), e.small(d.Thumb)
	var text *string
	if m.Text != "" {
		text = proto.String(m.Text)
	}
	n := proto.Uint64(u.FileLength)
	switch m.Kind {
	case "photo":
		x.ImageMessage = &waE2E.ImageMessage{URL: &u.URL, DirectPath: &u.DirectPath, MediaKey: u.MediaKey, FileEncSHA256: u.FileEncSHA256, FileSHA256: u.FileSHA256, FileLength: n, MediaKeyTimestamp: at,
			Mimetype: &d.Mime, Width: proto.Uint32(uint32(d.W)), Height: proto.Uint32(uint32(d.H)), JPEGThumbnail: thumb, Caption: text, ContextInfo: ctx}
	case "sticker":
		x.StickerMessage = &waE2E.StickerMessage{URL: &u.URL, DirectPath: &u.DirectPath, MediaKey: u.MediaKey, FileEncSHA256: u.FileEncSHA256, FileSHA256: u.FileSHA256, FileLength: n, MediaKeyTimestamp: at,
			Mimetype: &d.Mime, Width: proto.Uint32(uint32(d.W)), Height: proto.Uint32(uint32(d.H)), IsAnimated: &d.Moves, ContextInfo: ctx}
	case "film":
		x.VideoMessage = &waE2E.VideoMessage{URL: &u.URL, DirectPath: &u.DirectPath, MediaKey: u.MediaKey, FileEncSHA256: u.FileEncSHA256, FileSHA256: u.FileSHA256, FileLength: n, MediaKeyTimestamp: at, StreamingSidecar: u.StreamingSidecar,
			Mimetype: &d.Mime, Width: proto.Uint32(uint32(d.W)), Height: proto.Uint32(uint32(d.H)), Seconds: proto.Uint32(uint32(math.Round(d.Secs))), GifPlayback: &d.Gif, JPEGThumbnail: thumb, Caption: text, ContextInfo: ctx}
	case "voice", "sound":
		w := make([]byte, len(d.Wave))
		for i, v := range d.Wave {
			w[i] = byte(v * 100)
		}
		x.AudioMessage = &waE2E.AudioMessage{URL: &u.URL, DirectPath: &u.DirectPath, MediaKey: u.MediaKey, FileEncSHA256: u.FileEncSHA256, FileSHA256: u.FileSHA256, FileLength: n, MediaKeyTimestamp: at, StreamingSidecar: u.StreamingSidecar,
			Mimetype: &d.Mime, Seconds: proto.Uint32(uint32(math.Round(d.Secs))), PTT: proto.Bool(m.Kind == "voice"), Waveform: w, ContextInfo: ctx}
	case "file":
		x.DocumentMessage = &waE2E.DocumentMessage{URL: &u.URL, DirectPath: &u.DirectPath, MediaKey: u.MediaKey, FileEncSHA256: u.FileEncSHA256, FileSHA256: u.FileSHA256, FileLength: n, MediaKeyTimestamp: at,
			Mimetype: &d.Mime, FileName: &d.Name, Title: &d.Name, JPEGThumbnail: thumb, Caption: text, ContextInfo: ctx}
	}
	if d.Round && x.VideoMessage != nil {
		x.PtvMessage, x.VideoMessage = x.VideoMessage, nil
	}
	if d.Once {
		if x.ImageMessage != nil {
			x.ImageMessage.ViewOnce = proto.Bool(true)
		} else if x.VideoMessage != nil {
			x.VideoMessage.ViewOnce = proto.Bool(true)
		}
		x = &waE2E.Message{ViewOnceMessageV2: &waE2E.FutureProofMessage{Message: x}}
	}
	return x, u.Handle, nil
}

// far lets through only addresses on the open internet: a page's preview must not
// knock at doors in the house.
var far = &http.Client{Timeout: 12 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 8 * time.Second, MaxIdleConns: 4, IdleConnTimeout: 30 * time.Second,
	DialContext: (&net.Dialer{Timeout: 8 * time.Second, Control: func(_, addr string, _ syscall.RawConn) error {
		h, _, err := net.SplitHostPort(addr)
		if err != nil {
			return err
		}
		ip := net.ParseIP(h)
		if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
			return errors.New("not on the internet")
		}
		return nil
	}}).DialContext}}

func get(ctx context.Context, u string, most int64) ([]byte, error) {
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	q.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) LinkPreview/1.0")
	q.Header.Set("Accept-Language", "en;q=0.8, *;q=0.5")
	r, err := far.Do(q)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("the server says %d", r.StatusCode)
	}
	return io.ReadAll(io.LimitReader(r.Body, most))
}

var metaTag = regexp.MustCompile(`(?is)<meta\s[^>]*>`)
var attr = regexp.MustCompile(`(?is)([a-z:-]+)\s*=\s*("[^"]*"|'[^']*'|[^\s>"']+)`)
var titleTag = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// metas reads what a page says of itself.
func metas(page string) (title, text, pic string) {
	m := map[string]string{}
	for _, t := range metaTag.FindAllString(page, 400) {
		k, v := "", ""
		for _, a := range attr.FindAllStringSubmatch(t, -1) {
			x := strings.TrimSpace(html.UnescapeString(strings.Trim(a[2], `"'`)))
			switch strings.ToLower(a[1]) {
			case "property", "name", "itemprop":
				k = strings.ToLower(x)
			case "content":
				v = x
			}
		}
		if k != "" && v != "" && m[k] == "" {
			m[k] = v
		}
	}
	first := func(l ...string) string {
		for _, k := range l {
			if m[k] != "" {
				return strings.Join(strings.Fields(m[k]), " ")
			}
		}
		return ""
	}
	title = first("og:title", "twitter:title", "title")
	if t := titleTag.FindStringSubmatch(page); title == "" && t != nil {
		title = strings.Join(strings.Fields(html.UnescapeString(t[1])), " ")
	}
	return cut(title, 200), cut(first("og:description", "twitter:description", "description"), 300), first("og:image:secure_url", "og:image", "og:image:url", "twitter:image", "image")
}

func (e *Engine) pageOf(u string) (*Link, error) {
	b, err := get(e.ctx, u, 1<<20)
	if err != nil {
		return nil, err
	}
	l := &Link{URL: u}
	var pic string
	if strings.HasPrefix(http.DetectContentType(b), "image/") {
		p, _ := url.Parse(u)
		l.Title, pic = filepath.Base(p.Path), u
	} else {
		l.Title, l.Text, pic = metas(string(b))
	}
	if l.Title == "" && l.Text == "" {
		return nil, nil
	}
	if pic != "" {
		if a, err := url.Parse(u); err == nil {
			if r, err := a.Parse(pic); err == nil && (r.Scheme == "http" || r.Scheme == "https") {
				if b, err := get(e.ctx, r.String(), 6<<20); err == nil {
					if c, _, err := image.DecodeConfig(bytes.NewReader(b)); err == nil && c.Width*c.Height < 40e6 {
						if img, _, err := image.Decode(bytes.NewReader(b)); err == nil {
							if j, err := jpegOf(fit(img, 300), 72); err == nil {
								l.Thumb = e.thumb(j)
							}
						}
					}
				}
			}
		}
	}
	return l, nil
}

func dirSize(d string) (n int64) {
	filepath.WalkDir(d, func(_ string, x os.DirEntry, err error) error {
		if err == nil && x.Type().IsRegular() {
			if i, err := x.Info(); err == nil {
				n += i.Size()
			}
		}
		return nil
	})
	return
}

func init() {
	add(map[string]Act{
		// fetch {chat, id}: the file of a message
		"fetch": func(e *Engine, a Args) (any, error) { return e.fetch(a.s("chat"), a.s("id")) },
		// stickers: those that came by lately, those one likes first
		"stickers": func(e *Engine, a Args) (any, error) {
			o := []M{}
			r, err := e.db.x.Query("SELECT hash, path, liked FROM stickers WHERE path != '' ORDER BY liked DESC, time DESC LIMIT 200")
			if err != nil {
				return nil, err
			}
			defer r.Close()
			for r.Next() {
				var h, p string
				var l bool
				if r.Scan(&h, &p, &l) == nil && there(p) {
					o = append(o, M{"hash": h, "path": p, "liked": l})
				}
			}
			return o, nil
		},
		"sticker": func(e *Engine, a Args) (any, error) {
			var p string
			var raw []byte
			if e.db.x.QueryRow("SELECT path, raw FROM stickers WHERE hash = ?", a.s("hash")).Scan(&p, &raw) != nil {
				return nil, word("It was not found")
			}
			m := e.draft1(a.s("chat"), "sticker", "")
			if raw != nil {
				x := &waE2E.Message{}
				if proto.Unmarshal(raw, x) == nil {
					_, _, d := e.content(x)
					if d.Media != nil {
						m.Data.Media = d.Media
						m.Raw, _ = proto.Marshal(strip(x))
					}
				}
			}
			if m.Data.Media == nil {
				m.Data.Media = &Media{Mime: "image/webp", Hash: a.s("hash"), W: 512, H: 512}
			}
			m.Data.Media.Path = p
			e.answer(m, a)
			return e.post(m), nil
		},
		"likesticker": func(e *Engine, a Args) (any, error) {
			return nil, e.db.set("UPDATE stickers SET liked = ? WHERE hash = ?", a.b("on"), a.s("hash"))
		},
		// room: what the files take; tidy {days, chat}: away with old ones, which can be fetched again
		"room": func(e *Engine, a Args) (any, error) {
			by := map[string]int64{}
			for _, m := range e.db.msgs("WHERE data LIKE '%\"path\":%'") {
				if d := m.Data.Media; d != nil && there(d.Path) {
					by[m.Chat] += d.Size
				}
			}
			l := []M{}
			for id, n := range by {
				l = append(l, M{"id": id, "name": e.name(id), "pic": e.face(id), "tint": tint(id), "size": n})
			}
			sortBy(l, "size")
			if len(l) > 30 {
				l = l[:30]
			}
			return M{"media": dirSize(e.at("media")), "all": dirSize(e.dir), "chats": l}, nil
		},
		"tidy": func(e *Engine, a Args) (any, error) {
			q, v := "WHERE data LIKE '%\"path\":%' AND time < ?", []any{now() - a.n("days")*86400}
			if c := a.s("chat"); c != "" {
				q, v = q+" AND chat = ?", append(v, c)
			}
			n := 0
			for _, m := range e.db.msgs(q, v...) {
				if d := m.Data.Media; d != nil && d.Path != "" && m.Kind != "sticker" && m.Raw != nil {
					e.drop(d.Path)
					d.Path = ""
					e.db.data(m)
					n++
				}
			}
			e.tell("cleared", M{"files": true})
			return n, nil
		},
	})
}

func pngOf(img image.Image) []byte {
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}
