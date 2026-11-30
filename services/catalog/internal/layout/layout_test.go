package layout_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/priyadarshi7/eventx/services/catalog/internal/layout"
)

func TestValidate(t *testing.T) {
	ok := []layout.Row{{"A", 10, "recliner"}, {"B", 12, "prime"}, {"C", 12, "prime"}}
	total, err := layout.Validate(ok)
	require.NoError(t, err)
	require.Equal(t, 34, total)
	require.Equal(t, []string{"prime", "recliner"}, layout.Tiers(ok))

	many := make([]layout.Row, 0)
	for i := 0; i < 60; i++ {
		many = append(many, layout.Row{Row: string(rune('A'+i/26)) + string(rune('A'+i%26)), Seats: 80, Tier: "t"})
	}

	bad := map[string][]layout.Row{
		"empty":          {},
		"bad label":      {{"a", 5, "x"}},
		"long label":     {{"ABC", 5, "x"}},
		"duplicate row":  {{"A", 5, "x"}, {"A", 5, "x"}},
		"zero seats":     {{"A", 0, "x"}},
		"too many seats": {{"A", 81, "x"}},
		"bad tier":       {{"A", 5, "Prime Plus"}},
		"empty tier":     {{"A", 5, ""}},
		"long tier":      {{"A", 5, strings.Repeat("a", 31)}},
		"over capacity":  many,
	}
	for name, rows := range bad {
		_, err := layout.Validate(rows)
		require.Error(t, err, name)
	}
}
