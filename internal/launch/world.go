package launch

import (
	"fmt"
	"runtime"

	"github.com/Russianranger/multieq_x86/internal/eqclient"
	"github.com/Russianranger/multieq_x86/internal/eqemu"
	"github.com/Russianranger/multieq_x86/internal/pack"
)

// World is a game world MultiEQ can run: its server and the EverQuest client
// it is made for. Each has its own folder, database, backups and settings.
type World struct {
	ID     string // its folder under worlds\, "triptych"
	Name   string // "Triptych"
	About  string // a few words for the world switch
	Server *eqemu.Server
	Client *eqclient.Kind
}

var (
	// Triptych is Triptych Triumvirate (TRASC Custom on Android).
	Triptych = &World{ID: pack.Triptych, Name: "Triptych", About: "TRASC Custom", Server: eqemu.Triptych, Client: eqclient.RoF2}
	// TAKP is The Al'Kabor Project's server, Planes of Power era.
	TAKP = &World{ID: pack.TAKP, Name: "TAKP", About: "The Al'Kabor Project, Planes of Power era", Server: eqemu.TAKP, Client: eqclient.TAKP}
	// Worlds lists them all; the first is the one a new install starts with.
	Worlds = []*World{Triptych, TAKP}
)

// FindWorld returns the world with an ID.
func FindWorld(id string) (*World, error) {
	for _, w := range Worlds {
		if w.ID == id {
			return w, nil
		}
	}
	return nil, fmt.Errorf("there is no world named %q", id)
}

// PackTag starts the tag of every release that holds a server pack of this
// world for this system. It is empty when none are made for it.
func (w *World) PackTag() string { return packTag(w, runtime.GOOS) }

func packTag(w *World, system string) string {
	switch {
	case system == "linux":
		return "linux-" + w.ID + "-"
	case w == Triptych:
		return PackTagPrefix
	}
	return ""
}

// world is the world this launcher runs.
func (l *Launcher) world() *World {
	if l.World == nil {
		return Triptych
	}
	return l.World
}

// fits refuses a server pack that is for another world or system.
func (l *Launcher) fits(m *pack.Manifest) error {
	w := l.world()
	if m.World != w.ID {
		return fmt.Errorf("%s is a server pack for the %s world, not for %s", m.Version, m.World, w.Name)
	}
	system := runtime.GOOS
	if l.PackSystem != "" {
		system = l.PackSystem
	}
	if m.Platform != system {
		return fmt.Errorf("%s is a server pack for %s; this is %s", m.Version, m.Platform, system)
	}
	return nil
}
