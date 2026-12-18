package spellbooktest

import (
	"testing"

	"github.com/Russianranger/multieq_x86/internal/spellbook"
)

func TestSyntheticExeIsAccepted(t *testing.T) {
	exe, err := SyntheticExe()
	if err != nil {
		t.Fatal(err)
	}
	table, _ := spellbook.Table()
	if _, err := spellbook.Build(exe, table, true); err != nil {
		t.Fatalf("patch refused the synthetic exe: %v", err)
	}
}
