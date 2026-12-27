// Package market estimates what comparable Vinted listings currently cost.
//
// It works on listings the worker has already fetched and never makes a
// request. Every number describes asking prices, not completed sales.
package market

import "strings"

// Condition is a language-independent item condition. Higher is better.
type Condition uint8

const (
	ConditionUnknown Condition = iota
	ConditionSatisfactory
	ConditionGood
	ConditionVeryGood
	ConditionNewWithoutTags
	ConditionNewWithTags
)

// conditionNames lists Vinted's labels per market, already folded. The catalog
// answers in the language of the anonymous session, which is not always the
// language of the requested region, so all languages share one table.
var conditionNames = map[string]Condition{}

func init() {
	for condition, names := range map[Condition][]string{
		ConditionNewWithTags: {
			"New with tags", "Neu, mit Etikett", "Neu mit Etikett", "Neuf avec étiquette", "Nuovo con cartellino",
			"Nuevo con etiquetas", "Nieuw met prijskaartje", "Nowy z metką", "Novo com etiquetas",
			"Nový s visačkou", "Ny med prislapp", "Ny med prismærke", "Nou cu etichetă", "Új, címkével", "Új címkével",
			"Uusi, hintalappu kiinni", "Nauja su etiketėmis", "Nov s visačkou", "Novo s etiketom",
		},
		ConditionNewWithoutTags: {
			"New without tags", "Neu, ohne Etikett", "Neu ohne Etikett", "Neuf sans étiquette", "Nuovo senza cartellino",
			"Nuevo sin etiquetas", "Nieuw zonder prijskaartje", "Nowy bez metki", "Novo sem etiquetas",
			"Nový bez visačky", "Ny utan prislapp", "Ny uden prismærke", "Nou fără etichetă", "Új, címke nélkül", "Új címke nélkül",
			"Uusi ilman hintalappua", "Nauja be etikečių", "Novo bez etikete",
		},
		ConditionVeryGood: {
			"Very good", "Sehr gut", "Très bon état", "Ottime", "Ottime condizioni", "Muy bueno", "Heel goed", "Bardzo dobry",
			"Muito bom", "Velmi dobrý", "Mycket bra", "Meget god", "Foarte bună", "Foarte bun", "Nagyon jó",
			"Erittäin hyvä", "Labai gera", "Veľmi dobrý", "Vrlo dobro",
		},
		ConditionGood: {
			"Good", "Gut", "Bon état", "Buone", "Buone condizioni", "Bueno", "Goed", "Dobry", "Bom", "Dobrý", "Bra", "God",
			"Bună", "Bun", "Jó", "Hyvä", "Gera", "Dobro",
		},
		ConditionSatisfactory: {
			"Satisfactory", "Zufriedenstellend", "Satisfaisant", "Discrete", "Discrete condizioni", "Satisfactorio",
			"Redelijk", "Voldoende", "Zadowalający", "Satisfatório", "Uspokojivý", "Tillfredsställande", "Tilfredsstillende",
			"Satisfăcătoare", "Satisfăcător", "Megfelelő", "Tyydyttävä", "Patenkinama",
		},
	} {
		for _, name := range names {
			conditionNames[fold(name)] = condition
		}
	}
}

// ParseCondition maps a Vinted label in any supported language.
func ParseCondition(label string) Condition {
	return conditionNames[fold(strings.TrimSpace(label))]
}

// conditionLogFactor is the typical log-price difference to "very good" for the
// same kind of item. The values are medians over ~2,500 pairs of same-brand,
// same-type listings from production data, rounded and slightly shrunk.
var conditionLogFactor = [...]float64{
	ConditionUnknown:        0,
	ConditionSatisfactory:   -0.60,
	ConditionGood:           -0.30,
	ConditionVeryGood:       0,
	ConditionNewWithoutTags: 0.28,
	ConditionNewWithTags:    0.43,
}

// electronicsLogFactor is the same for electronics. A used console or phone
// does what a new one does, so its condition moves the price far less than that
// of shoes or clothing. The values come from consoles and phones.
var electronicsLogFactor = [...]float64{
	ConditionUnknown:        0,
	ConditionSatisfactory:   -0.30,
	ConditionGood:           -0.17,
	ConditionVeryGood:       0,
	ConditionNewWithoutTags: 0.06,
	ConditionNewWithTags:    0.14,
}

const electronicTypes = typePhone | typeTablet | typeComputer | typeGraphicsCard | typeConsole | typeController

// conditionAdjustment converts a comparable's price to the item's condition.
func conditionAdjustment(types typeSet, item, comparable Condition) float64 {
	if item == ConditionUnknown || comparable == ConditionUnknown {
		return 0
	}
	if types&electronicTypes != 0 {
		return electronicsLogFactor[item] - electronicsLogFactor[comparable]
	}
	return conditionLogFactor[item] - conditionLogFactor[comparable]
}
