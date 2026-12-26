//go:build linux

package pad

import (
	"context"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// What the kernel says about a Deck in Game Mode with an Xbox controller
// plugged in, shortened: the controller Steam shows to games, the real one, a
// keyboard.
const (
	steamEntry = `I: Bus=0003 Vendor=28de Product=11ff Version=0001
N: Name="Microsoft X-Box 360 pad 0"
P: Phys=
S: Sysfs=/devices/virtual/input/input25
U: Uniq=
H: Handlers=event12 js0 
B: PROP=0
B: EV=20000b
B: KEY=7cdb000000000000 0 0 0 0
B: ABS=3003f
B: FF=107030000 0

`
	xboxEntry = `I: Bus=0003 Vendor=045e Product=028e Version=0114
N: Name="Microsoft X-Box 360 pad"
P: Phys=usb-0000:04:00.3-1/input0
S: Sysfs=/devices/pci0000:00/0000:00:08.1/0000:04:00.3/usb1/1-1/1-1:1.0/input/input24
U: Uniq=
H: Handlers=event7 js1 
B: PROP=0
B: EV=20000b
B: KEY=7cdb000000000000 0 0 0 0
B: ABS=3003f

`
	keyboardEntry = `I: Bus=0011 Vendor=0001 Product=0001 Version=ab83
N: Name="AT Translated Set 2 keyboard"
H: Handlers=sysrq kbd event0 leds 
B: EV=120013
B: KEY=402000000 3803078f800d001 feffffdfffefffff fffffffffffffffe

`
)

func TestChoosesTheControllerSteamShows(t *testing.T) {
	names := func(list []device) string {
		var out []string
		for _, d := range list {
			out = append(out, d.node)
		}
		return strings.Join(out, " ")
	}
	for text, want := range map[string]string{
		keyboardEntry + xboxEntry + steamEntry: "event12",
		keyboardEntry + xboxEntry:              "event7",
		keyboardEntry:                          "",
		"":                                     "",
	} {
		if got := names(choose(parseList(text))); got != want {
			t.Errorf("chose %q, want %q", got, want)
		}
	}
	d := parseList(steamEntry)[0]
	if d.vendor != 0x28de || !d.axes.has(absRY) || !d.axes.has(absHat0Y) || d.axes.has(absGas) || !d.keys.has(0x13b) || d.keys.has(0x220) {
		t.Errorf("read as %+v", d)
	}
}

// controllers is a computer whose controllers are pipes.
type controllers struct {
	t   *testing.T
	r   *Reader
	mu  sync.Mutex
	got []string
}

func newControllers(t *testing.T, list string) *controllers {
	dir := t.TempDir()
	c := &controllers{t: t, r: &Reader{List: filepath.Join(dir, "devices"), Dir: dir, Every: 20 * time.Millisecond}}
	c.list(list)
	return c
}

func (c *controllers) list(text string) {
	c.t.Helper()
	if err := os.WriteFile(c.r.List+".new", []byte(text), 0o644); err != nil {
		c.t.Fatal(err)
	}
	os.Rename(c.r.List+".new", c.r.List)
}

func (c *controllers) plug(node string) *os.File {
	c.t.Helper()
	p := filepath.Join(c.r.Dir, node)
	if err := syscall.Mkfifo(p, 0o600); err != nil {
		c.t.Fatal(err)
	}
	f, err := os.OpenFile(p, os.O_RDWR, 0)
	if err != nil {
		c.t.Fatal(err)
	}
	c.t.Cleanup(func() { f.Close() })
	return f
}

func (c *controllers) press(ev Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case ev.Button == "":
		c.got = append(c.got, fmt.Sprintf("scroll %g", ev.Scroll))
	case ev.Down:
		c.got = append(c.got, "+"+ev.Button)
	default:
		c.got = append(c.got, "-"+ev.Button)
	}
}

func (c *controllers) want(want string) {
	c.t.Helper()
	got := ""
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		c.mu.Lock()
		got = strings.Join(c.got, " ")
		c.mu.Unlock()
		if got == want {
			c.mu.Lock()
			c.got = nil
			c.mu.Unlock()
			return
		}
	}
	c.t.Fatalf("got  %s\nwant %s", got, want)
}

func send(f *os.File, events ...[3]int32) {
	var b []byte
	for _, e := range append(events, [3]int32{0, 0, 0}) {
		b = append(b, make([]byte, 16)...)
		b = binary.LittleEndian.AppendUint16(b, uint16(e[0]))
		b = binary.LittleEndian.AppendUint16(b, uint16(e[1]))
		b = binary.LittleEndian.AppendUint32(b, uint32(e[2]))
	}
	f.Write(b)
}

func TestReadsAController(t *testing.T) {
	c := newControllers(t, keyboardEntry+steamEntry)
	f := c.plug("event12")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() { c.r.Run(ctx, c.press); close(done) }()

	send(f, [3]int32{evKey, 0x130, 1})
	send(f, [3]int32{evKey, 0x130, 0})
	c.want("+a -a")
	send(f, [3]int32{evAbs, absHat0Y, 1}, [3]int32{evAbs, absHat0Y, 0}, [3]int32{evAbs, absHat0X, -1}, [3]int32{evAbs, absHat0X, 0})
	c.want("+down -down +left -left")

	// The stick counts once it is well over, and as the direction it points to
	// most. Trembling at the edge does not press again.
	send(f, [3]int32{evAbs, absY, 15000}, [3]int32{evAbs, absY, 22000}, [3]int32{evAbs, absY, 17000}, [3]int32{evAbs, absY, 21000}, [3]int32{evAbs, absY, 9000})
	c.want("+down -down")
	send(f, [3]int32{evAbs, absX, 30000}, [3]int32{evAbs, absY, 32767}, [3]int32{evAbs, absX, 0}, [3]int32{evAbs, absY, 0})
	c.want("+right -right +down -down")
	// The stick and the pad together are one press.
	send(f, [3]int32{evAbs, absY, -32768}, [3]int32{evAbs, absHat0Y, -1}, [3]int32{evAbs, absY, 0}, [3]int32{evAbs, absHat0Y, 0})
	c.want("+up -up")

	send(f, [3]int32{evAbs, absZ, 100}, [3]int32{evAbs, absZ, 255}, [3]int32{evAbs, absZ, 120}, [3]int32{evAbs, absZ, 0}, [3]int32{evAbs, absRZ, 255}, [3]int32{evAbs, absRZ, 0})
	c.want("+lt -lt +rt -rt")
	send(f, [3]int32{evAbs, absRY, 3000}, [3]int32{evAbs, absRY, 32767}, [3]int32{evAbs, absRY, 32000}, [3]int32{evAbs, absRY, -32768}, [3]int32{evAbs, absRY, 0})
	c.want("scroll 1 scroll -1 scroll 0")

	// What is held when the controller goes is let go.
	send(f, [3]int32{evKey, 0x131, 1})
	c.want("+b")
	c.list(keyboardEntry)
	c.want("-b")

	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("the reader did not end")
	}
}

// Steam's own controller takes over from the real one, which is not read any
// more: every press would count twice.
func TestSteamTakesOver(t *testing.T) {
	c := newControllers(t, xboxEntry)
	real, steam := c.plug("event7"), c.plug("event12")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go c.r.Run(ctx, c.press)
	send(real, [3]int32{evKey, 0x130, 1})
	c.want("+a")
	c.list(xboxEntry + steamEntry)
	c.want("-a")
	send(steam, [3]int32{evKey, 0x131, 1}, [3]int32{evKey, 0x131, 0})
	c.want("+b -b")
	send(real, [3]int32{evKey, 0x130, 0}, [3]int32{evKey, 0x130, 1})
	time.Sleep(100 * time.Millisecond)
	c.want("")
}

func TestSaysWhichControllers(t *testing.T) {
	c := newControllers(t, steamEntry+strings.Replace(steamEntry, "event12", "event13", 1)) // there is no event12
	c.plug("event13")
	var mu sync.Mutex
	var notes []string
	c.r.Note = func(text string) { mu.Lock(); notes = append(notes, text); mu.Unlock() }
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	c.r.Run(ctx, c.press)
	mu.Lock()
	defer mu.Unlock()
	slices.Sort(notes)
	if len(notes) != 2 || !strings.HasPrefix(notes[0], `The controller "Microsoft X-Box 360 pad 0" (28de:11ff) cannot be read: `) || notes[1] != `Using the controller "Microsoft X-Box 360 pad 0" (28de:11ff).` {
		t.Errorf("said %q", notes)
	}
}

// Older controllers report the right stick on other axes and have no analog
// triggers.
func TestOlderController(t *testing.T) {
	c := newControllers(t, `I: Bus=0003 Vendor=0079 Product=0011 Version=0110
N: Name="USB Gamepad"
H: Handlers=event3 js0 
B: EV=1b
B: KEY=fff000000000000 0 0 0 0
B: ABS=27

`)
	f := c.plug("event3")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go c.r.Run(ctx, c.press)
	send(f, [3]int32{evAbs, absRZ, 255}, [3]int32{evAbs, absRZ, 128}, [3]int32{evKey, 0x138, 1}, [3]int32{evKey, 0x138, 0})
	c.want("scroll 1 scroll 0 +lt -lt")
}
