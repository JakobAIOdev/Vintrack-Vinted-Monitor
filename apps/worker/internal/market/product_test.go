package market

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// stock describes count offers of one title around a price in EUR.
type stock struct {
	title, brand, size string
	euros              int64
	count              int
}

func indexOf(stocks ...stock) *Index {
	index, id := NewIndex(), int64(1000)
	for _, group := range stocks {
		for number := range group.count {
			id++
			index.Add("de", []Listing{{
				ID: id, SellerID: id, Title: group.title, Brand: group.brand, Size: group.size, Condition: "Sehr gut",
				PriceMinor: group.euros * int64(94+12*number/group.count), Currency: "EUR", SeenAt: time.Now(),
			}})
		}
	}
	return index
}

// TestHardComparisons holds listings that look alike and are not worth the
// same. Every case was a wrong deal or a missed one at some point.
func TestHardComparisons(t *testing.T) {
	const none = 0
	iphones := []stock{{"iPhone 14 128GB", "Apple", "", 250, 14}, {"Coque iPhone 14", "Apple", "", 5, 14}}
	console := []stock{{"PS5 Konsole", "PlayStation", "", 350, 14}, {"Sony PlayStation 5 Disc Edition", "Sony", "", 370, 10}}
	jordans := []stock{
		{"Air Jordan 1 Low", "Jordan", "42", 90, 14}, {"Air Jordan 4 Retro", "Jordan", "42", 220, 14},
		{"Air Jordan 1 Low Travis Scott", "Jordan", "42", 900, 3},
	}
	perfume := []stock{{"Dior Sauvage Eau de Parfum 100ml", "Dior", "", 90, 14}, {"Dior Sauvage 60 ml", "Dior", "", 60, 14}}
	ralph := []stock{
		{"Polo Ralph Lauren T-Shirt Navy", "Ralph Lauren", "M", 25, 14}, {"Polo Ralph Lauren Poloshirt Navy", "Ralph Lauren", "M", 25, 14},
		{"Polo Ralph Lauren Pufferjacke Navy", "Ralph Lauren", "M", 110, 14},
	}
	bears := []stock{{"Polo Bear Strickpullover Ralph Lauren", "Ralph Lauren", "M", 120, 14}}
	for _, tc := range []struct {
		name   string
		stocks []stock
		item   stock
		median int64 // expected EUR within 15 %, or none for no estimate
		deal   bool
	}{
		{"same phone", iphones, stock{"iPhone 14 128GB", "Apple", "", 180, 1}, 250, true},
		{"battery health is no battery", iphones, stock{"iPhone 14 128GB Akku 87%", "Apple", "", 180, 1}, 250, true},
		{"phone with a case", iphones, stock{"iPhone 14 128GB mit Hülle und Ladekabel", "Apple", "", 180, 1}, 250, true},
		{"original parts", iphones, stock{"iPhone 14 all original parts 128 gb", "Apple", "", 180, 1}, 250, true},
		{"spare battery", iphones, stock{"Akku für iPhone 14", "Apple", "", 15, 1}, 5, false},
		{"locked phone", iphones, stock{"iPhone 14 iCloud gesperrt", "Apple", "", 60, 1}, none, false},
		{"other storage", iphones, stock{"iPhone 14 512GB", "Apple", "", 200, 1}, none, false},
		{"broken camera", iphones, stock{"iPhone 14 128GB caméra avant ne fonctionne pas", "Apple", "", 180, 1}, none, false},
		{"offer that must not be bought", iphones, stock{"iPhone 14 128GB ne pas acheter", "Apple", "", 60, 1}, none, false},
		{"wanted in a sentence", iphones, stock{"Ich möchte ein iPhone 14 128GB kaufen", "Apple", "", 100, 1}, none, false},
		{"for sale in a sentence", iphones, stock{"Ich möchte mein iPhone 14 128GB verkaufen", "Apple", "", 180, 1}, 250, true},
		{"wanted ad", iphones, stock{"Suche iPhone 14", "Apple", "", 100, 1}, none, false},

		{"same console", console, stock{"Playstation 5", "Sony", "", 260, 1}, 355, true},
		{"console with games", console, stock{"PS5 Konsole mit 2 Spielen", "PlayStation", "", 260, 1}, 355, true},
		{"console plus game and controller", console, stock{"PS5 + GTA 6 + manette DualSense", "PlayStation", "", 260, 1}, 355, true},
		{"console bundle", console, stock{"Pack PS5 avec 2 manettes", "PlayStation", "", 260, 1}, 355, true},
		{"console with its box", console, stock{"PS5 mit Rechnung und Laufwerk OVP", "PlayStation", "", 260, 1}, 355, true},
		{"storage and part code are no model", console, stock{"Sony PS5 825 GB CFI-1016A", "PlayStation", "", 260, 1}, 355, true},
		{"short for PlayStation", console, stock{"Play5", "PlayStation", "", 260, 1}, 355, true},
		{"drive for the console", console, stock{"Lecteur de disque pour PlayStation 5", "PlayStation", "", 100, 1}, none, false},
		{"back glass", iphones, stock{"Vitre arrière iPhone 14 blanc", "Apple iPhone 14", "", 15, 1}, 5, false},
		{"case in an unknown language", iphones, stock{"iPhone 14 maskica", "Apple", "", 8, 1}, none, false},
		{"phone with a screen protector", iphones, stock{"iPhone 14 128GB avec verre trempé", "Apple", "", 180, 1}, 250, true},
		{"phone named by letters", iphones, stock{"iPhone XS", "Apple iPhone 14", "", 50, 1}, none, false},
		{"unusual words at a console's price", console, stock{"PS5 Barzahlung Abholung", "PlayStation", "", 260, 1}, 355, true},
		{"unusual words at a game's price", console, stock{"PS5 Astro Bot", "PlayStation", "", 40, 1}, none, false},
		{"handheld for the console", console, stock{"PlayStation Portal Remote Player für PS5", "Sony", "", 260, 1}, none, false},
		{"only the console's box", console, stock{"Boîte vide PS5", "PlayStation", "", 10, 1}, none, false},
		{"other Xbox of one series", []stock{{"Xbox Series X", "Xbox", "", 380, 14}}, stock{"Xbox Series S", "Xbox", "", 180, 1}, none, false},
		{"digital in another language", []stock{{"PS5 Digital Edition", "Sony", "", 350, 14}}, stock{"PS5 Édition Digitale", "Sony", "", 260, 1}, 350, true},
		{"phone in its box", iphones, stock{"iPhone 14 128GB + OVP", "Apple", "", 180, 1}, 250, true},
		{"box only", iphones, stock{"iPhone 14 128GB box only", "Apple", "", 10, 1}, none, false},
		{"plus is a model of its own", []stock{{"Samsung Galaxy S20", "Samsung", "", 150, 14}}, stock{"Samsung Galaxy S20 Plus", "Samsung", "", 100, 1}, none, false},
		{"miniature", []stock{{"Porsche 911 miniature Solido", "Solido", "", 40, 14}}, stock{"Miniature Solido Porsche 911", "Solido", "", 28, 1}, 40, true},
		{"controller", console, stock{"PS5 Controller", "PlayStation", "", 40, 1}, none, false},
		{"game", console, stock{"PS5 FIFA 23", "PlayStation", "", 20, 1}, none, false},

		{"sneaker", jordans, stock{"Jordan 1 low schwarz", "Jordan", "43", 65, 1}, 90, true},
		{"limited edition is not the regular one", jordans, stock{"Jordan 1 Low Travis Scott", "Jordan", "42", 450, 1}, none, false},
		{"same shoe under another brand", jordans, stock{"Nike Air Jordan 4", "Nike", "42", 150, 1}, 220, true},
		{"copies and originals side by side", []stock{
			{"Jordan 1 Low Travis Scott Olive", "Nike", "42", 120, 7}, {"Air Jordan 1 Low Travis Scott Olive", "Jordan", "42", 480, 7},
		}, stock{"Jordan 1 Low Travis Scott Olive", "Nike", "42", 90, 1}, none, false},
		{"other generation", jordans, stock{"Air Jordan 4", "Jordan", "42", 150, 1}, 220, true},
		{"other height", jordans, stock{"Air Jordan 1 High", "Jordan", "42", 60, 1}, none, false},
		{"size in the title", jordans, stock{"Air Jordan 1 Low Gr. 43", "Jordan", "43", 65, 1}, 90, true},
		{"children's size", jordans, stock{"Air Jordan 1 Low", "Jordan", "28", 40, 1}, none, false},
		{"with its box", jordans, stock{"Air Jordan 1 Low mit Karton", "Jordan", "42", 65, 1}, 90, true},
		{"only the box", jordans, stock{"Karton Air Jordan 1 Low", "Jordan", "42", 10, 1}, none, false},

		{"small bottle", perfume, stock{"Dior Sauvage Eau de Parfum 30ml", "Dior", "", 45, 1}, none, false},
		{"same bottle in ounces", perfume, stock{"Dior Sauvage EDP 3.4 oz", "Dior", "", 70, 1}, 90, true},

		{"leather", []stock{{"Zara Jacke Biker", "Zara", "M", 20, 14}}, stock{"Zara Biker Lederjacke echtes Leder", "Zara", "M", 60, 1}, none, false},
		{"faux leather", []stock{{"Zara Jacke Biker", "Zara", "M", 20, 14}}, stock{"Zara Biker Jacke Kunstleder", "Zara", "M", 14, 1}, 20, true},
		{"graded card", []stock{{"Glurak ex 151 Karte", "Pokémon", "", 25, 14}}, stock{"Glurak ex 151 PSA 10", "Pokémon", "", 120, 1}, none, false},
		{"LEGO without a set number", []stock{{"Lego Star Wars", "LEGO", "", 60, 14}}, stock{"Lego Star Wars", "LEGO", "", 40, 1}, 60, false},
		{"LEGO set", []stock{{"Lego Star Wars 75192", "LEGO", "", 600, 14}}, stock{"LEGO 75192 Star Wars", "LEGO", "", 450, 1}, 600, true},
		{"title without a product", []stock{{"Adidas trainers", "adidas", "42", 30, 14}}, stock{"adidas trainers black", "adidas", "42", 18, 1}, 30, false},
		{"copies set no market price", []stock{{"Louis Vuitton Neverfull Tasche", "Louis Vuitton", "", 90, 20}}, stock{"Louis Vuitton Neverfull Tasche", "Louis Vuitton", "", 60, 1}, none, false},

		{"polo in a brand is no shirt", ralph, stock{"Polo Ralph Lauren Puffer Winterjacke Navy", "Ralph Lauren", "M", 100, 1}, 110, false},
		{"polo shirt", ralph, stock{"Ralph Lauren Polo Navy", "Ralph Lauren", "M", 25, 1}, 25, false},
		{"light jacket is no down jacket", ralph, stock{"Ralph Lauren Jacke Navy", "Ralph Lauren", "M", 60, 1}, none, false},
		{"down waistcoat is no down jacket", ralph, stock{"Ralph Lauren Daunenweste Navy", "Ralph Lauren", "M", 60, 1}, none, false},
		{"old money is a style", []stock{{"Polo Ralph Lauren T-Shirt Old Money", "Ralph Lauren", "M", 40, 14}},
			stock{"Ralph Lauren T-Shirt Old Money Style", "Ralph Lauren", "M", 25, 1}, 40, false},
		{"knit is a material", []stock{{"Ralph Lauren Knit Sweater", "Ralph Lauren", "M", 40, 14}},
			stock{"Ralph Lauren Knit Sweater", "Ralph Lauren", "M", 25, 1}, 40, false},
		{"motif", bears, stock{"Polo Ralph Lauren Polo Bear Strickpullover", "Ralph Lauren", "M", 80, 1}, 120, true},
		{"motif on a sweatshirt is no knit", bears, stock{"Polo Ralph Lauren Bear Sweatshirt", "Ralph Lauren", "M", 80, 1}, 120, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			price := tc.item.euros * 100
			estimate := indexOf(tc.stocks...).Estimate("de", Listing{
				ID: 1, SellerID: 1, Title: tc.item.title, Brand: tc.item.brand, Size: tc.item.size, Condition: "Sehr gut",
				PriceMinor: price, Currency: "EUR", SeenAt: time.Now(),
			}, time.Now())
			if tc.median == none {
				if estimate != nil {
					t.Fatalf("estimate = %+v, want none", estimate)
				}
				return
			}
			if estimate == nil || estimate.MedianMinor < tc.median*85 || estimate.MedianMinor > tc.median*115 {
				t.Fatalf("estimate = %+v, want a median near %d EUR", estimate, tc.median)
			}
			if got := IsDeal(price, "EUR", estimate); got != tc.deal {
				t.Fatalf("deal = %v with %+v, want %v", got, estimate, tc.deal)
			}
		})
	}
}

// TestManyComparablesMayDisagreeMore holds a popular sneaker whose sellers ask
// very different prices. A bargain only counts when enough of them do.
func TestManyComparablesMayDisagreeMore(t *testing.T) {
	shoe := func(euros int64, count int) stock { return stock{"New Balance 530", "New Balance", "40", euros, count} }
	estimate := func(stocks ...stock) *Estimate {
		return indexOf(stocks...).Estimate("de", Listing{
			ID: 1, SellerID: 1, Title: "Basket New Balance 530 taille 40", Brand: "New Balance", Size: "40", Condition: "Sehr gut",
			PriceMinor: 2500, Currency: "EUR", SeenAt: time.Now(),
		}, time.Now())
	}
	for _, tc := range []struct {
		name   string
		stocks []stock
		deal   bool
	}{
		{"many offers", []stock{shoe(34, 14), shoe(46, 12), shoe(63, 14)}, true},
		{"few offers", []stock{shoe(34, 7), shoe(46, 6), shoe(63, 7)}, false},
		{"many offers without a common price", []stock{shoe(34, 14), shoe(46, 12), shoe(75, 14)}, false},
	} {
		got := estimate(tc.stocks...)
		if got == nil {
			t.Fatalf("%s: no estimate", tc.name)
		}
		if deal := IsDeal(2500, "EUR", got); deal != tc.deal {
			t.Errorf("%s: deal = %v with %+v, want %v", tc.name, deal, got, tc.deal)
		}
	}
}

func TestShoesAreComparedByTheirModel(t *testing.T) {
	shoe := func(title string) features { return extractFeatures(Listing{Title: title, Brand: "Asics", Size: "42"}) }
	weight := func(string) float64 { return 1 }
	kayano := shoe("Asics Gel Kayano 14")
	for title, want := range map[string]bool{
		"Baskets Asics Gel Kayano 14": true, "Chaussures asics gel kaynao 14 neuf": true, "Asics Gel-Kayano 14 blanc": true,
		"Asics Gel Trabuco 14": false, "Asics Gel Trabuco 14 donna": false, "Asics Gel Kayano 13": false,
	} {
		other := shoe(title)
		if got := kayano.comparable(&other) && kayano.sameProduct(&other, weight); got != want {
			t.Errorf("same product as %q = %v, want %v", title, got, want)
		}
	}
	// Without a model number, trainers and an unnamed item stay apart.
	trainers, unnamed := shoe("Asics Baskets Gel"), shoe("Asics Gel")
	if trainers.comparable(&unnamed) {
		t.Error("an unnamed item was compared with trainers")
	}
}

func TestShoeTitlesMayAddColorsAndPraise(t *testing.T) {
	plain := stock{"Asics Gel Kayano 14", "Asics", "42", 60, 14}
	for _, tc := range []struct {
		name   string
		stocks []stock
		title  string
		median int64 // 0 when nothing may be compared with high confidence
	}{
		{"colors and praise", []stock{plain}, "Asics Gel-Kayano 14 argentées / violet (plum) – superbe paire peu portée", 60},
		{"another model with the same number", []stock{plain}, "Asics Gel Trabuco 14 argentées", 0},
		{"laces for the shoe", []stock{plain}, "Lacets Asics Gel Kayano 14", 0},
		{"limited edition", []stock{plain}, "Asics Gel Kayano 14 JJJJound", 0},
		{"a color with enough offers has its own price", []stock{plain, {"Asics Gel Kayano 14 White Graphite Grey", "Asics", "42", 90, 16}},
			"Asics Gel-Kayano 14 White Graphite Grey", 90},
		{"a color with few offers has not", []stock{plain, {"Asics Gel Kayano 14 Jasper Metropolis", "Asics", "42", 90, 6}},
			"Asics Gel-Kayano 14 Jasper Metropolis", 60},
	} {
		estimate := indexOf(tc.stocks...).Estimate("de", Listing{
			ID: 1, SellerID: 1, Title: tc.title, Brand: "Asics", Size: "42", Condition: "Sehr gut", PriceMinor: 3000, Currency: "EUR", SeenAt: time.Now(),
		}, time.Now())
		reliable := estimate != nil && estimate.Confidence == ConfidenceHigh
		if tc.median == 0 && reliable || tc.median > 0 && (!reliable || estimate.MedianMinor < tc.median*90 || estimate.MedianMinor > tc.median*115) {
			t.Errorf("%s: estimate = %+v, want a median near %d EUR", tc.name, estimate, tc.median)
		}
	}
}

func TestDisguisedBrand(t *testing.T) {
	for _, tc := range []struct {
		title, brand string
		want         bool
	}{
		{"asi-cs - Kayonol 14 argent", "Asics", true}, {"N.I.K.E Dunk", "Nike", true}, {"adi_das Samba", "adidas", true},
		{"Asics Gel-Kayano 14", "Asics", false}, {"Asics-Kayano 14", "Asics", false}, {"(Nike) Dunk", "Nike", false},
		{"Off-White Tee", "Off-White", false}, {"Arc'teryx Beta", "Arc'teryx", false}, {"Dr. Martens 1460", "Dr. Martens", false},
		{"T-Shirt", "", false}, {"Voiture Spider-Man", "Spiderman", false}, {"Play-Station 5", "PlayStation", false},
	} {
		if got := DisguisedBrand(tc.title, tc.brand); got != tc.want {
			t.Errorf("DisguisedBrand(%q, %q) = %v, want %v", tc.title, tc.brand, got, tc.want)
		}
	}
	index := indexOf(stock{"asi-cs - Kayonol 14 argent", "Asics", "42", 45, 14})
	item := Listing{ID: 1, Title: "asi-cs - Kayonol 14 argent", Brand: "Asics", Size: "42", PriceMinor: 4500, Currency: "EUR", SeenAt: time.Now()}
	if estimate := index.Estimate("de", item, time.Now()); estimate != nil {
		t.Errorf("disguised listings set a market price: %+v", estimate)
	}
}

func TestCategoriesSeparateAndExplainListings(t *testing.T) {
	const women, men, mensShoes = "1904", "5", "1231"
	if !categoriesMatch(parseCategories(men), parseCategories(mensShoes)) || !categoriesMatch(nil, parseCategories(men)) {
		t.Fatal("a parent category and an unknown category must match")
	}
	if categoriesMatch(parseCategories(women), parseCategories(mensShoes)) {
		t.Fatal("women's listings matched men's shoes")
	}
	// Found in the consoles category, an odd title is still a console.
	odd := Listing{Title: "Ps5 von meinem Bruder", Categories: "3025"}
	if got := extractFeatures(odd).types; got != typeConsole {
		t.Fatalf("types = %b, want a console", got)
	}
	odd.Categories = ""
	if got := extractFeatures(odd).types; got == typeConsole {
		t.Fatal("an unexplained title was taken for a console")
	}
}

// TestCategoriesMatchTheBundledSnapshots fails when the dashboard's category
// data changes without categories.txt.
func TestCategoriesMatchTheBundledSnapshots(t *testing.T) {
	files, _ := filepath.Glob("../../../control-center/data/vinted-categories/*/groups.json")
	if len(files) == 0 {
		t.Skip("category snapshots are not available")
	}
	type node struct {
		ID       int             `json:"id"`
		Children map[string]node `json:"children"`
	}
	want := map[int]int{}
	var walk func(map[string]node, int)
	walk = func(nodes map[string]node, parent int) {
		for _, child := range nodes {
			want[child.ID] = parent
			walk(child.Children, child.ID)
		}
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var tree map[string]node
		if err := json.Unmarshal(data, &tree); err != nil {
			t.Fatal(err)
		}
		walk(tree, 0)
	}
	if len(want) != len(categoryParents) {
		t.Fatalf("categories.txt has %d categories, the snapshots %d", len(categoryParents), len(want))
	}
	for id, parent := range want {
		if got, ok := categoryParents[id]; !ok || got != parent {
			t.Fatalf("category %d has parent %d, want %d", id, got, parent)
		}
	}
}

func TestFraudProneAndImplausiblyCheap(t *testing.T) {
	for title, want := range map[string]bool{"Off-White Tee": true, "Prada Tasche": true, "Pradaxa Box": false, "Zara Kleid": false, "Arc'teryx Beta": true} {
		if got := FraudProne(title, ""); got != want {
			t.Errorf("FraudProne(%q) = %v, want %v", title, got, want)
		}
	}
	bag := Listing{Title: "Tasche", Brand: "Chanel", PriceMinor: 9000, Currency: "EUR"}
	wallet := Listing{Title: "Portemonnaie", Brand: "Chanel", PriceMinor: 9000, Currency: "EUR"}
	if !ImplausiblyCheap(bag) || ImplausiblyCheap(wallet) {
		t.Error("the floor must apply to bags, not to wallets")
	}
	bag.Currency, bag.PriceMinor = "HUF", 9000000 // about 225 EUR
	if !ImplausiblyCheap(bag) {
		t.Error("the floor must be converted")
	}
}
