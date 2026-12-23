package market

import (
	_ "embed"
	"strconv"
	"strings"
)

// categories.txt lists "id parent" for every category in the bundled Vinted
// snapshots of apps/control-center/data. A test keeps both in step.
//
//go:embed categories.txt
var categoryData string

var categoryParents = parseCategoryParents(categoryData)

// Categories that say what a listing is when its title does not.
const (
	categoryConsoles    = 3025
	categoryGames       = 3026
	categoryControllers = 3570
	// Designer mirrors the clothing categories, so it separates nothing.
	categoryDesigner = 2993
)

func parseCategoryParents(data string) map[int]int {
	parents := make(map[int]int)
	for line := range strings.Lines(data) {
		id, parent, _ := strings.Cut(strings.TrimSpace(line), " ")
		child, err := strconv.Atoi(id)
		if err != nil {
			continue
		}
		parents[child], _ = strconv.Atoi(parent)
	}
	return parents
}

// parseCategories reads a monitor's comma-separated category IDs. IDs missing
// from the snapshot are dropped because nothing is known about their place.
func parseCategories(text string) []int {
	var categories []int
	for field := range strings.SplitSeq(text, ",") {
		id, err := strconv.Atoi(strings.TrimSpace(field))
		if err != nil {
			continue
		}
		if _, known := categoryParents[id]; known && !isCategoryWithin(id, categoryDesigner) {
			categories = append(categories, id)
		}
	}
	return categories
}

func isCategoryWithin(id, ancestor int) bool {
	for depth := 0; id != 0 && depth < 12; depth++ {
		if id == ancestor {
			return true
		}
		id = categoryParents[id]
	}
	return false
}

// categoriesMatch reports whether two listings can come from one category.
// Vinted does not return a listing's category; what is known are the
// categories of the search that found it, so an unknown side always matches.
func categoriesMatch(a, b []int) bool {
	if len(a) == 0 || len(b) == 0 {
		return true
	}
	for _, left := range a {
		for _, right := range b {
			if isCategoryWithin(left, right) || isCategoryWithin(right, left) {
				return true
			}
		}
	}
	return false
}

func allWithin(categories []int, ancestor int) bool {
	for _, id := range categories {
		if !isCategoryWithin(id, ancestor) {
			return false
		}
	}
	return len(categories) > 0
}
