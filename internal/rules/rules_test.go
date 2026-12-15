package rules

import (
	"os"
	"path/filepath"
	"testing"
)

const sample = `
/* RULE_INT(Commented, Out, 1, "no") */
RULE_CATEGORY(Character)
RULE_INT(Character, MaxLevel, 75, "Sets the highest level")
RULE_INT(Character, DeathExpLossMultiplier, 3, "Adjust loss (0=0.5%, 1=1.5%, 10=11%)")
RULE_REAL(Character, ExpMultiplier, 0.5f, "Experience " "multiplier")
RULE_REAL(Character, FinalRaidExpMultiplier, 1e-13, "Tiny")
RULE_BOOL(Zone, StateSavingOnShutdown, true, "Save zone state")
RULE_STRING(World, MOTD, "Hello \"there\"", "Message of the day")
RULE_INT(Combat, Weird, SOME_CONSTANT * 2, "Expression default")
RULE_INT(Spells, Cap, 10, "Valid range: 1 to 20")
`

func TestParse(t *testing.T) {
	c := Parse(sample, "test@abc")
	if len(c.Rules) != 8 {
		t.Fatalf("rules = %d: %v", len(c.Rules), c.Rules)
	}
	if _, ok := c.Rules["Commented:Out"]; ok {
		t.Fatal("a commented-out rule was read")
	}
	r := c.Rules["Character:ExpMultiplier"]
	if r.Type != "real" || r.Default != "0.5" || r.Description != "Experience multiplier" || r.Min != "0" {
		t.Fatalf("ExpMultiplier = %+v", r)
	}
	if r := c.Rules["World:MOTD"]; r.Type != "string" || r.Default != `Hello "there"` {
		t.Fatalf("MOTD = %+v", r)
	}
	if r := c.Rules["Combat:Weird"]; r.HasDefault || r.Default != "" {
		t.Fatalf("an expression default was kept: %+v", r)
	}
	if r := c.Rules["Character:DeathExpLossMultiplier"]; r.Min != "0" || r.Max != "10" {
		t.Fatalf("death loss bounds = %+v", r)
	}
	if r := c.Rules["Spells:Cap"]; r.Min != "1" || r.Max != "20" {
		t.Fatalf("documented range = %+v", r)
	}
	if r := c.Rules["Character:FinalRaidExpMultiplier"]; r.Default != "1e-13" {
		t.Fatalf("tiny default = %+v", r)
	}

	path := filepath.Join(t.TempDir(), "rule-catalog.json")
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	back, err := Load(path)
	if err != nil || back.Source != "test@abc" || len(back.Rules) != 8 {
		t.Fatalf("round trip: %v %+v", err, back)
	}
}

func TestValidate(t *testing.T) {
	c := Parse(sample, "")
	cases := []struct {
		name, in, want string
		bad            bool
	}{
		{"Zone:StateSavingOnShutdown", "1", "true", false},
		{"Zone:StateSavingOnShutdown", "maybe", "", true},
		{"Character:MaxLevel", " 80 ", "80", false},
		{"Character:MaxLevel", "80.5", "", true},
		{"Character:MaxLevel", "99999999999", "", true},
		{"Character:ExpMultiplier", "-1", "", true},
		{"Character:ExpMultiplier", "2.25", "2.25", false},
		{"Character:FinalRaidExpMultiplier", "1e-13", "1e-13", false},
		{"Character:FinalRaidExpMultiplier", "1e-60", "", true},
		{"Spells:Cap", "21", "", true},
		{"World:MOTD", "Welcome!", "Welcome!", false},
	}
	for _, tc := range cases {
		got, err := Validate(tc.name, tc.in, c.Rules[tc.name], 0)
		if (err != nil) != tc.bad || got != tc.want {
			t.Errorf("Validate(%s, %q) = %q, %v", tc.name, tc.in, got, err)
		}
	}
	if _, err := Validate("World:MOTD", string(make([]byte, 200)), c.Rules["World:MOTD"], 128); err == nil {
		t.Error("over-long text accepted")
	}
	if g := Guess("X:Y", "true", ""); g.Type != "bool" {
		t.Errorf("Guess bool = %+v", g)
	}
	if g := Guess("X:Y", "1.5", ""); g.Type != "real" {
		t.Errorf("Guess real = %+v", g)
	}
}

func TestParseRealHeader(t *testing.T) {
	src := os.Getenv("TRIPTYCH_SOURCE") // a Triptych-Triumvirate checkout
	if src == "" {
		t.Skip("set TRIPTYCH_SOURCE to check against the real rule definitions")
	}
	data, err := os.ReadFile(filepath.Join(src, "Release-NMS-Server", "common", "ruletypes.h"))
	if err != nil {
		t.Fatal(err)
	}
	c := Parse(string(data), "fork")
	if len(c.Rules) < 1000 {
		t.Fatalf("only %d rules parsed", len(c.Rules))
	}
	if r := c.Rules["Character:MaxLevel"]; r.Type != "int" || r.Default == "" {
		t.Fatalf("MaxLevel = %+v", r)
	}
	t.Logf("%d rules; Character:MaxLevel default %s", len(c.Rules), c.Rules["Character:MaxLevel"].Default)
}
