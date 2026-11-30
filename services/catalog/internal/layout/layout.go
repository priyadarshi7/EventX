// Package layout validates a screen seat layout, e.g.
//
//	[{"row":"A","seats":12,"tier":"recliner"},{"row":"B","seats":14,"tier":"prime"}]
//
// Each row has a label, a seat count and a price tier. Seats are later named
// "A1".."A12" and priced by tier per show.
package layout

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
)

const (
	MaxRows     = 60
	MaxPerRow   = 80
	MaxCapacity = 3000
)

type Row struct {
	Row   string `json:"row"`
	Seats int    `json:"seats"`
	Tier  string `json:"tier"`
}

var (
	rowLabel = regexp.MustCompile(`^[A-Z]{1,2}$`)
	tierName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,29}$`)
)

// Validate checks the rows and returns the total capacity.
func Validate(rows []Row) (int, error) {
	if len(rows) == 0 || len(rows) > MaxRows {
		return 0, fmt.Errorf("layout must have between 1 and %d rows", MaxRows)
	}
	seen := map[string]bool{}
	total := 0
	for _, r := range rows {
		if !rowLabel.MatchString(r.Row) {
			return 0, fmt.Errorf("row label %q must be 1-2 capital letters", r.Row)
		}
		if seen[r.Row] {
			return 0, fmt.Errorf("duplicate row %q", r.Row)
		}
		seen[r.Row] = true
		if r.Seats < 1 || r.Seats > MaxPerRow {
			return 0, fmt.Errorf("row %s must have between 1 and %d seats", r.Row, MaxPerRow)
		}
		if !tierName.MatchString(r.Tier) {
			return 0, fmt.Errorf("tier %q must be lowercase letters, digits or _ (max 30)", r.Tier)
		}
		total += r.Seats
	}
	if total > MaxCapacity {
		return 0, fmt.Errorf("capacity %d exceeds the maximum of %d", total, MaxCapacity)
	}
	return total, nil
}

// Parse decodes stored layout JSON.
func Parse(raw []byte) ([]Row, error) {
	var rows []Row
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, errors.New("stored layout is invalid")
	}
	return rows, nil
}

// Tiers returns the distinct tier names, sorted.
func Tiers(rows []Row) []string {
	set := map[string]bool{}
	for _, r := range rows {
		set[r.Tier] = true
	}
	out := make([]string, 0, len(set))
	for t := range set {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}
