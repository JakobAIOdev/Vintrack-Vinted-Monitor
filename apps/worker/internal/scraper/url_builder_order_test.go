package scraper

import (
	"fmt"
	"strings"
	"testing"

	"vintrack-worker/internal/model"
)

func TestAppendVintedExtraParamsIsDeterministic(t *testing.T) {
	var parts []string
	for i := 0; i < 60; i++ {
		parts = append(parts, fmt.Sprintf("%s=%d", []string{"size_ids[]", "status_ids[]", "video_game_rating_ids[]", "patterns[]"}[i%4], i+1))
	}
	cases := map[string]string{
		"over limit":         strings.Join(parts, "&"),
		"both material keys": "material_ids=13&material_ids%5B%5D=14&size_ids%5B%5D=7",
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			raw := raw
			m := model.Monitor{Region: "de", Query: "nike", VintedExtraParams: &raw}
			first := BuildVintedURL(m)
			for i := 0; i < 200; i++ {
				if got := BuildVintedURL(m); got != first {
					t.Fatalf("iteration %d produced a different URL:\n%s\n%s", i, first, got)
				}
			}
		})
	}
}
