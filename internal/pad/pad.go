//go:build linux

// Package pad reads game controllers, so that the launcher can be used with
// one in Steam's Game Mode.
//
// The launcher's page does not do this itself: browsers often do not see the
// controller that Steam puts in place of the real one. The program that Steam
// started reads it from the kernel instead, as games do.
package pad

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Event is a button that went down or up, or a new position of the right
// stick, which scrolls.
type Event struct {
	// Button is "a", "b", "x", "y", "lb", "rb", "lt", "rt", "view", "menu",
	// "up", "down", "left" or "right"; the left stick and the directional pad
	// both give the last four. Empty for a move of the right stick.
	Button string  `json:"button,omitempty"`
	Down   bool    `json:"down,omitempty"`
	Scroll float64 `json:"scroll,omitempty"` // -1 (up) to 1 (down)
}

// Reader reads every controller there is, and those that are plugged in later.
type Reader struct {
	List string // the kernel's list of input devices
	Dir  string // where the devices are
	// Every is how often to look for new ones.
	Every time.Duration
	// Note hears which controllers are used, and which cannot be; each once.
	Note func(string)
}

// System is a Reader for this computer's controllers.
func System() *Reader {
	return &Reader{List: "/proc/bus/input/devices", Dir: "/dev/input", Every: time.Second}
}

// Codes of the kernel (linux/input-event-codes.h). Buttons are named by their
// place: south is A on an Xbox controller and the cross on a PlayStation one.
const (
	evKey, evAbs = 0x01, 0x03

	btnSouth  = 0x130
	absX      = 0x00
	absY      = 0x01
	absZ      = 0x02
	absRX     = 0x03
	absRY     = 0x04
	absRZ     = 0x05
	absGas    = 0x09
	absBrake  = 0x0a
	absHat0X  = 0x10
	absHat0Y  = 0x11
	absCount  = 0x40
	steamVend = 0x28de
	steamPad  = 0x11ff // the controller Steam shows to games
)

var buttons = map[uint16]string{
	0x130: "a", 0x131: "b", 0x133: "x", 0x134: "y",
	0x136: "lb", 0x137: "rb", 0x138: "lt", 0x139: "rt", 0x13a: "view", 0x13b: "menu",
	0x220: "up", 0x221: "down", 0x222: "left", 0x223: "right",
}

// device is an entry of the kernel's list.
type device struct {
	name            string
	vendor, product uint64
	node            string // "event5"
	keys, axes      bits
}

// bits is a capability map as the kernel prints it: words of 64 bits, the
// highest first.
type bits []uint64

func (b bits) has(n int) bool {
	i := len(b) - 1 - n/64
	return i >= 0 && b[i]&(1<<(n%64)) != 0
}

func parseBits(s string) bits {
	var out bits
	for _, w := range strings.Fields(s) {
		v, err := strconv.ParseUint(w, 16, 64)
		if err != nil {
			return nil
		}
		out = append(out, v)
	}
	return out
}

func parseList(text string) []device {
	var out []device
	for _, block := range strings.Split(text, "\n\n") {
		var d device
		for _, line := range strings.Split(block, "\n") {
			kind, rest, ok := strings.Cut(line, ": ")
			if !ok {
				continue
			}
			key, value, _ := strings.Cut(rest, "=")
			switch {
			case kind == "I":
				for _, f := range strings.Fields(rest) {
					k, v, _ := strings.Cut(f, "=")
					n, _ := strconv.ParseUint(v, 16, 32)
					switch k {
					case "Vendor":
						d.vendor = n
					case "Product":
						d.product = n
					}
				}
			case kind == "N":
				d.name = strings.Trim(value, `"`)
			case kind == "H":
				for _, h := range strings.Fields(value) {
					if strings.HasPrefix(h, "event") {
						d.node = h
					}
				}
			case kind == "B" && key == "KEY":
				d.keys = parseBits(value)
			case kind == "B" && key == "ABS":
				d.axes = parseBits(value)
			}
		}
		if d.node != "" && d.keys.has(btnSouth) {
			out = append(out, d)
		}
	}
	return out
}

// choose picks the controllers to read. Where Steam shows one of its own, the
// real one behind it is left alone: each press would count twice.
func choose(all []device) []device {
	var steam []device
	for _, d := range all {
		if d.vendor == steamVend && d.product == steamPad {
			steam = append(steam, d)
		}
	}
	if len(steam) > 0 {
		return steam
	}
	return all
}

// Run reports what the player does with the controllers until ctx ends. press
// is called from one goroutine at a time.
func (r *Reader) Run(ctx context.Context, press func(Event)) {
	out := make(chan Event, 64)
	var wait sync.WaitGroup
	open := map[string]*os.File{}
	told := map[string]bool{}
	ended := make(chan string, 16)
	scan := func() {
		text, err := os.ReadFile(r.List)
		if err != nil {
			return
		}
		want := map[string]device{}
		for _, d := range choose(parseList(string(text))) {
			want[d.node] = d
		}
		for node, f := range open {
			if _, ok := want[node]; !ok {
				f.Close() // its reader ends and says so
			}
		}
		for node, d := range want {
			if open[node] != nil {
				continue
			}
			f, err := os.OpenFile(filepath.Join(r.Dir, node), os.O_RDONLY|syscall.O_NONBLOCK, 0)
			what := fmt.Sprintf("Using the controller %q (%04x:%04x).", d.name, d.vendor, d.product)
			if err != nil {
				what = fmt.Sprintf("The controller %q (%04x:%04x) cannot be read: %v.", d.name, d.vendor, d.product, err)
			}
			if !told[what] && r.Note != nil {
				told[what] = true
				r.Note(what)
			}
			if err != nil {
				continue
			}
			open[node] = f
			wait.Add(1)
			go func() {
				defer wait.Done()
				read(ctx, f, d, out)
				select {
				case ended <- node:
				case <-ctx.Done():
				}
			}()
		}
	}
	scan()
	if len(told) == 0 && r.Note != nil {
		r.Note("No controller was found. One that is connected later is used, too.")
	}
	tick := time.NewTicker(r.Every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			for _, f := range open {
				f.Close()
			}
			wait.Wait()
			return
		case ev := <-out:
			press(ev)
		case node := <-ended:
			open[node].Close()
			delete(open, node)
		case <-tick.C:
			scan()
		}
	}
}

// span is the range of an axis.
type span struct{ min, max int32 }

// place turns a value of the axis into 0 to 1.
func (s span) place(v int32) float64 {
	if s.max <= s.min {
		return 0
	}
	return min(1, max(0, float64(int64(v)-int64(s.min))/float64(int64(s.max)-int64(s.min))))
}

// stick is the same from -1 to 1.
func (s span) stick(v int32) float64 { return 2*s.place(v) - 1 }

// axisSpan asks the kernel for the range of an axis.
func axisSpan(f *os.File, axis int) (span, bool) {
	var info [6]int32 // value, minimum, maximum, fuzz, flat, resolution
	ok := false
	if c, err := f.SyscallConn(); err == nil {
		c.Control(func(fd uintptr) {
			// EVIOCGABS(axis)
			req := uintptr(2<<30 | unsafe.Sizeof(info)<<16 | 'E'<<8 | uintptr(0x40+axis))
			_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, req, uintptr(unsafe.Pointer(&info)))
			ok = errno == 0
		})
	}
	return span{info[1], info[2]}, ok
}

// usual are the ranges of an Xbox controller, for when the kernel does not say.
func usual(axis int) span {
	switch axis {
	case absZ, absRZ, absGas, absBrake:
		return span{0, 255}
	case absHat0X, absHat0Y:
		return span{-1, 1}
	}
	return span{-32768, 32767}
}

// read passes on what happens on one controller until it is gone.
func read(ctx context.Context, f *os.File, d device, out chan<- Event) {
	p := &state{axes: map[uint16]span{}, held: map[string]map[string]bool{}, d: d}
	for a := 0; a < absCount; a++ {
		if !d.axes.has(a) {
			continue
		}
		s, ok := axisSpan(f, a)
		if !ok {
			s = usual(a)
		}
		p.axes[uint16(a)] = s
	}
	send := func(list []Event) bool {
		for _, ev := range list {
			select {
			case out <- ev:
			case <-ctx.Done():
				return false
			}
		}
		return true
	}
	defer func() { send(p.release()) }()
	// struct input_event: a time of two 64-bit words, type, code and value.
	const size = 24
	buf := make([]byte, size*64)
	for have := 0; ; {
		n, err := f.Read(buf[have:])
		if err != nil || n == 0 {
			return // unplugged, or no longer wanted
		}
		have += n
		used := 0
		for ; used+size <= have; used += size {
			e := buf[used:]
			kind, code, value := binary.LittleEndian.Uint16(e[16:]), binary.LittleEndian.Uint16(e[18:]), int32(binary.LittleEndian.Uint32(e[20:]))
			if !send(p.take(kind, code, value)) {
				return
			}
		}
		have = copy(buf, buf[used:have])
	}
}

// state is what one controller's buttons and sticks are at.
type state struct {
	d    device
	axes map[uint16]span
	// held says for each button what holds it down: the pad and the stick may
	// both point up.
	held   map[string]map[string]bool
	x, y   float64 // of the left stick
	scroll float64
}

func (p *state) set(button, by string, down bool) []Event {
	was := len(p.held[button]) > 0
	if down {
		if p.held[button] == nil {
			p.held[button] = map[string]bool{}
		}
		p.held[button][by] = true
	} else {
		delete(p.held[button], by)
	}
	if is := len(p.held[button]) > 0; is != was {
		return []Event{{Button: button, Down: is}}
	}
	return nil
}

// release lets go of everything.
func (p *state) release() []Event {
	var out []Event
	for b, by := range p.held {
		if len(by) > 0 {
			out = append(out, Event{Button: b})
		}
	}
	if p.scroll != 0 {
		out = append(out, Event{})
	}
	return out
}

func (p *state) take(kind, code uint16, value int32) []Event {
	switch kind {
	case evKey:
		if b, ok := buttons[code]; ok && value != 2 { // 2 is a repeat
			return p.set(b, "button", value != 0)
		}
	case evAbs:
		s, ok := p.axes[code]
		if !ok {
			return nil
		}
		// Older controllers have the right stick where others have triggers.
		_, second := p.axes[absRX]
		switch code {
		case absHat0X:
			return append(p.set("left", "pad", value < 0), p.set("right", "pad", value > 0)...)
		case absHat0Y:
			return append(p.set("up", "pad", value < 0), p.set("down", "pad", value > 0)...)
		case absX:
			p.x = s.stick(value)
			return p.lean()
		case absY:
			p.y = s.stick(value)
			return p.lean()
		case absBrake:
			return p.trigger("lt", s.place(value))
		case absGas:
			return p.trigger("rt", s.place(value))
		case absZ:
			if second {
				return p.trigger("lt", s.place(value))
			}
		case absRZ:
			if second {
				return p.trigger("rt", s.place(value))
			}
			return p.turn(s.stick(value))
		case absRY:
			return p.turn(s.stick(value))
		}
	}
	return nil
}

func (p *state) trigger(b string, v float64) []Event {
	if held := p.held[b]["trigger"]; held && v < 0.3 || !held && v > 0.55 {
		return p.set(b, "trigger", !held)
	}
	return nil
}

// lean turns the left stick into a direction: the one it points to most. It
// has to come back some way before it counts as let go.
func (p *state) lean() []Event {
	const on, off = 0.6, 0.4
	want := map[string]float64{"left": -p.x, "right": p.x, "up": -p.y, "down": p.y}
	if math.Abs(p.x) > math.Abs(p.y) {
		want["up"], want["down"] = 0, 0
	} else {
		want["left"], want["right"] = 0, 0
	}
	var out []Event
	// What it left is let go before the next is pressed.
	for _, b := range []string{"up", "down", "left", "right"} {
		if p.held[b]["stick"] && want[b] < off {
			out = append(out, p.set(b, "stick", false)...)
		}
	}
	for _, b := range []string{"up", "down", "left", "right"} {
		if !p.held[b]["stick"] && want[b] > on {
			out = append(out, p.set(b, "stick", true)...)
		}
	}
	return out
}

// turn takes the right stick's height, in steps: each goes to the page.
func (p *state) turn(v float64) []Event {
	if math.Abs(v) < 0.25 {
		v = 0
	}
	v = math.Round(v*8) / 8
	if v == p.scroll {
		return nil
	}
	p.scroll = v
	return []Event{{Scroll: v}}
}
