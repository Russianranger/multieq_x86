// Package launchtest builds a fake server pack whose programs are one small Go
// program, so the launcher's whole pipeline can run in tests on Linux.
package launchtest

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/eqemu"
	"github.com/Russianranger/multieq_x86/internal/pack"
)

// here is this package's folder.
func here() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Dir(file)
}

// RecUI records what the launcher reports.
type RecUI struct {
	mu     sync.Mutex
	status []string
	logs   []string
	Pick   string
}

// Status records a status line.
func (u *RecUI) Status(s string) { u.mu.Lock(); u.status = append(u.status, s); u.mu.Unlock() }

// Progress is ignored.
func (u *RecUI) Progress(int64, int64) {}

// Log records a log line.
func (u *RecUI) Log(s string) { u.mu.Lock(); u.logs = append(u.logs, s); u.mu.Unlock() }

// PickClientFolder answers with Pick.
func (u *RecUI) PickClientFolder([]string) string { return u.Pick }

// Joined returns every status and log line.
func (u *RecUI) Joined() string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return strings.Join(u.status, "\n") + "\n" + strings.Join(u.logs, "\n")
}

// BuildFake compiles the stand-in for every program the launcher runs.
func BuildFake(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake programs are named like Linux programs")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go toolchain not available")
	}
	out := filepath.Join(t.TempDir(), "fakebin")
	cmd := exec.Command("go", "build", "-o", out, filepath.Join(here(), "..", "testdata", "fakebin"))
	cmd.Dir = here()
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building fakebin: %v\n%s", err, b)
	}
	return out
}

// ZipEntry is one file in a zip.
type ZipEntry struct {
	Name string
	Body []byte
	Exec bool
}

// WriteZip writes a zip file.
func WriteZip(t *testing.T, path string, entries []ZipEntry, comment ...string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	if len(comment) > 0 {
		zw.SetComment(comment[0]) // makes the zip's bytes differ, not its files
	}
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.Name, Method: zip.Deflate}
		mode := os.FileMode(0o644)
		if e.Exec {
			mode = 0o755
		}
		h.SetMode(mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		w.Write(e.Body)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
}

// MakePack writes a complete fake server pack into a folder.
func MakePack(t *testing.T, fake string, version string, createdAt ...string) string {
	t.Helper()
	LockPorts(t)
	bin, err := os.ReadFile(fake)
	if err != nil {
		t.Fatal(err)
	}
	exe := func(name string) ZipEntry { return ZipEntry{Name: name, Body: bin, Exec: true} }
	read := func(p string) []byte {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	zips := map[string][]ZipEntry{
		pack.CompMariaDB: {exe("bin/mariadbd"), exe("bin/mariadb"), exe("bin/mariadb-admin"), exe("bin/mariadb-dump"),
			exe("bin/mariadb-install-db"), exe("bin/mariadb-upgrade"), {Name: "COPYING", Body: []byte("GPL")}},
		pack.CompPerl: {{Name: "perl/bin/perl.exe", Body: []byte("perl")}, {Name: "c/bin/libgcc.dll", Body: []byte("dll")}},
		pack.CompServer: {exe(eqemu.Exe("world")), exe(eqemu.Exe("loginserver")), exe(eqemu.Exe("ucs")), exe(eqemu.Exe("queryserv")), exe(eqemu.Exe("eqlaunch")),
			exe(eqemu.Exe("shared_memory")), exe(eqemu.Exe("export_client_files")),
			{Name: "eqemu_config.json.example", Body: read(filepath.Join(here(), "..", "..", "eqemu", "testdata", "eqemu_config.json.example"))},
			{Name: "login.json.example", Body: read(filepath.Join(here(), "..", "..", "eqemu", "testdata", "login.json.example"))},
			{Name: "patch_RoF2.conf", Body: []byte("OP_x=0x1")},
			{Name: "VERSION.txt", Body: []byte(version)}}, // the server programs change with every pack
		pack.CompMaps:   {{Name: "maps/base/qeynos.map", Body: []byte("map")}},
		pack.CompQuests: {{Name: "quests/global/global_player.pl", Body: []byte("sub EVENT_SAY {}")}},
		pack.CompClient: {{Name: "dinput8.dll", Body: []byte("dll")}, {Name: "uifiles/default/NMS_Wnd.xml", Body: []byte("<x/>")}},
		pack.CompDatabase: {{Name: "release-peq.sql",
			Body: read(filepath.Join(here(), "..", "..", "mariadb", "testdata", "release-peq-head.sql"))}},
		pack.CompAddonSource: AddonSource(version),
	}
	m := &pack.Manifest{Name: "Triptych", Version: version, Server: pack.Defaults(pack.Triptych)}
	if len(createdAt) > 0 {
		m.CreatedAt = createdAt[0]
	}
	return writePack(t, m, zips)
}

// writePack writes the components and the manifest of a fake pack for this
// system into a folder.
func writePack(t *testing.T, m *pack.Manifest, zips map[string][]ZipEntry) string {
	t.Helper()
	dir := t.TempDir()
	m.Schema, m.Channel, m.Platform = pack.SchemaVersion, "test", runtime.GOOS
	if m.CreatedAt == "" {
		m.CreatedAt = "2026-12-11T00:00:00Z"
	}
	for _, id := range []string{pack.CompServer, pack.CompMaps, pack.CompQuests, pack.CompClient, pack.CompPerl, pack.CompMariaDB, pack.CompDatabase, pack.CompAddonSource} {
		if zips[id] == nil {
			continue
		}
		file := id + "-" + m.Version + ".zip"
		p := filepath.Join(dir, file)
		WriteZip(t, p, zips[id], "pack "+m.Version) // every pack's zips differ, like real ones
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		content, err := pack.ContentHash(p)
		if err != nil {
			t.Fatal(err)
		}
		m.Components = append(m.Components, pack.Component{ID: id, File: file, Version: m.Version, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data)),
			ContentSHA256: content, Optional: id == pack.CompAddonSource})
	}
	data, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, pack.ManifestFile), data, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// MakeTAKPPack writes a complete fake server pack of the TAKP world. updates
// are its database updates: the name, and the query that says a world has it.
func MakeTAKPPack(t *testing.T, fake, version string, updates ...[2]string) string {
	t.Helper()
	LockPorts(t)
	bin, err := os.ReadFile(fake)
	if err != nil {
		t.Fatal(err)
	}
	read := func(name string) []byte {
		b, err := os.ReadFile(filepath.Join(here(), "..", "..", "..", "packaging", "takp", name))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	exe := func(name string) ZipEntry { return ZipEntry{Name: name, Body: bin, Exec: true} }
	server := []ZipEntry{exe(eqemu.Exe("world")), exe(eqemu.Exe("loginserver")), exe(eqemu.Exe("ucs")), exe(eqemu.Exe("queryserv")), exe(eqemu.Exe("eqlaunch")),
		exe(eqemu.Exe("shared_memory")), exe(eqemu.Exe("export_client_files")),
		{Name: "eqemu_config.json.example", Body: read("eqemu_config.json.example")},
		{Name: "login.json.example", Body: read("login.json.example")},
		{Name: "patch_Mac.conf", Body: []byte("OP_x=0x1")}, {Name: "VERSION.txt", Body: []byte(version)}}
	list := []map[string]string{}
	for _, u := range updates {
		body := "-- update " + u[0] + "\nALTER TABLE x ADD y int;\n"
		if strings.HasPrefix(u[0], "broken") {
			body += "-- BROKEN\n"
		}
		server = append(server, ZipEntry{Name: "updates/" + u[0] + ".sql", Body: []byte(body)})
		list = append(list, map[string]string{"name": u[0], "file": u[0] + ".sql", "appliedIf": u[1]})
	}
	index, _ := json.Marshal(list)
	server = append(server, ZipEntry{Name: "updates/updates.json", Body: index})
	return writePack(t, &pack.Manifest{Name: "TAKP", World: pack.TAKP, Version: version, Server: pack.Defaults(pack.TAKP)}, map[string][]ZipEntry{
		pack.CompMariaDB: {exe("bin/mariadbd"), exe("bin/mariadb"), exe("bin/mariadb-admin"), exe("bin/mariadb-dump"),
			exe("scripts/mariadb-install-db"), exe("bin/mariadb-upgrade")},
		pack.CompServer:   server,
		pack.CompMaps:     {{Name: "maps/qeynos.map", Body: []byte("map")}},
		pack.CompQuests:   {{Name: "quests/global/global_player.lua", Body: []byte("function event_say() end")}},
		pack.CompClient:   {{Name: "d3d8.dll", Body: []byte("d3d8")}, {Name: "eqgame.dll", Body: []byte("eqgame")}, {Name: "eqw.dll", Body: []byte("eqw")}},
		pack.CompDatabase: {{Name: "takp.sql", Body: []byte("-- a world\nCREATE DATABASE `takp`;\nUSE `takp`;\n")}},
	})
}

// AddonSource is a small client add-on source tree: a Release|Win32 DLL
// project with a C++ and a C file, and three switches.
func AddonSource(version string) []ZipEntry {
	return []ZipEntry{
		{Name: "eqgame_dll/eqgame_dll.vcxproj", Body: []byte(`<Project xmlns="http://schemas.microsoft.com/developer/msbuild/2003">
  <PropertyGroup Condition="'$(Configuration)|$(Platform)'=='Release|Win32'" Label="Configuration"><ConfigurationType>DynamicLibrary</ConfigurationType><CharacterSet>MultiByte</CharacterSet></PropertyGroup>
  <PropertyGroup Condition="'$(Configuration)|$(Platform)'=='Release|Win32'"><TargetName>dinput8</TargetName></PropertyGroup>
  <ItemDefinitionGroup Condition="'$(Configuration)|$(Platform)'=='Release|Win32'">
    <ClCompile><Optimization>Disabled</Optimization><RuntimeLibrary>MultiThreaded</RuntimeLibrary><ExceptionHandling /><CompileAs>CompileAsCpp</CompileAs></ClCompile>
    <Link><ModuleDefinitionFile>dinput8.def</ModuleDefinitionFile></Link>
  </ItemDefinitionGroup>
  <ItemGroup><ClCompile Include="eqgame.cpp" /><ClCompile Include="nms_vorbis.c"><CompileAs>CompileAsC</CompileAs></ClCompile></ItemGroup>
</Project>`)},
		{Name: "eqgame_dll/_options.h", Body: []byte("// isFovEnabled if set to true will enable the /fov and /camera commands\r\nbool isFovEnabled = true;\r\n\r\n" +
			"// isMapWindowDisabled if set to true disables the map\r\nbool isMapWindowDisabled = false;\r\n\r\n// ***** NPC *******\r\n" +
			"// areRetroRacesEnabled remaps races (" + version + ")\r\nbool areRetroRacesEnabled = true;\r\n")},
		{Name: "eqgame_dll/eqgame.cpp", Body: []byte("#include \"_options.h\"\r\n")},
		{Name: "eqgame_dll/nms_vorbis.c", Body: []byte("int vorbis;\r\n")},
		{Name: "eqgame_dll/dinput8.def", Body: []byte("LIBRARY dinput8\r\nEXPORTS\r\nDirectInput8Create @1\r\n")},
		{Name: "Detours/inc/detours.h", Body: []byte("// detours\r\n")},
	}
}

// FakeToolchain puts the stand-in program where the portable compiler goes,
// as cl.exe and link.exe.
func FakeToolchain(t *testing.T, fake, dir string) {
	t.Helper()
	bin, err := os.ReadFile(fake)
	if err != nil {
		t.Fatal(err)
	}
	tools := filepath.Join(dir, "VC", "Tools", "MSVC", "14.44.35207", "bin", "Hostx86", "x86")
	if err := os.MkdirAll(tools, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"cl.exe", "link.exe"} {
		if err := os.WriteFile(filepath.Join(tools, name), bin, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.MkdirAll(filepath.Join(dir, "Windows Kits", "10", "Include", "10.0.26100.0", "um"), 0o755)
	if err := os.WriteFile(filepath.Join(dir, "toolchain.json"), []byte(`{"msvc":"14.44.35207","sdk":"10.0.26100.0","license":"https://example.test/license"}`), 0o644); err != nil {
		t.Fatal(err)
	}
}

// FreePort finds a free TCP port.
func FreePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// The stand-in server listens on the real server's fixed ports, so two test
// processes (go test runs packages side by side) must not run one at the same
// time. A listening socket on lockAddr is the lock between processes; within
// a process, tests share it until the last one using it ends.
const lockAddr = "127.0.0.1:47391"

var portLock struct {
	sync.Mutex
	l     net.Listener
	users int
}

// LockPorts holds the server ports for this test, waiting while another test
// process uses them.
func LockPorts(t *testing.T) {
	t.Helper()
	portLock.Lock()
	defer portLock.Unlock()
	if portLock.users == 0 {
		deadline := time.Now().Add(9 * time.Minute)
		for {
			l, err := net.Listen("tcp", lockAddr)
			if err == nil {
				portLock.l = l
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("another test process kept the server ports: %v", err)
			}
			time.Sleep(200 * time.Millisecond)
		}
	}
	portLock.users++
	t.Cleanup(func() {
		portLock.Lock()
		defer portLock.Unlock()
		if portLock.users--; portLock.users == 0 {
			portLock.l.Close()
			portLock.l = nil
		}
	})
}
