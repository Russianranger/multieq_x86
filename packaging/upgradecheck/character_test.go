// This test runs only against the disposable Windows upgrade job. The
// packaged database is assembled in a separate job and never sees these rows.
package upgradecheck

import (
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Russianranger/multieq_x86/internal/app"
	"github.com/Russianranger/multieq_x86/internal/launch/launchtest"
	"github.com/Russianranger/multieq_x86/internal/mariadb"
	"github.com/Russianranger/multieq_x86/internal/procs"
)

const seed = `START TRANSACTION;
INSERT INTO account (id,name,ls_id,lsaccount_id) VALUES (44017,'prseven','eqemu',44017);
INSERT INTO character_data (id,account_id,name,zone_id,race,class,level,last_login,birthday)
    VALUES (44018,44017,'Quilltest',394,1,1,25,UNIX_TIMESTAMP(),UNIX_TIMESTAMP());
INSERT INTO character_pet_info (char_id,pet,petname,petpower,spell_id,hp,mana,size,taunting)
    VALUES (44018,0,'Bones',25,338,42,17,3,1);
INSERT INTO character_currency (id,platinum,gold,silver,copper,platinum_bank)
    VALUES (44018,731,5,3,1,937);
INSERT INTO inventory (character_id,slot_id,item_id,charges,guid)
    VALUES (44018,23,1053505,1,88001),(44018,24,88283,1,88002);
INSERT INTO mercs (MercID,OwnerCharacterID,Slot,Name,TemplateID,IsSuspended,TimerRemaining,StanceID,HP)
    VALUES (44019,44018,0,'Thistle',1,1,73100,2,445);
INSERT INTO character_tasks (charid,taskid,slot,type,acceptedtime,was_rewarded)
    VALUES (44018,3666,0,2,1797000000,0);
INSERT INTO character_activities (charid,taskid,activityid,donecount,completed)
    VALUES (44018,3666,0,1,1),(44018,3666,1,1,1),(44018,3666,19,2,0);
INSERT INTO data_buckets (@key,value,character_id)
    VALUES ('charm_of_lore','1',44018),('charm_of_lore_artifacts','58715,58716,58734,58735',44018);
INSERT INTO player_titlesets (char_id,title_set) VALUES (44018,418);
COMMIT`

const verify = `SELECT
    (SELECT COUNT(*) FROM account a JOIN character_data c ON a.id=c.account_id
      WHERE a.id=44017 AND a.name='prseven' AND c.id=44018 AND c.name='Quilltest'
        AND c.zone_id=394 AND c.level=25 AND c.class=1 AND c.deleted_at IS NULL),
    (SELECT COUNT(*) FROM character_pet_info WHERE char_id=44018 AND pet=0 AND petname='Bones'
      AND petpower=25 AND spell_id=338 AND hp=42 AND mana=17 AND size=3 AND taunting=1),
    (SELECT COUNT(*) FROM character_currency WHERE id=44018 AND platinum=731 AND gold=5
      AND silver=3 AND copper=1 AND platinum_bank=937),
    (SELECT COUNT(*) FROM inventory i JOIN items item ON i.item_id=item.id
      WHERE character_id=44018 AND i.charges=1 AND
        ((slot_id=23 AND item_id=1053505 AND i.guid=88001) OR (slot_id=24 AND item_id=88283 AND i.guid=88002))),
    (SELECT COUNT(*) FROM character_tasks WHERE charid=44018 AND taskid=3666 AND was_rewarded=0 AND type=2),
    (SELECT COUNT(*) FROM character_activities WHERE charid=44018 AND taskid=3666 AND
        ((activityid IN (0,1) AND donecount=1 AND completed=1)
          OR (activityid=19 AND donecount=2 AND completed=0))),
    (SELECT COUNT(*) FROM data_buckets WHERE character_id=44018 AND
        ((@key='charm_of_lore' AND value='1')
          OR (@key='charm_of_lore_artifacts' AND value='58715,58716,58734,58735'))),
    (SELECT COUNT(*) FROM player_titlesets WHERE char_id=44018 AND title_set=418),
    (SELECT COUNT(*) FROM mercs m JOIN merc_templates t ON m.TemplateID=t.merc_template_id
       WHERE m.MercID=44019 AND m.OwnerCharacterID=44018 AND m.Slot=0 AND m.Name='Thistle'
         AND m.TemplateID=1 AND m.IsSuspended=1 AND m.TimerRemaining=73100 AND m.StanceID=2 AND m.HP=445)`

func TestSavedCharacter(t *testing.T) {
	phase := os.Getenv("MULTIEQ_UPGRADE_PHASE")
	if phase == "" {
		t.Skip("only for the server pack upgrade test")
	}
	if runtime.GOOS != "windows" || os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("GITHUB_JOB") != "upgrade" {
		t.Fatal("this fixture requires a disposable Windows upgrade runner")
	}
	if phase != "seed" && phase != "update" && phase != "restart" && phase != "restore" {
		t.Fatal("invalid phase")
	}
	if err := procs.Init(); err != nil {
		t.Fatal(err)
	}
	l, _, err := app.Load(app.Options{WorldDir: `D:\upg`, SettingsPath: `D:\upg-settings.json`})
	if err != nil {
		t.Fatal(err)
	}
	l.UI = &launchtest.RecUI{}
	defer l.Close()
	defer l.StopServers(context.Background())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	query := func(stmt string) string {
		t.Helper()
		var out string
		err := l.WithDB(ctx, func(db *mariadb.Instance, name string) error {
			if name != "release_peq" {
				return errors.New("unexpected schema")
			}
			var err error
			out, err = db.Query(ctx, "USE release_peq;\n"+strings.ReplaceAll(stmt, "@key", "`key`"))
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if phase == "seed" {
		if counts := query("SELECT (SELECT COUNT(*) FROM pets),(SELECT COUNT(*) FROM pets_beastlord_data)"); counts != "0\t0" {
			t.Fatalf("expected the affected stable pack with empty pet content, found %q", counts)
		}
		t.Log("Reproduced both empty pet tables on the previous stable pack")
		if query("SELECT (SELECT COUNT(*) FROM account)+(SELECT COUNT(*) FROM character_data)") != "0" {
			t.Fatal("refusing to seed a populated world")
		}
		query(seed)
	}
	check := func() {
		if phase != "seed" {
			if counts := query("SELECT (SELECT COUNT(*) FROM pets),(SELECT COUNT(*) FROM pets_beastlord_data)"); counts != "710\t16" {
				t.Fatalf("%s: unexpected pet definition counts %q", phase, counts)
			}
		}
		t.Helper()
		if counts := query(verify); counts != "1\t1\t1\t2\t1\t3\t2\t1\t1" {
			t.Fatalf("%s: unexpected character, saved pet, currency, item, task, activity, ledger, title or mercenary counts %q", phase, counts)
		}
	}
	check()
	if phase == "restore" {
		// In addition to the launcher's schema round trip, change only our
		// disposable character and require the restored player rows to match.
		backup, err := l.BackupNow(ctx)
		if err != nil {
			t.Fatal(err)
		}
		query(`START TRANSACTION;
			UPDATE character_currency SET platinum=2 WHERE id=44018;
			DELETE FROM inventory WHERE character_id=44018 AND slot_id=23;
			UPDATE mercs SET StanceID=1 WHERE OwnerCharacterID=44018 AND MercID=44019;
			UPDATE character_activities SET donecount=0 WHERE charid=44018 AND taskid=3666 AND activityid=19;
			UPDATE data_buckets SET value='58715' WHERE character_id=44018 AND @key='charm_of_lore_artifacts';
			COMMIT`)
		if changed := query(verify); changed != "1\t1\t0\t1\t1\t2\t1\t1\t0" {
			t.Fatalf("test changes did not take effect: %q", changed)
		}
		if err := l.RestoreBackup(ctx, backup); err != nil {
			t.Fatal(err)
		}
		check()
		t.Log("Restore brought back the currency, removed inventory item, task counter, ledger and mercenary stance")
	}
	players, err := l.LookUpPlayers(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if players == nil || len(players.Characters) != 1 || players.Characters[0].Name != "Quilltest" ||
		players.Characters[0].Level != 25 || players.Characters[0].Login != "prseven" {
		t.Fatalf("%s: the launcher did not find the expected character on its account", phase)
	}
	t.Logf("%s passed: launcher found Quilltest, level 25, pet Bones, cash, bank, two items with GUIDs, task 3666, ledger, title 418 and mercenary intact", phase)
}
