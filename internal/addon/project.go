package addon

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Russianranger/multieq_x86/internal/msvc"
)

// ProjectFile is the add-on's Visual Studio project, relative to the source.
const ProjectFile = "eqgame_dll/eqgame_dll.vcxproj"

// Project is the Release|Win32 build of a Visual C++ project, as cl.exe and
// link.exe arguments. Only what this project uses is supported; anything else
// (precompiled headers, macros in paths) is refused rather than guessed.
type Project struct {
	Dir     string   // the project's folder; commands run there
	Target  string   // output name without .dll
	Sources []Source // compilation units, relative to Dir
	Compile []string // cl.exe options, without the language switch, sources and outputs
	Link    []string // link.exe options, without objects and the output
}

// Source is one compilation unit.
type Source struct {
	Path string `json:"path"`
	C    bool   `json:"c"` // compiled as C (/TC) rather than C++ (/TP)
}

type xCond struct {
	Condition string `xml:"Condition,attr"`
	Value     string `xml:",chardata"`
}

type xProject struct {
	PropertyGroups []struct {
		Condition         string `xml:"Condition,attr"`
		ConfigurationType string `xml:"ConfigurationType"`
		CharacterSet      string `xml:"CharacterSet"`
		TargetName        string `xml:"TargetName"`
	} `xml:"PropertyGroup"`
	ItemDefinitionGroups []struct {
		Condition string     `xml:"Condition,attr"`
		ClCompile xClCompile `xml:"ClCompile"`
		Link      xLink      `xml:"Link"`
	} `xml:"ItemDefinitionGroup"`
	ItemGroups []struct {
		ClCompile []struct {
			Include           string  `xml:"Include,attr"`
			Condition         string  `xml:"Condition,attr"`
			CompileAs         []xCond `xml:"CompileAs"`
			ExcludedFromBuild []xCond `xml:"ExcludedFromBuild"`
			PrecompiledHeader []xCond `xml:"PrecompiledHeader"`
		} `xml:"ClCompile"`
	} `xml:"ItemGroup"`
}

type xClCompile struct {
	WarningLevel                 string  `xml:"WarningLevel"`
	Optimization                 string  `xml:"Optimization"`
	PreprocessorDefinitions      string  `xml:"PreprocessorDefinitions"`
	AdditionalIncludeDirectories string  `xml:"AdditionalIncludeDirectories"`
	RuntimeLibrary               string  `xml:"RuntimeLibrary"`
	StructMemberAlignment        string  `xml:"StructMemberAlignment"`
	CompileAs                    string  `xml:"CompileAs"`
	LanguageStandard             string  `xml:"LanguageStandard"`
	IntrinsicFunctions           string  `xml:"IntrinsicFunctions"`
	FunctionLevelLinking         string  `xml:"FunctionLevelLinking"`
	StringPooling                string  `xml:"StringPooling"`
	OmitFramePointers            string  `xml:"OmitFramePointers"`
	PrecompiledHeader            string  `xml:"PrecompiledHeader"`
	BufferSecurityCheck          string  `xml:"BufferSecurityCheck"`
	RuntimeTypeInfo              string  `xml:"RuntimeTypeInfo"`
	ConformanceMode              string  `xml:"ConformanceMode"`
	DisableSpecificWarnings      string  `xml:"DisableSpecificWarnings"`
	TreatWarningAsError          string  `xml:"TreatWarningAsError"`
	AdditionalOptions            string  `xml:"AdditionalOptions"`
	ExceptionHandling            *string `xml:"ExceptionHandling"`
}

type xLink struct {
	SubSystem                    string `xml:"SubSystem"`
	AdditionalLibraryDirectories string `xml:"AdditionalLibraryDirectories"`
	AdditionalDependencies       string `xml:"AdditionalDependencies"`
	ModuleDefinitionFile         string `xml:"ModuleDefinitionFile"`
	EnableCOMDATFolding          string `xml:"EnableCOMDATFolding"`
	OptimizeReferences           string `xml:"OptimizeReferences"`
	AdditionalOptions            string `xml:"AdditionalOptions"`
}

// release reports whether an MSBuild condition is Release|Win32 (or absent).
func release(cond string) bool {
	if strings.TrimSpace(cond) == "" {
		return true
	}
	c := strings.ToLower(strings.ReplaceAll(cond, " ", ""))
	return strings.Contains(c, "=='release|win32'")
}

func otherConfig(cond string) bool { return strings.TrimSpace(cond) != "" && !release(cond) }

// list splits an MSBuild ;-list, dropping %(Inherited) entries.
func list(v string) []string {
	var out []string
	for _, x := range strings.Split(v, ";") {
		x = strings.TrimSpace(x)
		if x == "" || strings.HasPrefix(x, "%(") {
			continue
		}
		out = append(out, x)
	}
	return out
}

func value(conds []xCond) (string, bool) {
	found, v := false, ""
	for _, c := range conds {
		if otherConfig(c.Condition) {
			continue
		}
		found, v = true, strings.TrimSpace(c.Value)
	}
	return v, found
}

// LoadProject reads the Release|Win32 configuration of a .vcxproj.
func LoadProject(path string) (*Project, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var x xProject
	if err := xml.Unmarshal(data, &x); err != nil {
		return nil, fmt.Errorf("reading %s: %w", filepath.Base(path), err)
	}
	p := &Project{Dir: filepath.Dir(path), Target: strings.TrimSuffix(filepath.Base(path), ".vcxproj")}
	dll, charset := false, ""
	for _, g := range x.PropertyGroups {
		if g.Condition == "" || !release(g.Condition) {
			continue
		}
		if g.ConfigurationType != "" {
			dll = g.ConfigurationType == "DynamicLibrary"
		}
		if g.CharacterSet != "" {
			charset = g.CharacterSet
		}
		if g.TargetName != "" {
			p.Target = g.TargetName
		}
	}
	if !dll {
		return nil, errors.New("the project's Release|Win32 configuration does not build a DLL")
	}
	var cl *xClCompile
	var ln *xLink
	for i, d := range x.ItemDefinitionGroups {
		if d.Condition != "" && release(d.Condition) {
			cl, ln = &x.ItemDefinitionGroups[i].ClCompile, &x.ItemDefinitionGroups[i].Link
		}
	}
	if cl == nil {
		return nil, errors.New("the project has no Release|Win32 settings")
	}
	if pch := strings.TrimSpace(cl.PrecompiledHeader); pch == "Use" || pch == "Create" {
		return nil, errors.New("precompiled headers are not supported")
	}
	defines := list(cl.PreprocessorDefinitions)
	switch charset {
	case "MultiByte":
		defines = append(defines, "_MBCS")
	case "Unicode":
		defines = append(defines, "_UNICODE", "UNICODE")
	}
	defines = append(defines, "_WINDLL")
	if p.Compile, err = compileFlags(*cl, defines, p.Dir); err != nil {
		return nil, err
	}
	defaultC := strings.TrimSpace(cl.CompileAs) == "CompileAsC"
	defaultByExt := strings.TrimSpace(cl.CompileAs) == "" || strings.TrimSpace(cl.CompileAs) == "Default"
	seen := map[string]bool{}
	for _, g := range x.ItemGroups {
		for _, u := range g.ClCompile {
			if u.Include == "" || otherConfig(u.Condition) {
				continue
			}
			if v, ok := value(u.ExcludedFromBuild); ok && strings.EqualFold(v, "true") {
				continue
			}
			if v, ok := value(u.PrecompiledHeader); ok && (v == "Use" || v == "Create") {
				return nil, fmt.Errorf("%s uses a precompiled header, which is not supported", u.Include)
			}
			if strings.ContainsAny(u.Include, "$%*?") {
				return nil, fmt.Errorf("unsupported source entry %q", u.Include)
			}
			rel := filepath.FromSlash(strings.ReplaceAll(u.Include, `\`, "/"))
			base := strings.ToLower(strings.TrimSuffix(filepath.Base(rel), filepath.Ext(rel)))
			if seen[base] {
				return nil, fmt.Errorf("two sources would both compile to %s.obj", base)
			}
			seen[base] = true
			c := defaultC
			if defaultByExt {
				c = strings.EqualFold(filepath.Ext(rel), ".c")
			}
			if v, ok := value(u.CompileAs); ok && v != "" {
				switch v {
				case "CompileAsC":
					c = true
				case "CompileAsCpp":
					c = false
				case "Default":
					c = strings.EqualFold(filepath.Ext(rel), ".c")
				default:
					return nil, fmt.Errorf("%s: unsupported CompileAs %q", u.Include, v)
				}
			}
			p.Sources = append(p.Sources, Source{Path: rel, C: c})
		}
	}
	if len(p.Sources) == 0 {
		return nil, errors.New("the project has no sources")
	}
	if ln == nil {
		ln = &xLink{}
	}
	p.Link = linkFlags(*ln, p.Dir)
	return p, nil
}

func compileFlags(c xClCompile, defines []string, dir string) ([]string, error) {
	f := []string{"/nologo", "/c", "/MP", "/errorReport:none", "/Gd", "/Zc:wchar_t", "/Zc:forScope", "/Zc:inline", "/fp:precise", "/analyze-"}
	switch strings.TrimSpace(c.WarningLevel) {
	case "TurnOffAllWarnings":
		f = append(f, "/w")
	case "Level0", "Level1", "Level2", "Level3", "Level4":
		f = append(f, "/W"+strings.TrimPrefix(c.WarningLevel, "Level"))
	case "EnableAllWarnings":
		f = append(f, "/Wall")
	default:
		f = append(f, "/W1")
	}
	switch strings.TrimSpace(c.Optimization) {
	case "Disabled":
		f = append(f, "/Od")
	case "MinSpace":
		f = append(f, "/O1")
	case "Full":
		f = append(f, "/Ox")
	default:
		f = append(f, "/O2")
	}
	flag := func(v, on, off string) {
		switch strings.TrimSpace(v) {
		case "true":
			if on != "" {
				f = append(f, on)
			}
		case "false":
			if off != "" {
				f = append(f, off)
			}
		}
	}
	flag(c.IntrinsicFunctions, "/Oi", "")
	flag(c.FunctionLevelLinking, "/Gy", "/Gy-")
	flag(c.StringPooling, "/GF", "/GF-")
	flag(c.OmitFramePointers, "/Oy", "/Oy-")
	flag(c.TreatWarningAsError, "/WX", "")
	flag(c.ConformanceMode, "/permissive-", "")
	switch strings.TrimSpace(c.RuntimeLibrary) {
	case "MultiThreaded":
		f = append(f, "/MT")
	case "MultiThreadedDebug":
		f = append(f, "/MTd")
	case "MultiThreadedDebugDLL":
		f = append(f, "/MDd")
	default:
		f = append(f, "/MD")
	}
	switch a := strings.TrimSpace(c.StructMemberAlignment); a {
	case "1Byte", "2Byte", "4Byte", "8Byte", "16Byte":
		f = append(f, "/Zp"+strings.TrimSuffix(a, "Byte"))
	}
	if strings.TrimSpace(c.BufferSecurityCheck) == "false" {
		f = append(f, "/GS-")
	} else {
		f = append(f, "/GS")
	}
	if c.ExceptionHandling == nil {
		f = append(f, "/EHsc") // MSBuild's default when the project says nothing
	} else {
		switch strings.TrimSpace(*c.ExceptionHandling) {
		case "Sync":
			f = append(f, "/EHsc")
		case "Async":
			f = append(f, "/EHa")
		case "SyncCThrow":
			f = append(f, "/EHs")
		}
	}
	if strings.TrimSpace(c.RuntimeTypeInfo) == "false" {
		f = append(f, "/GR-")
	} else {
		f = append(f, "/GR")
	}
	switch strings.TrimSpace(c.LanguageStandard) {
	case "stdcpp14":
		f = append(f, "/std:c++14")
	case "stdcpp17":
		f = append(f, "/std:c++17")
	case "stdcpp20":
		f = append(f, "/std:c++20")
	case "stdcpplatest":
		f = append(f, "/std:c++latest")
	}
	for _, w := range list(c.DisableSpecificWarnings) {
		f = append(f, "/wd"+w)
	}
	for _, d := range defines {
		f = append(f, "/D"+d)
	}
	for _, inc := range list(c.AdditionalIncludeDirectories) {
		if strings.ContainsAny(inc, "$%") {
			return nil, fmt.Errorf("unsupported include folder %q", inc)
		}
		f = append(f, "/I"+abs(dir, inc))
	}
	f = append(f, fields(c.AdditionalOptions, "%(AdditionalOptions)")...)
	return f, nil
}

func linkFlags(l xLink, dir string) []string {
	f := []string{"/nologo", "/DLL", "/MACHINE:X86", "/DYNAMICBASE", "/NXCOMPAT", "/MANIFEST:NO", "/INCREMENTAL:NO", "/ERRORREPORT:NONE"}
	switch strings.TrimSpace(l.SubSystem) {
	case "Console":
		f = append(f, "/SUBSYSTEM:CONSOLE")
	default:
		f = append(f, "/SUBSYSTEM:WINDOWS")
	}
	if d := strings.TrimSpace(l.ModuleDefinitionFile); d != "" {
		f = append(f, "/DEF:"+abs(dir, d))
	}
	switch strings.TrimSpace(l.OptimizeReferences) {
	case "true":
		f = append(f, "/OPT:REF")
	case "false":
		f = append(f, "/OPT:NOREF")
	}
	switch strings.TrimSpace(l.EnableCOMDATFolding) {
	case "true":
		f = append(f, "/OPT:ICF")
	case "false":
		f = append(f, "/OPT:NOICF")
	}
	for _, d := range list(l.AdditionalLibraryDirectories) {
		f = append(f, "/LIBPATH:"+abs(dir, d))
	}
	f = append(f, fields(l.AdditionalOptions, "%(AdditionalOptions)")...)
	// MSBuild's default libraries for desktop programs.
	f = append(f, "kernel32.lib", "user32.lib", "gdi32.lib", "winspool.lib", "comdlg32.lib", "advapi32.lib",
		"shell32.lib", "ole32.lib", "oleaut32.lib", "uuid.lib", "odbc32.lib", "odbccp32.lib")
	f = append(f, list(l.AdditionalDependencies)...)
	return f
}

func abs(dir, p string) string {
	p = filepath.FromSlash(strings.ReplaceAll(p, `\`, "/"))
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(dir, p)
}

func fields(v, inherited string) []string {
	return strings.Fields(strings.ReplaceAll(v, inherited, ""))
}

// Runner runs a toolchain program in dir with env, reporting its output lines.
type Runner func(ctx context.Context, exe string, args []string, dir string, env []string, line func(string)) error

// Build compiles every source into objDir and links out. progress is told
// each source as the compiler starts on it.
func (p *Project) Build(ctx context.Context, tc msvc.Toolchain, objDir, out string, run Runner, progress func(done, total int, name string)) error {
	if err := os.MkdirAll(objDir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	env := tc.Env(os.Environ())
	names := map[string]bool{}
	for _, s := range p.Sources {
		names[strings.ToLower(filepath.Base(s.Path))] = true
	}
	done := 0
	onLine := func(line string) {
		// cl names each file as it starts compiling it.
		if names[strings.ToLower(strings.TrimSpace(line))] {
			done++
			if progress != nil {
				progress(done, len(p.Sources), strings.TrimSpace(line))
			}
		}
	}
	var objs []string
	for _, lang := range []bool{false, true} {
		var group []string
		for _, s := range p.Sources {
			if s.C == lang {
				group = append(group, s.Path)
				objs = append(objs, filepath.Join(objDir, strings.TrimSuffix(filepath.Base(s.Path), filepath.Ext(s.Path))+".obj"))
			}
		}
		if len(group) == 0 {
			continue
		}
		args := append([]string{}, p.Compile...)
		if lang {
			args = append(args, "/TC")
		} else {
			args = append(args, "/TP")
		}
		args = append(args, "/Fo"+objDir+string(os.PathSeparator))
		args = append(args, group...)
		rsp, err := responseFile(objDir, fmt.Sprintf("compile-%v.rsp", lang), args)
		if err != nil {
			return err
		}
		if err := run(ctx, tc.CL(), []string{"@" + rsp}, p.Dir, env, onLine); err != nil {
			return fmt.Errorf("compiling the add-on: %w", err)
		}
	}
	sort.Strings(objs)
	args := append(append([]string{}, p.Link...), "/OUT:"+out)
	args = append(args, objs...)
	rsp, err := responseFile(objDir, "link.rsp", args)
	if err != nil {
		return err
	}
	if err := run(ctx, tc.Link(), []string{"@" + rsp}, p.Dir, env, nil); err != nil {
		return fmt.Errorf("linking the add-on: %w", err)
	}
	return CheckDLL(out)
}

// responseFile writes arguments one per line (quoted where needed), so long
// command lines and paths with spaces reach cl.exe and link.exe intact.
func responseFile(dir, name string, args []string) (string, error) {
	var b strings.Builder
	for _, a := range args {
		if strings.ContainsAny(a, " \t") {
			a = `"` + a + `"`
		}
		b.WriteString(a)
		b.WriteString("\r\n")
	}
	path := filepath.Join(dir, name)
	return path, os.WriteFile(path, []byte(b.String()), 0o644)
}
