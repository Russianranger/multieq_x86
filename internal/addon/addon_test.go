package addon

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Russianranger/multieq_x86/internal/addon/addontest"
	"github.com/Russianranger/multieq_x86/internal/msvc"
)

func TestOptionsFromTheRealHeader(t *testing.T) {
	src, err := os.ReadFile("testdata/_options.h")
	if err != nil {
		t.Fatal(err)
	}
	opts := ParseOptions(src)
	if len(opts) < 25 {
		t.Fatalf("found %d switches", len(opts))
	}
	byName := map[string]Option{}
	for _, o := range opts {
		byName[o.Name] = o
	}
	fov := byName["isFovEnabled"]
	if !fov.Default || fov.Category != "General" || !strings.HasPrefix(fov.Description, "If set to true will enable the /fov and /camera commands") {
		t.Fatalf("isFovEnabled = %+v", fov)
	}
	if o := byName["isMapWindowDisabled"]; o.Default || o.Description == "" {
		t.Fatalf("isMapWindowDisabled = %+v", o)
	}
	if o := byName["areCustomShieldsEnabled"]; o.Category != "Item" {
		t.Fatalf("areCustomShieldsEnabled category = %q", o.Category)
	}
	if o := byName["areRetroRacesEnabled"]; o.Category != "NPC" || !o.Default {
		t.Fatalf("areRetroRacesEnabled = %+v", o)
	}
	if _, ok := byName["isBardCastBardHookEnabled"]; ok {
		t.Fatal("a switch only mentioned in a comment was listed")
	}

	out, changed, unknown := ApplyOptions(src, map[string]bool{"isFovEnabled": false, "isMapWindowDisabled": false, "noSuchSwitch": true})
	if !slices.Equal(changed, []string{"isFovEnabled"}) || !slices.Equal(unknown, []string{"noSuchSwitch"}) {
		t.Fatalf("changed %v unknown %v", changed, unknown)
	}
	again := ParseOptions(out)
	for _, o := range again {
		if o.Name == "isFovEnabled" && o.Default {
			t.Fatal("the switch was not turned off")
		}
	}
	if len(again) != len(opts) || len(out) != len(src)+1 {
		t.Fatalf("the header changed beyond the switch: %d -> %d bytes", len(src), len(out))
	}
}

func TestProjectRecipe(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "eqgame_dll", "eqgame_dll.vcxproj")
	os.MkdirAll(filepath.Dir(proj), 0o755)
	data, _ := os.ReadFile("testdata/eqgame_dll.vcxproj")
	os.WriteFile(proj, data, 0o644)
	p, err := LoadProject(proj)
	if err != nil {
		t.Fatal(err)
	}
	if p.Target != "dinput8" || len(p.Sources) < 50 {
		t.Fatalf("target %s, %d sources", p.Target, len(p.Sources))
	}
	var c []string
	for _, s := range p.Sources {
		if s.C {
			c = append(c, s.Path)
		}
	}
	if !slices.Equal(c, []string{"nms_vorbis.c"}) {
		t.Fatalf("C sources: %v", c)
	}
	compile := strings.Join(p.Compile, " ")
	for _, want := range []string{"/Od", "/MT", "/Zp1", "/GS-", "/Gy-", "/Oi", "/GF", "/Oy-", "/W3", "/GR", "/DNDEBUG", "/DDINPUT8_EXPORTS",
		"/DWINDOWS_IGNORE_PACKING_MISMATCH", "/D_MBCS", "/D_WINDLL", "/I" + filepath.Join(dir, "detours", "inc")} {
		if !slices.Contains(p.Compile, want) {
			t.Errorf("compile flags lack %s: %s", want, compile)
		}
	}
	for _, unwanted := range []string{"/D_DEBUG", "/MDd", "/RTC1", "/EHsc"} {
		if slices.Contains(p.Compile, unwanted) {
			t.Errorf("compile flags have the Debug or default %s", unwanted)
		}
	}
	link := strings.Join(p.Link, " ")
	for _, want := range []string{"/DLL", "/MACHINE:X86", "/SUBSYSTEM:WINDOWS", "/OPT:NOREF", "/OPT:NOICF",
		"/DEF:" + filepath.Join(dir, "eqgame_dll", "dinput8.def"), "/LIBPATH:" + filepath.Join(dir, "Detours", "lib"), "kernel32.lib"} {
		if !slices.Contains(p.Link, want) {
			t.Errorf("link flags lack %s: %s", want, link)
		}
	}
}

func TestBuildRunsTheCompilerAndChecksTheDLL(t *testing.T) {
	dir := t.TempDir()
	proj := filepath.Join(dir, "src", "eqgame_dll", "eqgame_dll.vcxproj")
	os.MkdirAll(filepath.Dir(proj), 0o755)
	os.WriteFile(proj, []byte(`<Project xmlns="http://schemas.microsoft.com/developer/msbuild/2003">
  <PropertyGroup Condition="'$(Configuration)|$(Platform)'=='Release|Win32'" Label="Configuration"><ConfigurationType>DynamicLibrary</ConfigurationType></PropertyGroup>
  <PropertyGroup Condition="'$(Configuration)|$(Platform)'=='Release|Win32'"><TargetName>dinput8</TargetName></PropertyGroup>
  <ItemDefinitionGroup Condition="'$(Configuration)|$(Platform)'=='Release|Win32'"><ClCompile><CompileAs>CompileAsCpp</CompileAs></ClCompile><Link><ModuleDefinitionFile>dinput8.def</ModuleDefinitionFile></Link></ItemDefinitionGroup>
  <ItemGroup><ClCompile Include="a.cpp" /><ClCompile Include="b.c"><CompileAs>CompileAsC</CompileAs></ClCompile>
  <ClCompile Include="debugonly.cpp"><ExcludedFromBuild Condition="'$(Configuration)|$(Platform)'=='Release|Win32'">true</ExcludedFromBuild></ClCompile></ItemGroup>
</Project>`), 0o644)
	p, err := LoadProject(proj)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Sources) != 2 || !slices.Contains(p.Compile, "/EHsc") {
		t.Fatalf("sources %v, flags %v", p.Sources, p.Compile)
	}
	tc := msvc.Toolchain{Dir: filepath.Join(dir, "msvc"), MSVC: "14.44.35207", SDK: "10.0.26100.0"}
	var calls []string
	var seen []string
	run := func(_ context.Context, exe string, args []string, wd string, env []string, line func(string)) error {
		rsp, _ := os.ReadFile(strings.TrimPrefix(args[0], "@"))
		calls = append(calls, filepath.Base(exe)+" "+strings.ReplaceAll(strings.TrimSpace(string(rsp)), "\r\n", " "))
		if wd != p.Dir || !strings.Contains(strings.Join(env, "\n"), "INCLUDE=") {
			t.Errorf("ran in %s without the toolchain environment", wd)
		}
		if filepath.Base(exe) == "link.exe" {
			for _, a := range strings.Split(string(rsp), "\r\n") {
				if out, ok := strings.CutPrefix(a, "/OUT:"); ok {
					return os.WriteFile(out, addontest.DLL("DirectInput8Create", "GetdfDIJoystick"), 0o644)
				}
			}
		}
		for _, a := range strings.Split(string(rsp), "\r\n") {
			if strings.HasSuffix(a, ".cpp") || strings.HasSuffix(a, ".c") {
				line(a)
			}
		}
		return nil
	}
	out := filepath.Join(dir, "out", "dinput8.dll")
	err = p.Build(context.Background(), tc, filepath.Join(dir, "obj"), out, run, func(done, total int, name string) { seen = append(seen, name) })
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 || !strings.Contains(calls[0], "/TP") || !strings.Contains(calls[0], "a.cpp") ||
		!strings.Contains(calls[1], "/TC") || !strings.Contains(calls[1], "b.c") || !strings.HasPrefix(calls[2], "link.exe") {
		t.Fatalf("calls:\n%s", strings.Join(calls, "\n"))
	}
	if !slices.Equal(seen, []string{"a.cpp", "b.c"}) {
		t.Fatalf("progress %v", seen)
	}
	names, err := Exports(out)
	if err != nil || !slices.Equal(names, []string{"DirectInput8Create", "GetdfDIJoystick"}) {
		t.Fatalf("exports %v %v", names, err)
	}
	os.WriteFile(out, addontest.DLL("SomethingElse"), 0o644)
	if err := CheckDLL(out); err == nil {
		t.Fatal("a DLL without DirectInput8Create passed")
	}
	os.WriteFile(out, []byte("MZ not really"), 0o644)
	if err := CheckDLL(out); err == nil {
		t.Fatal("garbage passed as a DLL")
	}
}
