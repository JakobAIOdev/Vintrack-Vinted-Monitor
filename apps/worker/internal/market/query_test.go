package market

import "testing"

func TestProductQuery(t *testing.T) {
	for _, tc := range []struct{ title, brand, want string }{
		{"Air Jordan 4 Retro Travis Scott Größe 42 neu", "Jordan", "nike air jordan 4 travis scott"},
		{"Apple iPhone 14 Pro 128GB Akku 87% mit Hülle", "Apple", "apple iphone 14 pro"},
		{"ASICS Gel-Kayano 14 Silver", "ASICS", "asics gel kayano 14"},
		{"Zelda Tears of the Kingdom Switch 2", "Zelda", "zelda tears kingdom switch 2"},
		{"adidas trainers black", "adidas", ""},
		{"Lego Star Wars", "LEGO", ""},
		{"LEGO 75192 Star Wars", "LEGO", "lego 75192 star wars"},
	} {
		if got := ProductQuery(Listing{Title: tc.title, Brand: tc.brand}); got != tc.want {
			t.Errorf("ProductQuery(%q) = %q, want %q", tc.title, got, tc.want)
		}
	}
}
