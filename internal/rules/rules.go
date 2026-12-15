// Package rules reads the server's rule definitions (common/ruletypes.h) into
// a catalog of types, defaults and descriptions, and checks values entered in
// the gameplay editor against it. It follows the Android launcher's
// rule_catalog.py: only explicit, documented constraints are enforced, and no
// C++ is evaluated.
package rules

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Spec describes one rule.
type Spec struct {
	Type         string `json:"type"` // int, real, bool or string
	Default      string `json:"default,omitempty"`
	HasDefault   bool   `json:"hasDefault,omitempty"`
	Description  string `json:"description,omitempty"`
	Min          string `json:"min,omitempty"`
	Max          string `json:"max,omitempty"`
	BoundsSource string `json:"boundsSource,omitempty"`
	Source       string `json:"source,omitempty"` // "server source" or "database"
}

// Catalog is every rule by "Category:Name".
type Catalog struct {
	Source string          `json:"source"`
	Rules  map[string]Spec `json:"rules"`
}

var xpNames = []string{"ExpMultiplier", "FinalExpMultiplier", "AAExpMultiplier",
	"GroupExpMultiplier", "RaidExpMultiplier", "FinalRaidExpMultiplier"}

// Meta builds the spec for a rule of the given kind, with the server's numeric
// limits and any constraint its description states.
func Meta(name, kind, description, def string, hasDefault bool, source string) Spec {
	s := Spec{Type: kind, Description: description, Default: def, HasDefault: hasDefault, Source: source}
	switch kind {
	case "int":
		s.Min, s.Max, s.BoundsSource = "-2147483648", "2147483647", "32-bit server integer"
	case "real":
		s.Min, s.Max, s.BoundsSource = "-3.4028234663852886e38", "3.4028234663852886e38", "32-bit server real number"
	}
	if name == "Zone:StateSavingOnShutdown" {
		s.Type = "bool"
		s.Min, s.Max, s.BoundsSource = "", "", ""
	}
	for _, n := range xpNames {
		if name == "Character:"+n {
			s.Type, s.Min, s.Max, s.BoundsSource = "real", "0", "3.4028234663852886e38", "Nonnegative XP multiplier"
			if n == "RaidExpMultiplier" {
				s.Max, s.BoundsSource = "1", "Raid penalty fraction (0–1)"
			}
		}
	}
	if name == "Character:DeathExpLossMultiplier" && s.Type == "int" && strings.Contains(description, "10=11%") {
		s.Min, s.Max, s.BoundsSource = "0", "10", "Server death-loss table index (0–10)"
	}
	if s.Type == "int" || s.Type == "real" {
		if m := belowRe.FindStringSubmatch(description); m != nil {
			s.Min, s.BoundsSource = m[1], "Documented in server rule description"
		}
		if m := rangeRe.FindStringSubmatch(description); m != nil {
			s.Min, s.Max, s.BoundsSource = m[1], m[2], "Documented in server rule description"
		}
	}
	return s
}

var (
	belowRe   = regexp.MustCompile(`(?i)cannot go below\s+(-?\d+(?:\.\d+)?)`)
	rangeRe   = regexp.MustCompile(`(?i)(?:valid|allowed) (?:range|values)\s*[:=]?\s*(-?\d+(?:\.\d+)?)\s*(?:to|through|\.\.|–)\s*(-?\d+(?:\.\d+)?)`)
	commentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	quoted    = `"(?:\\.|[^"\\])*"`
	ruleRe    = regexp.MustCompile(`(?m)^\s*RULE_(INT|REAL|BOOL|STRING)\s*\(\s*(\w+)\s*,\s*(\w+)\s*,\s*(` + quoted + `|[^,\n]+)\s*,\s*((?:` + quoted + `\s*)+)\)`)
	stringRe  = regexp.MustCompile(quoted)
	intRe     = regexp.MustCompile(`^[+-]?\d+$`)
)

// Parse reads ruletypes.h.
func Parse(text, source string) *Catalog {
	text = commentRe.ReplaceAllString(text, "")
	c := &Catalog{Source: source, Rules: map[string]Spec{}}
	for _, m := range ruleRe.FindAllStringSubmatch(text, -1) {
		kind, category, key, def, notes := strings.ToLower(m[1]), m[2], m[3], strings.TrimSpace(m[4]), m[5]
		name := category + ":" + key
		var desc strings.Builder
		ok := true
		for _, q := range stringRe.FindAllString(notes, -1) {
			u, err := strconv.Unquote(q)
			if err != nil {
				ok = false
				break
			}
			desc.WriteString(u)
		}
		description := desc.String()
		if !ok {
			description = notes
		}
		hasDef := true
		switch kind {
		case "string":
			if u, err := strconv.Unquote(def); err == nil {
				def = u
			} else {
				hasDef = false
			}
		case "real":
			def = strings.TrimRight(def, "fF")
			if _, err := strconv.ParseFloat(def, 64); err != nil {
				hasDef, def = false, "" // an expression: not evaluated
			}
		case "int":
			if !intRe.MatchString(def) {
				hasDef, def = false, ""
			}
		case "bool":
			if def != "true" && def != "false" {
				hasDef, def = false, ""
			}
		}
		c.Rules[name] = Meta(name, kind, description, def, hasDef, "server source")
	}
	return c
}

// Load reads a catalog written by Save.
func Load(path string) (*Catalog, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := &Catalog{}
	if err := json.Unmarshal(data, c); err != nil {
		return nil, fmt.Errorf("%s is damaged: %w", path, err)
	}
	if c.Rules == nil {
		c.Rules = map[string]Spec{}
	}
	return c, nil
}

// Save writes the catalog as JSON.
func (c *Catalog) Save(path string) error {
	data, err := json.MarshalIndent(c, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// Guess infers a spec for a rule that is in the database but not the catalog.
func Guess(name, value, notes string) Spec {
	kind := "string"
	switch v := strings.ToLower(strings.TrimSpace(value)); {
	case v == "true" || v == "false":
		kind = "bool"
	case intRe.MatchString(v):
		kind = "int"
	default:
		if _, err := strconv.ParseFloat(v, 64); err == nil && v != "" {
			kind = "real"
		}
	}
	return Meta(name, kind, notes, "", false, "database")
}

// Validate checks value against spec and returns it in the form saved to the
// database. maxLength is the database column's length (0 = 128).
func Validate(name, value string, spec Spec, maxLength int) (string, error) {
	if maxLength <= 0 {
		maxLength = 128
	}
	if strings.ContainsRune(value, 0) || len(value) > maxLength {
		return "", fmt.Errorf("%s: value must be at most %d characters", name, maxLength)
	}
	switch spec.Type {
	case "bool":
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "true", "1":
			return "true", nil
		case "false", "0":
			return "false", nil
		}
		return "", fmt.Errorf("%s: choose true or false", name)
	case "int", "real":
		v := strings.TrimSpace(value)
		if spec.Type == "int" && !intRe.MatchString(v) {
			return "", fmt.Errorf("%s: enter a whole number", name)
		}
		n, ok := new(big.Float).SetPrec(200).SetString(v)
		if !ok {
			return "", fmt.Errorf("%s: enter a valid number", name)
		}
		if spec.Min != "" {
			if lo, ok := new(big.Float).SetPrec(200).SetString(spec.Min); ok && n.Cmp(lo) < 0 {
				return "", fmt.Errorf("%s: %s is below the minimum %s", name, v, spec.Min)
			}
		}
		if spec.Max != "" {
			if hi, ok := new(big.Float).SetPrec(200).SetString(spec.Max); ok && n.Cmp(hi) > 0 {
				return "", fmt.Errorf("%s: %s is above the maximum %s", name, v, spec.Max)
			}
		}
		if spec.Type == "real" {
			f, _ := n.Float64()
			if math.IsInf(f, 0) || math.IsNaN(f) {
				return "", fmt.Errorf("%s: enter a finite number", name)
			}
			if f != 0 && float32(f) == 0 {
				return "", fmt.Errorf("%s: the value is too small for the server's 32-bit real number", name)
			}
		}
		return v, nil // keep the user's precision, such as tiny multipliers
	}
	return value, nil
}
