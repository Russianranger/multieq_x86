package launch

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Russianranger/multieq_x86/internal/eqemu"
	"github.com/Russianranger/multieq_x86/internal/procs"
)

// ZoneStatus is world's count of the zone servers connected to it, as its
// console's "zonestatus" command reports it.
type ZoneStatus struct {
	Online    int `json:"online"`    // zone servers connected to world
	Static    int `json:"static"`    // static zones
	Booted    int `json:"booted"`    // dynamic zone servers with a zone loaded
	Available int `json:"available"` // dynamic zone servers waiting for a zone
}

// Ready reports whether a player can get into the world: at least one zone
// server is connected and done booting.
func (z ZoneStatus) Ready() bool { return z.Static+z.Booted+z.Available > 0 }

// zoneSummary matches the end of world's answer to "zonestatus" (world
// zonelist.cpp, ZSList::SendZoneStatus). TAKP's leaves out the first count:
//
//	3 servers listed. 3 servers online.
//	0 zones are static zones, 1 zones are booted zones, 2 zones available.
var zoneSummary = regexp.MustCompile(`(\d+) servers online\.\s*(\d+) zones are static zones, (\d+) zones are booted zones, (\d+) zones available`)

// errUnknownReply means world answered in a way MultiEQ does not know.
var errUnknownReply = errors.New("world's console gave an answer MultiEQ does not know")

func parseZoneStatus(out string) (ZoneStatus, error) {
	m := zoneSummary.FindStringSubmatch(out)
	if m == nil {
		last := strings.TrimSpace(out)
		if i := strings.LastIndexAny(last, "\r\n"); i >= 0 {
			last = strings.TrimSpace(last[i+1:])
		}
		return ZoneStatus{}, fmt.Errorf("%w (%q)", errUnknownReply, last)
	}
	n := func(i int) int { v, _ := strconv.Atoi(m[i]); return v }
	return ZoneStatus{Online: n(1), Static: n(2), Booted: n(3), Available: n(4)}, nil
}

// QueryZones asks world's console on 127.0.0.1 for its zone servers.
func QueryZones(port int) (ZoneStatus, error) {
	out, err := consoleQuery(port, "zonestatus", func(s string) bool { return zoneSummary.MatchString(s) })
	if err != nil {
		return ZoneStatus{}, err
	}
	return parseZoneStatus(out)
}

// consoleQuery sends one command to world's console and reads the answer
// until done says it is complete, or the console goes quiet.
func consoleQuery(port int, command string, done func(string) bool) (string, error) {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 3*time.Second)
	if err != nil {
		return "", err
	}
	defer c.Close()
	// Local connections are greeted as admin, then get a prompt ("> ").
	readUntil(c, 2*time.Second, func(s string) bool { return strings.Contains(s, "> ") })
	c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte(command + "\r\n")); err != nil {
		return "", err
	}
	return readUntil(c, 5*time.Second, done), nil
}

func readUntil(c net.Conn, wait time.Duration, done func(string) bool) string {
	deadline := time.Now().Add(wait)
	c.SetReadDeadline(deadline)
	var acc strings.Builder
	buf := make([]byte, 4096)
	for {
		n, err := c.Read(buf)
		acc.Write(buf[:n])
		if done(acc.String()) || err != nil {
			return acc.String()
		}
	}
}

// waitForZones waits after the zone launcher started until world has a zone
// server a player can enter. Before that, a player who logs in waits at the
// server select or gets "zone unavailable", so the server is not ready yet.
//
// If world's console cannot be reached or answers in an unknown way, zone
// programs running from the server folder count instead.
func (l *Launcher) waitForZones(ctx context.Context) error {
	wait := l.ZoneWait
	if wait == 0 {
		wait = 3 * time.Minute
	}
	l.status("Waiting for the zones to come up")
	l.progress(0, 0)
	deadline := time.Now().Add(wait)
	var lastErr error
	failures := 0 // console answers that could not be used, in a row
	for {
		if p := l.service(eqemu.Exe("world")); p == nil || p.Exited() {
			return errors.New("world stopped while the zones were starting (details in logs\\console-world.log)")
		}
		if p := l.service(eqemu.Exe("eqlaunch")); p == nil || p.Exited() {
			return errors.New("the zone launcher (eqlaunch) stopped while the zones were starting (details in logs\\console-eqlaunch.log)")
		}
		z, err := QueryZones(eqemu.TelnetPort)
		switch {
		case err == nil && z.Ready():
			l.setZones(z, nil)
			l.logf("World has %s ready.", plural(z.Static+z.Booted+z.Available, "zone server"))
			return nil
		case err == nil:
			failures, lastErr = 0, nil
		default:
			failures++
			lastErr = err
		}
		if failures >= 5 {
			if n := l.zonePrograms(); n > 0 {
				l.logf("Could not read world's zone list (%v); %s running.", lastErr, plural(n, "zone program"))
				return nil
			}
		}
		if time.Now().After(deadline) {
			why := "world reports no zone servers"
			if lastErr != nil {
				why = lastErr.Error()
			}
			return fmt.Errorf("no zones came up within %s: %s (details in logs\\console-eqlaunch.log and logs\\console-world.log)", wait, why)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// service returns the running server program named name.
func (l *Launcher) service(name string) *procs.Proc {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, p := range l.services {
		if strings.EqualFold(p.Name, name) {
			return p
		}
	}
	return nil
}

// zonePrograms counts zone.exe processes started from the server folder.
func (l *Launcher) zonePrograms() int {
	n := 0
	if zones, err := procs.List([]string{eqemu.Exe("zone")}); err == nil {
		for _, z := range zones {
			if within(z.Path, l.Paths.Server()) {
				n++
			}
		}
	}
	return n
}

// zoneHealth is the last zone count world reported while the server ran.
type zoneHealth struct {
	status ZoneStatus
	known  bool // world answered
	empty  int  // answers in a row with no zone server
	at     time.Time
}

func (l *Launcher) setZones(z ZoneStatus, err error) {
	l.mu.Lock()
	h := &l.zones
	if err != nil {
		h.known = false
	} else {
		h.status, h.known, h.at = z, true, time.Now()
		if z.Online == 0 {
			h.empty++
		} else {
			h.empty = 0
		}
	}
	l.mu.Unlock()
}

// watchZones asks world for its zone servers every interval while the
// server runs, so the window can say when none are left (they keep
// crashing, or eqlaunch lost world).
func (l *Launcher) watchZones(world *procs.Proc) {
	every := l.ZoneCheckEvery
	if every == 0 {
		every = 20 * time.Second
	}
	for {
		select {
		case <-world.Done():
			return
		case <-time.After(every):
		}
		if l.ServerState() != Running {
			if l.ServerState() == Stopped {
				return
			}
			continue
		}
		before := l.zoneProblem()
		z, err := QueryZones(eqemu.TelnetPort)
		l.setZones(z, err)
		if after := l.zoneProblem(); after != before {
			if after != "" {
				l.logf("%s", after)
			}
			l.changed()
		}
	}
}

// zoneProblem describes zones that are gone while the server runs.
func (l *Launcher) zoneProblem() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.zones.known && l.zones.empty >= 2 {
		return "No zone servers are connected to world, so nobody can enter the game. Restart the server; details are in logs\\console-eqlaunch.log."
	}
	return ""
}

// serviceProblem describes server programs that stopped on their own while
// the server runs. critical is set when the game cannot work without them.
func serviceProblem(list []ProcessView) (problem string, critical bool) {
	var core, minor []string
	for _, p := range list {
		if p.Running {
			continue
		}
		switch strings.ToLower(p.Name) {
		case eqemu.Exe("ucs"), eqemu.Exe("queryserv"):
			minor = append(minor, p.Name)
		default:
			core = append(core, p.Name)
		}
	}
	switch {
	case len(core) > 0:
		return strings.Join(append(core, minor...), ", ") + " stopped unexpectedly, so the server does not work. Restart it; details are on the Logs page.", true
	case len(minor) > 0:
		return strings.Join(minor, ", ") + " stopped unexpectedly: chat channels and mail may not work until the server restarts.", false
	}
	return "", false
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// exitText explains a Windows exit code from the game.
func exitText(code int) string {
	switch uint32(code) {
	case 0xC0000135:
		return "a file it needs (a DLL) is missing"
	case 0xC000007B:
		return "one of its DLLs does not fit (often a wrong dinput8.dll)"
	case 0xC0000005:
		return "it crashed"
	}
	return fmt.Sprintf("exit code %d", code)
}
