// The two Windows jobs copy this test into internal/launch in their disposable
// checkouts so we can exercise the production exporter without a game client.
package launch

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/launch/launchtest"
	"github.com/Russianranger/multieq_x86/internal/mariadb"
	"github.com/Russianranger/multieq_x86/internal/procs"
	"github.com/Russianranger/multieq_x86/internal/state"
)

func TestPackPetExport(t *testing.T) {
	if runtime.GOOS != "windows" || os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Fatal("only run this check in the disposable Windows jobs")
	}
	var data, settings string
	job := os.Getenv("GITHUB_JOB")
	switch job {
	case "smoke":
		data = `D:\MEQ-Test\TestWorld`
		settings = filepath.Join(data, "settings.json")
	case "upgrade":
		data, settings = `D:\upg`, `D:\upg-settings.json`
	default:
		t.Fatal("unexpected runner")
	}
	if err := procs.Init(); err != nil {
		t.Fatal(err)
	}
	s, created, err := state.LoadSettings(settings, "triptych")
	if err != nil || created {
		t.Fatalf("missing test settings: %v", err)
	}
	l := &Launcher{Profile: "triptych", Paths: Paths{Data: data}, Settings: s, SettingsPath: settings, UI: &launchtest.RecUI{}}
	defer l.Close()
	defer l.StopServers(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	client := t.TempDir()
	files := []string{"spells_us.txt", "dbstr_us.txt", "SkillCaps.txt", "BaseData.txt"}
	dirs := []string{client, filepath.Join(client, "Resources")}
	err = l.WithDB(ctx, func(db *mariadb.Instance, name string) error {
		if name != "release_peq" {
			return fmt.Errorf("unexpected world name")
		}
		rows, err := db.Query(ctx, `USE release_peq;
SELECT (SELECT COUNT(*) FROM pets),(SELECT COUNT(*) FROM pets_beastlord_data);
SELECT s.id,p.type,p.npcID,p.petnaming
FROM spells_new s JOIN pets p ON s.teleport_zone=p.type
JOIN npc_types n ON n.id=p.npcID
WHERE s.id IN (295,338,2612,16168,36385) AND p.petpower<=0 ORDER BY s.id;
SELECT p.npcID FROM pets p JOIN npc_types n ON n.id=p.npcID
WHERE p.type='skel_pet_1_' AND p.petpower<=25 ORDER BY p.petpower DESC LIMIT 1`)
		if err != nil {
			return err
		}
		want := "710\t16\n295\tAnimation3\t502\t3\n338\tskel_pet_1_\t614\t3\n2612\tBLpet09\t515\t2\n16168\tbstSwarm1\t1520001748\t2\n36385\tBLpet100\t1520001493\t2\n904"
		if rows != want {
			return fmt.Errorf("pet data mismatch: %q", rows)
		}
		t.Logf("Verified summon, focused pet and warder rows in %s:\n%s", job, rows)
		if job == "upgrade" {
			// With every file present, only the pack change can trigger a refresh.
			l.installed.Client.ExportedFor = "server-20261219-36-c53e9c2"
			for _, dir := range dirs {
				if err := os.MkdirAll(dir, 0755); err != nil {
					return err
				}
				for _, f := range files {
					if err := os.WriteFile(filepath.Join(dir, f), []byte("previous pack"), 0644); err != nil {
						return err
					}
				}
			}
		}
		if err := l.prepareClientDataIn(ctx, client, false); err != nil {
			return err
		}
		if l.installed.Client.ExportedFor != l.manifest.Version {
			return fmt.Errorf("wrong export version")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		exported, err := os.ReadFile(filepath.Join(l.layout().Export(), f))
		if err != nil || len(exported) < 100 {
			t.Fatalf("bad export %s: %v", f, err)
		}
		if f == "spells_us.txt" {
			for _, row := range []string{"295^Mircyl's Animation^PLAYER_1^Animation3^", "338^Cavorting Bones^PLAYER_1^skel_pet_1_^", "2612^Spirit of Sharik^PLAYER_1^BLpet09^"} {
				if !bytes.Contains(exported, []byte("\n"+row)) {
					t.Fatalf("missing spell %s", row)
				}
			}
		}
		for _, dir := range dirs {
			copied, err := os.ReadFile(filepath.Join(dir, f))
			if err != nil || !bytes.Equal(copied, exported) {
				t.Fatalf("copy mismatch for %s in %s: %v", f, dir, err)
			}
		}
		t.Logf("%s verified in the game root and Resources (%d bytes each)", f, len(exported))
	}
}
