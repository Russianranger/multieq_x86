package msvc

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func vsixBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(body))
	}
	zw.Close()
	return buf.Bytes()
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// fakeMicrosoft serves a channel file, a package list and the packages.
func fakeMicrosoft(t *testing.T, corrupt string) *httptest.Server {
	t.Helper()
	files := map[string][]byte{}
	cabA := "0123456789abcdef0123456789abcdef.cab"
	files["tools.vsix"] = vsixBytes(t, map[string]string{
		"Contents/VC/Tools/MSVC/14.44.35207/bin/Hostx86/x86/cl.exe":       "cl",
		"Contents/VC/Tools/MSVC/14.44.35207/bin/Hostx86/x86/link.exe":     "link",
		"Contents/VC/Tools/MSVC/14.44.35207/bin/Hostx86/x86/c1%2B%2B.dll": "unescaped name",
		"[Content_Types].xml": "not unpacked",
	})
	files["res.vsix"] = vsixBytes(t, map[string]string{"Contents/VC/Tools/MSVC/14.44.35207/bin/Hostx86/x86/1033/clui.dll": "res"})
	files["headers.vsix"] = vsixBytes(t, map[string]string{"Contents/VC/Tools/MSVC/14.44.35207/include/vcruntime.h": "hdr"})
	files["crt.vsix"] = vsixBytes(t, map[string]string{"Contents/VC/Tools/MSVC/14.44.35207/lib/x86/libcmt.lib": "lib"})
	files["store.vsix"] = vsixBytes(t, map[string]string{"Contents/VC/Tools/MSVC/14.44.35207/lib/x86/oldnames.lib": "lib"})
	files["Windows SDK Desktop Libs x86-x86_en-us.msi"] = []byte("MSI\x00junk" + cabA + "\x00more 0123456789abcdef0123456789abcdeX.cab")
	files["Universal CRT Headers Libraries and Sources-x86_en-us.msi"] = []byte("MSI\x00" + cabA)
	files["Windows SDK Desktop Headers x86-x86_en-us.msi"] = []byte("MSI\x00" + cabA)
	files["Windows SDK Desktop Headers x86-arm64_en-us.msi"] = []byte("MSI for ARM PCs")
	files[cabA] = []byte("cab data")
	var srv *httptest.Server
	pl := func(name string) map[string]any {
		body := files[name]
		check := sum(body)
		if name == corrupt {
			check = strings.Repeat("0", 64)
		}
		return map[string]any{"fileName": name, "url": srv.URL + "/f/" + name, "sha256": check, "size": len(body)}
	}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/channel":
			json.NewEncoder(w).Encode(map[string]any{"channelItems": []map[string]any{
				{"id": "Microsoft.VisualStudio.Product.BuildTools", "localizedResources": []map[string]any{{"language": "en-us", "license": "https://example.test/license"}}},
				{"id": "Microsoft.VisualStudio.Manifests.VisualStudio", "payloads": []map[string]any{{"url": srv.URL + "/vsman"}}},
			}})
		case r.URL.Path == "/vsman":
			sdkPl := func(names ...string) []map[string]any {
				out := []map[string]any{}
				for _, n := range names {
					p := pl(n)
					p["fileName"] = `Installers\` + n
					out = append(out, p)
				}
				return out
			}
			json.NewEncoder(w).Encode(map[string]any{"packages": []map[string]any{
				{"id": "Microsoft.VisualStudio.Component.VC.14.29.16.11.x86.x64"},
				{"id": "Microsoft.VisualStudio.Component.VC.14.44.17.14.x86.x64"},
				{"id": "Microsoft.VisualStudio.Component.VC.Tools.x86.x64"},
				{"id": "Microsoft.VisualStudio.Component.Windows11SDK.22621"},
				{"id": "Microsoft.VisualStudio.Component.Windows11SDK.26100", "dependencies": map[string]any{"Win11SDK_10.0.26100": "10.0.26100.1"}},
				// The variant for ARM PCs comes first and has only ARM installers.
				{"id": "Win11SDK_10.0.26100", "chip": "arm64", "payloads": sdkPl("Windows SDK Desktop Headers x86-arm64_en-us.msi", cabA)},
				{"id": "Win11SDK_10.0.26100", "chip": "x64", "payloads": sdkPl("Windows SDK Desktop Libs x86-x86_en-us.msi",
					"Universal CRT Headers Libraries and Sources-x86_en-us.msi", "Windows SDK Desktop Headers x86-x86_en-us.msi", cabA)},
				{"id": "Microsoft.VC.14.44.17.14.Tools.HostX86.TargetX86.base", "payloads": []any{pl("tools.vsix")}},
				{"id": "Microsoft.VC.14.44.17.14.Tools.HostX86.TargetX86.Res.base", "language": "de-DE", "payloads": []any{}},
				{"id": "Microsoft.VC.14.44.17.14.Tools.HostX86.TargetX86.Res.base", "language": "en-US", "payloads": []any{pl("res.vsix")}},
				{"id": "Microsoft.VC.14.44.17.14.CRT.Headers.base", "payloads": []any{pl("headers.vsix")}},
				{"id": "Microsoft.VC.14.44.17.14.CRT.x86.Desktop.base", "payloads": []any{pl("crt.vsix")}},
				{"id": "Microsoft.VC.14.44.17.14.CRT.x86.Store.base", "payloads": []any{pl("store.vsix")}},
			}})
		case strings.HasPrefix(r.URL.Path, "/f/"):
			name := strings.TrimPrefix(r.URL.Path, "/f/")
			body, ok := files[name]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestInstallPicksTheNewestCompilerAndUnpacksIt(t *testing.T) {
	srv := fakeMicrosoft(t, "")
	dir := filepath.Join(t.TempDir(), "msvc")
	var extracted []string
	in := &Installer{Dir: dir, Work: filepath.Join(t.TempDir(), "dl"), Channel: srv.URL + "/channel",
		ExtractMSI: func(_ context.Context, msi, target string) error {
			// The cab files must sit next to the installer.
			if _, err := os.Stat(filepath.Join(filepath.Dir(msi), "0123456789abcdef0123456789abcdef.cab")); err != nil {
				return fmt.Errorf("cab missing next to %s", msi)
			}
			extracted = append(extracted, filepath.Base(msi))
			for _, f := range []string{"Include/10.0.26100.0/um/windows.h", "Include/10.0.26100.0/shared/minwindef.h", "Include/10.0.26100.0/ucrt/stdio.h",
				"Lib/10.0.26100.0/um/x86/kernel32.lib", "Lib/10.0.26100.0/ucrt/x86/libucrt.lib"} {
				p := filepath.Join(target, "Windows Kits", "10", filepath.FromSlash(f))
				os.MkdirAll(filepath.Dir(p), 0o755)
				os.WriteFile(p, []byte("x"), 0o644)
			}
			return os.WriteFile(filepath.Join(target, filepath.Base(msi)), []byte("copy"), 0o644)
		}}
	lic, err := in.License(context.Background())
	if err != nil || lic != "https://example.test/license" {
		t.Fatalf("license %q %v", lic, err)
	}
	plan, err := in.Prepare(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if plan.MSVCVersion != "14.44.17.14" || plan.SDKVersion != "26100" {
		t.Fatalf("picked MSVC %s and SDK %s", plan.MSVCVersion, plan.SDKVersion)
	}
	tc, err := in.Install(context.Background(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if tc.MSVC != "14.44.35207" || tc.SDK != "10.0.26100.0" || len(extracted) != 3 || strings.Contains(strings.Join(extracted, ","), "arm64") {
		t.Fatalf("toolchain %+v, extracted %v", tc, extracted)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "VC", "Tools", "MSVC", "14.44.35207", "bin", "Hostx86", "x86", "c1++.dll")); string(b) != "unescaped name" {
		t.Fatal("package file names were not unescaped")
	}
	if _, err := os.Stat(filepath.Join(dir, "[Content_Types].xml")); err == nil {
		t.Fatal("package metadata was unpacked")
	}
	if _, err := os.Stat(filepath.Join(dir, "Windows SDK Desktop Libs x86-x86_en-us.msi")); err == nil {
		t.Fatal("the installer copy left by msiexec was not removed")
	}
	if _, err := os.Stat(in.Work); !os.IsNotExist(err) {
		t.Fatal("downloads were left behind")
	}
	again, err := Load(dir)
	if err != nil || again.MSVC != tc.MSVC || again.License != lic {
		t.Fatalf("load: %+v %v", again, err)
	}
	env := strings.Join(tc.Env([]string{"PATH=/usr/bin", "INCLUDE=/evil", "CL=/DEVIL", "HOME=/root"}), "\n")
	if strings.Contains(env, "/evil") || strings.Contains(env, "/DEVIL") || !strings.Contains(env, "HOME=/root") ||
		!strings.Contains(env, filepath.Join("Windows Kits", "10", "Include", "10.0.26100.0", "um")) {
		t.Fatalf("env:\n%s", env)
	}
}

func TestDownloadsAreChecked(t *testing.T) {
	srv := fakeMicrosoft(t, "crt.vsix")
	in := &Installer{Dir: filepath.Join(t.TempDir(), "msvc"), Work: filepath.Join(t.TempDir(), "dl"), Channel: srv.URL + "/channel",
		ExtractMSI: func(context.Context, string, string) error { return nil }}
	plan, err := in.Prepare(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := in.Install(context.Background(), plan); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("a corrupt download was accepted: %v", err)
	}
}

func TestCabNames(t *testing.T) {
	got := cabNames([]byte("x0123456789abcdef0123456789ABCDEF.cab y zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz.cab 0123456789abcdef0123456789ABCDEF.cab"))
	if len(got) != 1 || got[0] != "0123456789abcdef0123456789ABCDEF.cab" {
		t.Fatalf("cabs: %v", got)
	}
	if !versionLess("10.0.22621.0", "10.0.26100.0") || versionLess("14.44.35207", "14.9.1") {
		t.Fatal("version order")
	}
}

func TestIncompleteSDKIsReported(t *testing.T) {
	p := &Plan{SDKVersion: "26100", packages: map[string][]vsPackage{
		"microsoft.visualstudio.component.windows11sdk.26100": {{Dependencies: map[string]json.RawMessage{"Win11SDK_10.0.26100": nil}}},
		"win11sdk_10.0.26100": {{ID: "Win11SDK_10.0.26100", Payloads: []payload{{FileName: `Installers\Windows SDK Desktop Headers x86-x86_en-us.msi`}}}},
	}}
	_, _, err := p.sdkPackage()
	if err == nil || !strings.Contains(err.Error(), "Win11SDK_10.0.26100: 1 installers") || !strings.Contains(err.Error(), "Desktop Headers x86-x86_en-us.msi") {
		t.Fatalf("error: %v", err)
	}
}

func TestIncompleteDownloadIsCaught(t *testing.T) {
	tc := Toolchain{Dir: t.TempDir(), MSVC: "14.44.35207", SDK: "10.0.26100.0"}
	if m := tc.missingFiles(); len(m) != 10 || !strings.Contains(strings.Join(m, " "), "kernel32.lib") {
		t.Fatalf("missing: %v", m)
	}
}
