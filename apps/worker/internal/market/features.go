package market

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// features is what makes two listings comparable, read from the seller's
// title, brand and size and from the category of the search that found it.
type features struct {
	tokens   []string // sorted, unique, folded; title and brand words without product words
	identity []string // the tokens that name a product rather than describe any item
	brand    []string // sorted, unique, folded
	types    typeSet
	special  specialSet
	name     string   // the word in front of a shoe's model number, such as "kayano" in "Kayano 14"
	models   []string // sorted model numbers such as "14", "3060", "jordan4"
	variants []string // sorted model variants such as "pro", "max", "ti"
	platform []string // sorted game platforms
	collab   []string // sorted limited collaborations
	height   string   // "low", "mid" or "high" for sneakers
	grade    string   // trading card grade such as "psa10"
	volume   int      // millilitres, rounded
	capacity int      // gigabytes
	shoe     bool     // shoes, told by the title or by a shoe size
	leather  bool
	kids     bool
	vest     bool // a jacket without sleeves
	padded   bool // a down, quilted or winter jacket
	knit     bool // a knitted top, as opposed to sweat
	sweat    bool
	// unnumbered marks a product that only its number identifies, such as a
	// LEGO set, when the title does not carry one.
	unnumbered bool
}

type typeSet uint32

const (
	typeTop typeSet = 1 << iota
	typeTrousers
	typeShorts
	typeJacket
	typeTee
	typeShirt
	typeOutfit
	typeShoes
	typeHandbag
	typeWallet
	typeSmall
	typeDress
	typeUnderwear
	typeComputer
	typeWatch
	typeTablet
	typeAudio
	typePhone
	typeGraphicsCard
	typeConsole
	typeController
	typeGame
	typeLiquid // fragrances and everything else sold by volume
)

// exclusiveTypes change what is being sold even when other words match: a
// tracksuit is not a jacket, and a game is not the console it runs on.
const exclusiveTypes = typeOutfit | typeComputer | typeWallet | typeConsole | typeController | typeGame

const (
	clothingTypes = typeTop | typeTrousers | typeShorts | typeJacket | typeTee | typeShirt | typeOutfit | typeDress | typeUnderwear
	// everydayTypes are bought by brand and kind, often without a model name.
	everydayTypes = clothingTypes | typeShoes | typeSmall | typeHandbag
	leatherTypes  = typeTrousers | typeShorts | typeJacket | typeDress
	// numberedTypes come in generations written as a single digit.
	numberedTypes = typeGame | typeWatch | typeAudio | typePhone | typeTablet
	deviceTypes   = typePhone | typeTablet | typeWatch | typeAudio | typeComputer | typeConsole
)

type specialSet uint8

const (
	specialAccessory specialSet = 1 << iota // case, charger, strap
	specialEmpty                            // box or packaging only
	specialBroken                           // defective, for parts
	specialLot                              // several items for one price
	specialSample                           // miniature or tester instead of the full product
	specialLocked                           // network or account lock
	specialWanted                           // somebody wants to buy
)

// incomparable listings have no market price: every lot is different, and a
// wanted ad has no price at all.
const incomparable = specialLot | specialWanted

var typeWords = wordTable(map[typeSet]string{
	typeTop:          "hoodie hoody hoodies sweat sweatshirt sweatshirts sweater pull pullover pulli felpa felpe maglione maglioncino bluza camisola sudadera jersey jumper trui sueter malha mikina svetr sweter cardigan strickjacke strickpullover knitwear crewneck fleecejacke troja genser dolcevita rollkragenpullover sweatjacke kapuzenjacke",
	typeTrousers:     "pants pantalon pantalons pantalone pantaloni jogging joggings jogger joggers joggo hose hosen spodnie dresowe calcas trousers trackpants sweatpants broek leggings legging jeans jean denim chino chinos cargo cargos kalhoty dziny byxor pantalones dzinsy joggingbroek blugi",
	typeShorts:       "shorts short bermuda bermudas spodenki szorty calcoes kratasy shorty pantaloncini badehose boardshorts",
	typeJacket:       "jacket jackets jacke jacken veste blouson giacca giacche giubbotto giubbino kurtka casaco jaqueta chaqueta coat mantel manteau cappotto doudoune puffer parka windbreaker windrunner bodywarmer weste gilet vest bunda plaszcz piumino jas blazer trenchcoat kabat anorak daunenjacke geaca jacka giacchetto giacchetta",
	typeTee:          "tshirt tshirts tee tees maglietta maglia koszulka camiseta shirt tricot trikot maillot top tank longsleeve tricou triko tricko",
	typeShirt:        "hemd chemise camicia koszula camisa bluse blouse overhemd kosile skjorta polo polos poloshirt polohemd polera polokoszulka flanell",
	typeOutfit:       "ensemble tuta tracksuit trainingsanzug survetement anzug komplet dres suit chandal souprava trainingspak costume twinset trening",
	typeShoes:        "shoes shoe schuhe schuh chaussures chaussure baskets basket scarpe buty sapatilhas sapatos tenis sneaker sneakers trainers boots boot stiefel stiefeletten bottes bottines stivali stivaletti zapatillas zapatos boty tenisky schoenen skor sandals sandalen sandales sandali loafers heels pumps cleats adidasi",
	typeHandbag:      "bag bags tasche sac borsa borse torebka torba mala bolsa bolso handbag rucksack backpack kabelka plecak tas vaska tote geanta zaino",
	typeWallet:       "wallet geldborse portemonnaie portefeuille portafoglio portfel carteira cartera monedero pouch cardholder kartenhalter portacarte portecartes",
	typeSmall:        "socks sock socken chaussettes calzini skarpety skarpetki meias cap kappe casquette cappello czapka beanie mutze bonnet gurtel belt ceinture cintura pasek scarf schal echarpe sciarpa szalik gloves handschuhe gants tie krawatte cravate",
	typeDress:        "dress kleid robe vestito sukienka vestido skirt rock jupe gonna spodnica saia jurk saty rok klanning rochie",
	typeUnderwear:    "boxer boxers boxershorts slip slips bh bra soutien reggiseno stanik unterhose unterwasche lingerie bikini badeanzug maillots",
	typeComputer:     "pc pcs laptop laptops notebook computer computers komputer macbook imac ordinateur ordenador desktop tower rechner gamingpc chromebook thinkpad",
	typeWatch:        "watch watches uhr uhren montre orologio zegarek reloj relogio smartwatch horloge hodinky klocka ceas",
	typeTablet:       "ipad tablet tablette kindle",
	typeAudio:        "airpods earpods kopfhorer headphones headset earbuds ecouteurs cuffie auricolari sluchawki auriculares lautsprecher speaker",
	typePhone:        "iphone smartphone handy",
	typeGraphicsCard: "rtx gtx radeon geforce grafikkarte grafikkarten gpu",
	typeController:   "controller controllers controler manette manettes joycon joycons gamepad dualsense dualshock mando mandos kontroler kontrolery wiimote",
})

// Words that always describe the item itself.
var specialWords = wordTable(map[specialSet]string{
	specialAccessory: "case cases hulle handyhulle schutzhulle coque coques etui cover covers custodia capinha protector schutzfolie folie szklo panzerglas pellicola ladekabel charger ladegerat chargeur caricatore chargeurs cable kabel cavo ladowarka adapter strap armband bracelet holder halterung sleeve faceplate skin ovitek carcasa funda hoesje kryt obal pokrowiec skal husa display screen ecran schermo bildschirm wyswietlacz akku battery batterie batteria bateria backcover rahmen motherboard mainboard scocca chassis",
	specialEmpty:     "empty leer leere leerer vuoto vuota puste pusty pudelko karton verpackung originalverpackung packaging boite caixa vazia ovp",
	specialBroken:    "broken defekt defekte defekter defekten casse cassee rotto rotta hs uszkodzony uszkodzona uszkodzone ersatzteile bastler kaputt faulty spares repair untested damaged reparatur defect defectueux praskly prasknuty prasknute rozbity rozbite popekany popekane peknieta pekniety zbity zbita zbite roto avariado nefunkcni ricambi ricambio cracked",
	specialLot:       "lot lots lote lotto bundle paket paczka konvolut joblot stock restposten balik pakiet pack",
	specialSample:    "miniature miniatures miniatur sample samples probe proben echantillon echantillons tester mostra muestra probka",
	specialLocked:    "locked gesperrt gesperrtes simlock bloccato blocat zablokowany bloque bloquee bloqueado icloud",
})

var (
	// "with", "without" and "includes" make the words after them an extra of
	// the item: "iPhone 14 mit Hülle" is a phone.
	inclusionWords = wordSet("with mit avec con com met z ze inkl inklusive incl includes include including inclus inclusive incluye incluida incluso med cu w no without ohne sans senza sin sem bez zonder kein keine utan uden")
	insideWords    = wordSet("in im en dans nella w v na")
	emptyWords     = wordSet("empty leer leere leerer vuoto vuota puste pusty vide vides vacia vazia")
	onlyWords      = wordSet("only nur solo seulement alleen tylko")
	packWords      = wordSet("bundle pack paket pakiet paczka balik")
	negationWords  = wordSet("no not non without ohne kein keine nicht sans senza sin sem bez zonder pas never")
	// partWords only mean spare parts after "for" or "spare": "all original
	// parts" and "9 pezzi" do not.
	partWords     = wordSet("parts pezzi czesci onderdelen piezas pieces teile")
	partPrefixes  = wordSet("for spare per fur pour na voor para")
	batteryWords  = wordSet("akku battery batterie batteria bateria")
	unlockWords   = wordSet("unlocked clean off free frei removed debloque entsperrt sbloccato")
	wantedWords   = wordSet("suche cherche recherche szukam cerco cercasi busco procuro wtb wanted hledam caut gesucht gezocht")
	brokenPhrases = phraseList("fonctionne pas", "fonctionne plus", "marche pas", "marche plus", "en panne", "pour pieces", "non funziona", "non funzionante",
		"funktioniert nicht", "geht nicht", "not working", "doesn t work", "does not work", "no funciona", "nao funciona", "werkt niet", "nie dziala")
	// Offers that are not for sale at their price, or not at all.
	unsalePhrases = phraseList("ne pas acheter", "ne pas achete", "nicht kaufen", "non comprare", "no comprar", "do not buy", "don t buy", "not for sale")
	// devicePartWords are parts and accessories next to the name of a device.
	// On their own they are materials or furniture.
	devicePartWords = wordSet("vitre vitres verre verres trempe trempes vetro temperato glass glas panzerglas szklo protection protections protezione support supporto stand standfuss chassis scocche battrie battrerie batteries akkus kamera camera fotocamera magsafe lightning housse custodie hullen hoesjes telefoonhoesje handyhullen")
	letteredPhones  = wordSet("x xr xs se")
	forWords        = wordSet("for fur pour per para dla voor pro til")
	deviceWords     = wordSet("iphone ipad airpods samsung galaxy macbook pixel huawei xiaomi")
	consoleWords    = wordSet("konsole konsolen console consoles consola consolas konsola konsoli consolle")
	digitalWords    = wordSet("digitale digitaal cyfrowa numerique")
	gameWords       = wordSet("jeu jeux game games spiel spiele juego juegos gioco giochi gra gry jogo jogos hra hry joc spel")
	consoleNeutral  = wordSet("sony nintendo microsoft playstation disc disk disque disco lecteur laufwerk lettore digital digitale digitaal cyfrowa numerique edition slim pro oled lite tb gb go one series x s fat standard version bundle v1 v2 modell model konsola")
	fauxWords       = wordSet("faux fake kunst kunstleder kunstledermantel imitation imitat eco vegan vegane pu simili similicuir polipiel ecopelle finta synthetic synthetisch sztuczna")
	shoePartWords   = wordSet("lacets laces schnursenkel lacci cordones veters insoles semelles einlegesohlen solette plantillas inlegzolen")
	leatherWords    = wordSet("leder leather cuir pelle skora skory skorzana skorzany cuero couro kozeny piele lader echtleder lederjacke lederhose ledermantel lederweste lederrock leerjas lambskin lammleder suede wildleder daim")
	collabPhrases   = []string{"travis scott", "off white", "fragment", "sacai", "union la", "stussy", "a ma maniere", "kaws", "tom sachs", "supreme", "dior", "comme des garcons", "patta", "concepts", "ben jerry", "ben and jerry", "chunky dunky", "swarovski", "takashi murakami", "yayoi kusama", "nike sb", "undefeated", "aime leon dore", "jjjjound", "palace", "corteiz", "bad bunny", "pharrell", "wales bonner", "kith", "drake", "nocta"}
	collabTokens    = phraseList(collabPhrases...)
	fragranceWords  = wordSet("parfum perfume parfem profumo perfum perfumy edp edt cologne fragrance")
	romanNumerals   = map[string]string{"ii": "2", "iii": "3", "iv": "4", "v": "5", "vi": "6", "vii": "7", "viii": "8", "ix": "9", "xi": "11", "xii": "12"}
	numberedFamily  = map[string]string{"jordan": "jordan", "retro": "jordan", "force": "force"}
	sizeWords       = wordSet("size taille talla taglia tamanho grosse gr maat rozmiar storlek marime velikost eu uk us eur t w l m s x")
	vestWords       = wordSet("vest weste gilet bodywarmer waistcoat")
	paddedWords     = wordSet("puffer pufferjacke pufferweste puff doudoune doudounes piumino piumini winterjacke wintermantel quilted padded gesteppt gesteppte matelasse matelassee imbottito imbottita trapuntato puchowa puchowka zimowa")
	knitWords       = wordSet("knit knitted knitwear jumper cardigan strickpullover strickjacke strickpulli strickcardigan strick gestrickt zopfstrick zopfmuster zopfstrickpullover maglione maglioncino maille torsade torsadee cable trecce sueter svetr wollpullover wolle wool merino cashmere cachemire kaschmir")
	sweatWords      = wordSet("sweat sweatshirt sweatshirts hoodie hoody hoodies felpa felpe crewneck mikina fleece kapuzenpullover sweatjacke kapuzenjacke")
	// poloBrandNext follow "Polo" where it belongs to a brand or a motif.
	poloBrandNext   = wordSet("ralph rl lauren by sport bear the club assn jeans")
	platformAliases = []struct{ from, to string }{
		{" play station ", " playstation "}, {" playstation 1 ", " ps1 "}, {" playstation 2 ", " ps2 "}, {" playstation 3 ", " ps3 "},
		{" playstation 4 ", " ps4 "}, {" playstation 5 ", " ps5 "}, {" ps 1 ", " ps1 "}, {" ps 2 ", " ps2 "}, {" ps 3 ", " ps3 "},
		{" ps 4 ", " ps4 "}, {" ps 5 ", " ps5 "}, {" playstation4 ", " ps4 "}, {" playstation5 ", " ps5 "},
		{" switch 2 ", " switch2 "}, {" xbox one ", " xboxone "}, {" xbox 360 ", " xbox360 "}, {" xbox series x ", " xboxseriesx "}, {" xbox series s ", " xboxseriess "}, {" xbox series ", " xboxseries "},
		{" nintendo 3 ds ", " nintendo 3ds "}, {" game boy ", " gameboy "}, {" wii u ", " wiiu "},
		{" playstation portal ", " psportal "}, {" ps portal ", " psportal "}, {" ps5 portal ", " psportal "}, {" ps5 portable ", " psportal "},
		{" joy con ", " joycon "}, {" joy cons ", " joycons "},
	}
	platformWords = wordSet("ps1 ps2 ps3 ps4 ps5 psportal playstation psp psvita xbox xboxone xbox360 xboxseries xboxseriesx xboxseriess switch switch2 wii wiiu gamecube gameboy gba 3ds 2ds nds n64 dreamcast megadrive")
)

// genericWords describe an item without saying which product it is. A title
// made only of these, the brand and the kind of item, such as "Adidas trainers
// black size 8", can stand for a 5 EUR and a 150 EUR product alike.
var genericWords = wordSet(`
	the a an and or of in on to by is it for with from new used very good great like condition excellent perfect brand
	und oder der die das den dem ein eine von in im am zu mit ohne fur neu neue neuer neues neuwertig gut guter gute sehr top zustand super getragen nur wie
	et ou le la les un une de du des en au aux avec sans pour neuf neuve tres bon bonne etat porte portee jamais comme parfait
	e o il lo la i gli le un una di del della da in con senza per nuovo nuova nuovi ottimo ottime ottima condizioni buono buone usato usata mai come perfetto perfette
	y el la los las un una de del en con sin para nuevo nueva buen bueno muy estado usado como
	z i w na do bez dla nowy nowa nowe bardzo dobry dobra stan stanie jak idealny
	os as um uma com sem novo nova bom estado muito usado
	het een van met zonder voor nieuw nieuwe goed goede staat zeer
	men mens man women womens woman ladies lady unisex herren damen herr dame mann frau homme hommes femme femmes uomo donna hombre mujer homem mulher meski meska damski damska damskie meskie heren dames panske damske girls boys male female
	black white red blue green grey gray brown beige pink purple yellow orange navy cream silver gold khaki burgundy multicolor colour color dark light
	schwarz schwarze schwarzer weiss weisse weisser rot rote blau blaue grun grune grau graue braun braune rosa lila gelb gelbe dunkelblau hellblau bunt silber
	noir noire blanc blanche rouge bleu bleue vert verte gris grise marron rose violet violette jaune marine ecru bordeaux kaki creme clair fonce
	nero nera nere bianco bianca rosso rossa blu azzurro verde grigio grigia marrone viola giallo gialla arancione scuro chiaro
	negro negra blanco blanca rojo roja azul gris marron amarillo morado
	czarny czarna czarne bialy biala biale czerwony niebieski niebieska zielony szary szara brazowy rozowy granatowy bezowy
	preto preta branco vermelho cinzento castanho zwart zwarte wit witte rood blauw blauwe groen grijs
	size taille talla taglia tamanho grosse maat rozmiar storlek marime xs s m l xl xxl xxxl small medium large
	vintage retro y2k rare original authentic genuine style design fashion cute nice beautiful beau belle joli jolie schon schone bello bella lindo linda ladny piekny
	logo print brode broderie brodee embroidered bestickt ricamato ricamata bordado sleeve sleeves manches manche longues longue courtes courte manica maniche lunga corta corte lunghe
	cotton coton baumwolle cotone algodon bawelna laine wolle lana wool
	x s y sale promo offer price prix preis fast shipping versand livraison livre
	col rond round neck crew neckline zip zippe zipped half quarter capuche kapuze cappuccio capucha hooded collo girocollo cuello decote
	parfum perfume parfem profumo perfum perfumy eau toilette edp edt cologne fragrance duft spray
	apple unlocked factory sealed carrier sim debloque mint titanium natural health batterie battery capacity
	gamer gaming gamers setup tarjeta grafica graphics card carte graphique scheda video karta graficzna placa
	percent leather leder cuir pelle kunstleder similicuir echtes echt original originale
	gen generation set item items pcs pair paar paire paio
	zipper reissverschluss knit knitted strick gestrickt maille fit custom slim regular relaxed loose oversize oversized button up look
	classic classics classique classico klassik klassisch klassische klassischer klassiker preppy casual streetwear chic elegant elegante premium
	argent argente argentee argentes argentees argento argentato argentata plata plateado plateada srebrny srebrne zilver zilveren prata prateado silbern
	dore doree dores dorees dorato dorata oro dorado gouden zloty noirs noires blanches blancs grises bleues roses rouges vertes fuchsia fushia pinke rosane bordeaux turquoise
	raye rayee rayures righe stripe stripes striped streifen gestreift gestreifte gestreifter
`)

var kidsWords = wordSet("kids kid kinder kind enfant enfants bambino bambina bambini junior dzieciecy dzieciece dziecieca crianca boys girls baby babys bebe toddler ragazzo ragazza fille garcon youth nino nina jungen madchen infant neonato chlopiec dziewczynka")

var variantWords = wordSet("pro max plus mini ultra ti super lite fe slim oled digital se xt xtx gre")

// Compound nouns are one word in German, Dutch and the Nordic languages.
var typeSuffixes = []struct {
	suffix string
	types  typeSet
}{
	{"jacke", typeJacket}, {"mantel", typeJacket}, {"weste", typeJacket},
	{"pullover", typeTop}, {"pulli", typeTop}, {"hoodie", typeTop},
	{"hose", typeTrousers}, {"jeans", typeTrousers}, {"broek", typeTrousers},
	{"hemd", typeShirt}, {"bluse", typeShirt}, {"shirt", typeTee},
	{"kleid", typeDress}, {"rock", typeDress}, {"jurk", typeDress},
	{"schuhe", typeShoes}, {"stiefel", typeShoes}, {"schoenen", typeShoes},
	{"tasche", typeHandbag}, {"anzug", typeOutfit}, {"mutze", typeSmall}, {"socken", typeSmall},
}

var specialSuffixes = []struct {
	suffix  string
	special specialSet
}{
	{"hulle", specialAccessory}, {"hullen", specialAccessory}, {"hoesje", specialAccessory},
	{"folie", specialAccessory}, {"karton", specialEmpty}, {"kabel", specialAccessory},
}

var (
	kidsSizePattern = regexp.MustCompile(`\d+\s*(ans|jahre|years|anni|lat|anos|jaar|cm|mois|months|monate|mesi|miesi\w*|let|yrs|ar|ani|rok\w*|mesicu)\b`)
	volumePattern   = regexp.MustCompile(`\b(\d{1,4})(?:[.,]\d+)?\s*ml\b`)
	percentPattern  = regexp.MustCompile(`\b\d{1,3}\s*%`)
	ouncePattern    = regexp.MustCompile(`\b(\d{1,2}(?:[.,]\d+)?)\s*(?:fl\s*)?oz\b`)
	// "825 GB" and "2 To" are one word, or the number looks like a model.
	splitStorage    = regexp.MustCompile(`\b(\d{1,4}) (gb|go|tb)\b|\b([124]) (to)\b`)
	plusPattern     = regexp.MustCompile(`\s\+|\+\s*[a-z]`)
	storagePattern  = regexp.MustCompile(`\b(\d{1,4})\s*(gb|go|tb|to)\b`)
	gradePattern    = regexp.MustCompile(`\b(psa|bgs|cgc|sgc|pca|ace|ccc|beckett)\s*(\d{1,2}(?:[.,]5)?)\b`)
	bareSizePattern = regexp.MustCompile(`^(\d\d)(?:[.,]5)?$`)
	yearPattern     = regexp.MustCompile(`^(19|20)\d\d$`)
	capacityPattern = regexp.MustCompile(`^(32|64|128|256|512|1024)$`)
	// Numbers on clothing that are no model: "waist 33", "38R", "1950s", codes.
	garmentNumber = regexp.MustCompile(`^(\d{1,2}[a-z]?|\d{4}s|[a-z\d]{7,})$`)
	sizePattern   = regexp.MustCompile(`^(\d+(cm|mm|eur|eu|uk|us|l|xl|y|m|t)|[2-6]xs|x{1,3}l|w\d\d|l\d\d|w\d\dl\d\d|\d0s|y2k|\d+x\d+|\d+(gb|tb|go|to|mb|ram|k|w|ml|hz|mhz))$`)
)

// brandlessWords is the length from which a brand that repeats the title is none.
const brandlessWords = 4

func extractFeatures(listing Listing) features {
	title := fold(listing.Title)
	titleTokens := listingWords(listing)
	brandTokens := brandWords(listing.Brand)
	categories := parseCategories(listing.Categories)
	var result features
	isLego := slices.Contains(brandTokens, "lego") || slices.Contains(titleTokens, "lego")
	own := len(ownWords(titleTokens))
	for index, token := range titleTokens {
		if index < own {
			result.types |= titleType(titleTokens, index)
		}
		if index < own && len(token) >= 6 && typeWords[token] == 0 {
			for _, rule := range typeSuffixes {
				if strings.HasSuffix(token, rule.suffix) {
					result.types |= rule.types
				}
			}
		}
		if _, ok := kidsWords[token]; ok {
			result.kids = true
		}
		result.vest = result.vest || has(vestWords, token) || strings.HasSuffix(token, "weste")
		result.padded = result.padded || has(paddedWords, token) || strings.HasPrefix(token, "daunen") || strings.HasPrefix(token, "stepp")
		result.knit = result.knit || has(knitWords, token)
		result.sweat = result.sweat || has(sweatWords, token)
	}
	if result.knit && !result.padded && slices.Contains(titleTokens, "gilet") {
		// "Gilet torsadé" is a cardigan in French, not a waistcoat.
		result.types = result.types&^typeJacket | typeTop
		result.vest = false
	}
	result.special = findSpecials(titleTokens)
	if result.types&typeHandbag != 0 && result.types&typeWallet != 0 {
		result.types &^= typeHandbag // "Tasche Geldbörse" is the smaller of the two
	}
	result.addPlatform(titleTokens, categories, listing.PriceMinor >= FromEuros(gamePriceLimitEuros, listing.Currency))
	// A "set" of clothes is an outfit; a LEGO or console set is not.
	if !isLego && len(result.platform) == 0 && result.types&deviceTypes == 0 && slices.Index(titleTokens, "set") > 0 {
		result.types |= typeOutfit
	}
	result.addMeasures(title, titleTokens, listing.Size)

	// The brand field can carry a model such as "Apple iPhone 14". Sellers pick
	// it from a list and get it wrong, so the title wins when it names one.
	titleTokens = withoutSize(titleTokens, listing.Size)
	result.addModels(ownWords(titleTokens))
	result.name = modelName(titleTokens, brandTokens, result.types)
	if len(result.models) == 0 && result.types&typeGame == 0 {
		result.addModels(brandTokens)
	}
	if result.types&typeGame != 0 || len(titleTokens) >= brandlessWords && len(result.models) == 0 && fold(listing.Brand) == title {
		// Vinted fills the brand of a game, or of an unknown one, with the
		// title. A short title may just be the name of the brand.
		brandTokens = nil
	}
	folded := " " + strings.Join(titleTokens, " ") + " "
	for _, phrase := range collabTokens {
		if strings.Contains(folded, phrase) && !strings.Contains(" "+strings.Join(brandTokens, " ")+" ", phrase) {
			result.collab = append(result.collab, phrase)
		}
	}
	if result.types&typeConsole != 0 {
		result.models = nil // its platform names it; numbers are part codes
	}
	result.unnumbered = isLego && !slices.ContainsFunc(result.models, func(model string) bool { return len(model) >= 4 })

	// Product words are already compared by type, across languages. Leaving
	// "felpa" and "hoodie" in the text would count one product as different.
	words := slices.Clone(brandTokens)
	for _, token := range titleTokens {
		if typeWords[token] != 0 || specialWords[token] != 0 {
			continue
		}
		words = append(words, token)
		if !has(genericWords, token) && !has(kidsWords, token) && !has(platformWords, token) && !has(variantWords, token) &&
			!has(gameWords, token) && !has(sizeWords, token) && !slices.Contains(brandTokens, token) && !sizePattern.MatchString(token) &&
			!yearPattern.MatchString(token) && len(token) > 1 && !(result.types&clothingTypes != 0 && garmentNumber.MatchString(token) && token[0] <= '9') {
			result.identity = append(result.identity, token)
		}
	}
	result.tokens = sortedUnique(words)
	result.identity = sortedUnique(result.identity)
	result.brand = sortedUnique(brandTokens)
	result.models = sortedUnique(result.models)
	result.variants = sortedUnique(result.variants)
	return result
}

// titleType returns the kind of item one title word names. "Polo" is a shirt
// in "Lacoste Polo", but not in "Polo Ralph Lauren Jacke" or "Polo Bear".
func titleType(tokens []string, index int) typeSet {
	next := ""
	if index+1 < len(tokens) {
		next = tokens[index+1]
	}
	switch {
	case tokens[index] == "shirt" && index > 0 && tokens[index-1] == "polo":
		return typeShirt
	case tokens[index] != "polo":
		return typeWords[tokens[index]]
	case next == "shirt":
		return typeShirt
	case has(poloBrandNext, next) || index > 0 && tokens[index-1] == "marco":
		return 0
	}
	// "Ralph Lauren Polo Pullover" is a pullover.
	for position, token := range tokens {
		if position != index && typeWords[token]&^(typeTee|typeShirt) != 0 {
			return 0
		}
	}
	return typeShirt
}

// brandWords splits a brand. Sellers file the same Jordans under Nike, Jordan,
// Nike Air and "Nike x Travis Scott", so all of these are Nike.
func brandWords(brand string) []string {
	words := tokenize(brand)
	if slices.Contains(words, "nike") || slices.Contains(words, "jordan") {
		return []string{"nike"}
	}
	return words
}

// playAliases are short for the console, but only where the brand says so.
var playAliases = strings.NewReplacer(" play 5 ", " ps5 ", " play5 ", " ps5 ", " play 4 ", " ps4 ", " play4 ", " ps4 ")

func listingWords(listing Listing) []string {
	words := titleWords(fold(listing.Title))
	if brand := tokenize(listing.Brand); slices.Contains(brand, "playstation") || slices.Contains(brand, "sony") {
		words = strings.Fields(playAliases.Replace(" " + strings.Join(words, " ") + " "))
	}
	return words
}

// titleWords splits a folded title and joins what sellers write in two words.
func titleWords(title string) []string {
	title = volumePattern.ReplaceAllString(title, " ")
	title = ouncePattern.ReplaceAllString(title, " ")
	title = percentPattern.ReplaceAllString(title, " percent ")
	// "PS5 + 2 games" is a console with games. The plus of "S20+" is not.
	title = plusPattern.ReplaceAllStringFunc(title, func(match string) string { return strings.Replace(match, "+", " with ", 1) })
	joined := " " + strings.Join(tokenize(title), " ") + " "
	joined = splitStorage.ReplaceAllString(joined, "$1$3$2$4")
	for _, alias := range platformAliases {
		joined = strings.ReplaceAll(joined, alias.from, alias.to)
	}
	// A style that sellers put on everything from T-shirts to coats.
	joined = strings.ReplaceAll(joined, " old money ", " ")
	return strings.Fields(joined)
}

// findSpecials decides what a listing is apart from its product: a phone, or
// only its case, its box or a broken one.
func findSpecials(tokens []string) specialSet {
	var special specialSet
	storage := storagePattern.MatchString(strings.Join(tokens, " "))
	inclusion := -10
	emptied := slices.ContainsFunc(tokens, func(token string) bool { return has(emptyWords, token) })
	joined := " " + strings.Join(tokens, " ") + " "
	names := func(phrase string) bool { return strings.Contains(joined, phrase) }
	if slices.ContainsFunc(brokenPhrases, names) {
		special |= specialBroken
	}
	// "Ich möchte eine PS5 kaufen" wants one; a seller writes "verkaufen".
	if slices.ContainsFunc(unsalePhrases, names) || names(" mochte ") && names(" kaufen ") {
		special |= specialWanted
	}
	device := slices.ContainsFunc(tokens, func(token string) bool { return has(deviceWords, token) || has(platformWords, token) })
	for index, token := range tokens {
		previous := ""
		if index > 0 {
			previous = tokens[index-1]
		}
		if index < 2 && has(wantedWords, token) {
			special |= specialWanted
		}
		if index > 0 && has(partWords, token) && has(partPrefixes, previous) {
			special |= specialBroken
		}
		// "Magnetring für iPhone 14" is not a phone.
		if index > 1 && has(deviceWords, token) && (has(forWords, previous) || index > 2 && has(forWords, tokens[index-2])) {
			special |= specialAccessory
		}
		if index > 0 && has(inclusionWords, token) {
			inclusion = index
		}
		kind := specialWords[token]
		if token == "box" && (has(onlyWords, previous) || index+1 < len(tokens) && has(onlyWords, tokens[index+1])) {
			kind = specialEmpty
		}
		// "OVP" after the item and "en boite" say that it is complete.
		if kind&specialEmpty != 0 && index > 0 && !emptied && !has(onlyWords, previous) &&
			(token == "ovp" || index > 1 && (has(insideWords, previous) || has(insideWords, tokens[index-2]))) {
			kind &^= specialEmpty
		}
		if device && has(devicePartWords, token) {
			kind |= specialAccessory
		}
		// "Lacets New Balance 530" is no pair of shoes, which come with laces.
		if index < 3 && has(shoePartWords, token) {
			kind |= specialAccessory
		}
		if kind == 0 && len(token) >= 6 {
			for _, rule := range specialSuffixes {
				if strings.HasSuffix(token, rule.suffix) {
					kind |= rule.special
				}
			}
		}
		if kind&(specialAccessory|specialEmpty) != 0 {
			// Extras listed after the item, and the battery health of a phone.
			if index-inclusion <= 6 || has(batteryWords, token) && (storage || describesBattery(tokens, index)) {
				kind &^= specialAccessory | specialEmpty
			}
		}
		if kind&specialBroken != 0 && has(negationWords, previous) {
			kind &^= specialBroken
		}
		if kind&specialLocked != 0 && (has(negationWords, previous) || slices.ContainsFunc(tokens, func(word string) bool { return has(unlockWords, word) })) {
			kind &^= specialLocked
		}
		special |= kind
	}
	return special
}

// ownWords cuts what comes with a device off its title: the controller of "PS5
// with controller" is no item of its own, and "GTA 6" is no model of a console.
func ownWords(tokens []string) []string {
	device := false
	for index, token := range tokens {
		if index > 0 && device && has(inclusionWords, token) {
			return tokens[:index]
		}
		device = device || has(platformWords, token) || typeWords[token]&deviceTypes != 0
	}
	return tokens
}

// isBatteryHealth recognises the 87 in "Akku 87".
func isBatteryHealth(tokens []string, index int) bool {
	value, err := strconv.Atoi(tokens[index])
	return err == nil && value >= 60 && value <= 100 &&
		slices.ContainsFunc(tokens[max(0, index-2):min(len(tokens), index+3)], func(token string) bool { return has(batteryWords, token) })
}

func describesBattery(tokens []string, index int) bool {
	for _, token := range tokens[max(0, index-2):min(len(tokens), index+4)] {
		switch token {
		case "percent", "health", "gesundheit", "sante", "salute", "kapazitat", "zustand", "neu", "new", "neuve", "nuova", "capacity":
			return true
		}
		if value, err := strconv.Atoi(token); err == nil && value >= 60 && value <= 100 {
			return true
		}
	}
	return false
}

// gamePriceLimitEuros is more than a game costs. Above it, a title that names a
// platform and no game is a console, in whatever words it is praised.
const gamePriceLimitEuros = 250

// addPlatform tells consoles, controllers and games apart. All three name the
// same platform, and most games never say that they are one.
func (f *features) addPlatform(tokens []string, categories []int, tooDearForGame bool) {
	for _, token := range tokens {
		if has(platformWords, token) {
			f.platform = append(f.platform, token)
		}
	}
	f.platform = sortedUnique(f.platform)
	handheld := slices.Contains(f.platform, "psportal")
	if handheld {
		f.platform = []string{"psportal"} // "PlayStation Portal for PS5"
	}
	switch {
	case allWithin(categories, categoryGames):
		f.types = typeGame
		return
	case allWithin(categories, categoryControllers):
		f.types = typeController
		return
	case allWithin(categories, categoryConsoles):
		f.types = typeConsole
		return
	}
	if len(f.platform) == 0 || f.types&(typeController|typeAudio|typeComputer) != 0 || f.special&specialAccessory != 0 {
		return
	}
	// Clothing with a console on it stays clothing.
	if f.types&clothingTypes != 0 && !slices.ContainsFunc(tokens, func(token string) bool { return has(gameWords, token) }) {
		return
	}
	console, game, unexplained := false, false, 0
	included := false
	for _, token := range tokens {
		included = included || has(inclusionWords, token)
		switch {
		case has(consoleWords, token):
			console = true
		case has(gameWords, token):
			game = game || !included // "PS5 mit 2 Spielen" is a console
		case !included && !has(platformWords, token) && !has(consoleNeutral, token) && !has(genericWords, token) &&
			!has(variantWords, token) && !sizePattern.MatchString(token) && !capacityPattern.MatchString(token) && specialWords[token] == 0:
			unexplained++
		}
	}
	// "Disc drive for PS5" is a part, "Console PS5" is not.
	if !console && !game && !handheld && forPlatform(tokens) {
		f.special |= specialAccessory
		return
	}
	if game || !console && unexplained > 0 && !tooDearForGame && !handheld {
		f.types = typeGame
	} else {
		f.types = typeConsole
		// A console sold as a "bundle" is still one console with extras.
		if !slices.ContainsFunc(tokens, func(token string) bool { return specialWords[token] == specialLot && !has(packWords, token) }) {
			f.special &^= specialLot
		}
	}
}

// forPlatform reports whether the first platform a title names is only what
// the item is made for.
func forPlatform(tokens []string) bool {
	index := slices.IndexFunc(tokens, func(token string) bool { return has(platformWords, token) })
	return index > 1 && has(forWords, tokens[index-1])
}

// addMeasures reads the properties that change the price of one product.
func (f *features) addMeasures(title string, tokens []string, size string) {
	size = fold(size)
	if kidsSizePattern.MatchString(size) {
		f.kids = true
	}
	// Shoe sizes come without a unit; clothing in small numbers is a waist.
	if found := bareSizePattern.FindStringSubmatch(strings.TrimSpace(size)); found != nil && f.types&clothingTypes == 0 {
		value, _ := strconv.Atoi(found[1])
		if value >= 16 && value <= 34 {
			f.kids = true
		}
		f.shoe = f.types == 0 && value >= 16 && value <= 50
	}
	if found := volumePattern.FindStringSubmatch(title + " " + size); found != nil {
		value, _ := strconv.Atoi(found[1])
		f.volume = max(5, (value+5)/10*10)
	} else if found := ouncePattern.FindStringSubmatch(title + " " + size); found != nil {
		value, _ := strconv.ParseFloat(strings.Replace(found[1], ",", ".", 1), 64)
		f.volume = max(5, int(value*29.57+5)/10*10)
	}
	if f.volume > 0 {
		f.types |= typeLiquid
	}
	for _, found := range storagePattern.FindAllStringSubmatch(title, -1) {
		value, _ := strconv.Atoi(found[1])
		if found[2] == "tb" || found[2] == "to" {
			value *= 1024
		}
		f.capacity = max(f.capacity, value)
	}
	if found := gradePattern.FindStringSubmatch(title); found != nil {
		f.grade = found[1] + strings.Replace(found[2], ",", ".", 1)
	}
	faux := false
	for _, token := range tokens {
		f.leather = f.leather || has(leatherWords, token)
		faux = faux || has(fauxWords, token)
		if has(fragranceWords, token) {
			f.types |= typeLiquid
		}
		switch token {
		case "low", "mid", "high":
			f.height = token
		}
	}
	f.leather = f.leather && !faux
	f.shoe = f.shoe && f.types == 0 || f.types == typeShoes
}

// withoutSize drops the size from a title, so "Jordan 1 Größe 42" and "Jordan 1
// 42" do not look like a model 42.
func withoutSize(tokens []string, size string) []string {
	sizeTokens := tokenize(size)
	kept := make([]string, 0, len(tokens))
	for index, token := range tokens {
		if token[0] >= '0' && token[0] <= '9' && len(token) == 2 &&
			(slices.Contains(sizeTokens, token) || index > 0 && len(tokens[index-1]) > 1 && has(sizeWords, tokens[index-1])) {
			continue
		}
		kept = append(kept, token)
	}
	return kept
}

func (f *features) addModels(tokens []string) {
	for index, token := range tokens {
		if has(platformWords, token) {
			continue
		}
		// The iPad Air is a model; "Air" on a shoe is a brand word.
		if has(variantWords, token) || token == "air" && f.types&(typeTablet|typeComputer) != 0 {
			f.variants = append(f.variants, token)
		} else if has(digitalWords, token) {
			f.variants = append(f.variants, "digital")
		}
		previous := ""
		if index > 0 {
			previous = tokens[index-1]
		}
		if family, ok := numberedFamily[previous]; ok {
			number := token
			if roman, ok := romanNumerals[token]; ok {
				number = roman
			}
			if value, err := strconv.Atoi(number); err == nil && value <= 23 {
				f.models = append(f.models, family+number)
				continue
			}
		}
		if previous == "iphone" && has(letteredPhones, token) {
			f.models = append(f.models, previous+token)
			continue
		}
		if f.types&clothingTypes != 0 && garmentNumber.MatchString(token) {
			continue
		}
		if isModelNumber(token) && !isBatteryHealth(tokens, index) {
			f.models = append(f.models, token)
		} else if f.types&numberedTypes != 0 && len(token) == 1 && token[0] >= '1' && token[0] <= '9' &&
			previous != "" && !has(sizeWords, previous) {
			f.models = append(f.models, token)
		}
	}
}

// modelName returns the word that a shoe's model number belongs to. "Gel Kayano
// 14" and "Gel Trabuco 14" share everything but this word.
func modelName(tokens, brand []string, types typeSet) string {
	if types&^typeShoes != 0 {
		return ""
	}
	for index, token := range tokens {
		if index == 0 || !isModelNumber(token) {
			continue
		}
		name := tokens[index-1]
		if len(name) < 4 || strings.IndexFunc(name, unicode.IsDigit) >= 0 || typeWords[name] != 0 || has(genericWords, name) ||
			has(sizeWords, name) || has(kidsWords, name) || slices.Contains(brand, name) {
			return ""
		}
		return name
	}
	return ""
}

// sameName accepts typing errors such as "Kaynao" for "Kayano".
func sameName(a, b string) bool {
	return a == "" || b == "" || a == b || editDistance(a, b) <= 2
}

func editDistance(a, b string) int {
	row := make([]int, len(b)+1)
	for index := range row {
		row[index] = index
	}
	for i := 1; i <= len(a); i++ {
		diagonal := row[0]
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := diagonal
			if a[i-1] != b[j-1] {
				cost++
			}
			diagonal = row[j]
			row[j] = min(cost, row[j]+1, row[j-1]+1)
		}
	}
	return row[len(b)]
}

// isModelNumber reports whether a word identifies a product generation, as in
// "iPhone 14" or "RTX 3060", rather than a year, size or capacity.
func isModelNumber(token string) bool {
	return len(token) >= 2 && strings.IndexFunc(token, unicode.IsDigit) >= 0 &&
		!yearPattern.MatchString(token) && !capacityPattern.MatchString(token) && !sizePattern.MatchString(token)
}

// comparable rejects pairs whose prices say nothing about each other, however
// similar their titles look: a phone and its case, a jacket and trousers.
func (f *features) comparable(other *features) bool {
	if f.special != other.special || f.kids != other.kids || f.volume != other.volume || f.grade != other.grade ||
		!slices.Equal(f.collab, other.collab) {
		return false
	}
	if f.capacity > 0 && other.capacity > 0 && f.capacity != other.capacity || f.height != "" && other.height != "" && f.height != other.height {
		return false
	}
	if f.leather != other.leather && (f.types|other.types)&leatherTypes != 0 {
		return false
	}
	if (f.vest != other.vest || f.padded != other.padded) && f.types&other.types&typeJacket != 0 {
		return false
	}
	// "Baskets Kayano 14" and "Kayano 14" are the same shoe. The shared model
	// number says what the shorter title leaves out.
	shoeByModel := f.types|other.types == typeShoes && intersects(f.models, other.models)
	if f.types != other.types && !shoeByModel {
		if f.types&other.types == 0 || (f.types^other.types)&exclusiveTypes != 0 {
			return false
		}
	}
	if len(f.platform) > 0 && len(other.platform) > 0 && !intersects(f.platform, other.platform) {
		return false
	}
	if f.types&typeConsole != 0 && !slices.Equal(f.variants, other.variants) {
		return false
	}
	if len(f.models) > 0 || len(other.models) > 0 {
		if len(f.models) > 0 && !intersects(f.models, other.models) {
			return false
		}
		// "iPhone" may be any generation, and a listing naming many models is
		// a computer or a bundle rather than one of its parts.
		if len(f.models) == 0 || len(other.models) > len(f.models)+1 || len(f.models) > len(other.models)+1 {
			return false
		}
		if !slices.Equal(f.variants, other.variants) {
			return false
		}
	}
	return brandsMatch(f.brand, other.brand)
}

// identifiable reports whether the listing says which product it is. "Adidas
// trainers" does not, and nothing similar can tell what it is worth.
func (f *features) identifiable() bool {
	// A miniature is compared with miniatures only, so it can have a price.
	if f.unnumbered || f.special&^specialSample != 0 {
		return false
	}
	if f.types&typeConsole != 0 {
		return len(f.platform) > 0
	}
	// The size of a bottle decides its price, so it must be known.
	if f.types&typeLiquid != 0 && f.volume == 0 {
		return false
	}
	// "Gaming PC" is any computer; only its parts or model tell the price.
	if f.types&(typeComputer|typeGraphicsCard) != 0 {
		return len(f.models) > 0
	}
	return len(f.identity) > 0 || len(f.models) > 0
}

// sameProduct reports whether two comparable listings name the same product
// and not just the same kind of item from one brand.
func (f *features) sameProduct(other *features, weight func(string) float64) bool {
	if f.types&typeConsole != 0 {
		return slices.Equal(f.platform, other.platform)
	}
	if !slices.Equal(f.models, other.models) || !sameName(f.name, other.name) {
		return false
	}
	// The same motif costs more on a knitted pullover than on a sweatshirt.
	if f.types&other.types&typeTop != 0 && (f.knit && !f.sweat && other.sweat && !other.knit || f.sweat && !f.knit && other.knit && !other.sweat) {
		return false
	}
	if len(f.models) > 0 && f.types&(typePhone|typeTablet|typeGraphicsCard) != 0 {
		return true
	}
	own, theirs, shared := 0.0, 0.0, 0.0
	for _, token := range f.identity {
		value := weight(token)
		own += value
		if slices.Contains(other.identity, token) {
			shared += value
		}
	}
	for _, token := range other.identity {
		theirs += weight(token)
	}
	if len(f.identity) == 0 {
		return len(f.models) > 0 && len(other.identity) == 0
	}
	return shared >= sameProductShare*own && shared >= sameProductShareOther*theirs
}

// sameShoe reports whether two comparable listings are the same model of shoe.
// Its number and name settle that; the rest of a title is the color, the
// material or praise, in many languages.
func (f *features) sameShoe(other *features) bool {
	return f.shoe && other.shoe && len(f.models) > 0 && slices.Equal(f.models, other.models) &&
		(numberNamesShoe(f.models) || f.name != "" && other.name != "" && sameName(f.name, other.name))
}

// numberNamesShoe reports whether a model number says enough without a name.
// A brand has one 530 or 2002R, but a 14 in several series. Jordans and Air
// Force carry one number for editions of very different value.
func numberNamesShoe(models []string) bool {
	return slices.ContainsFunc(models, func(model string) bool {
		return len(model) >= 3 && !strings.HasPrefix(model, "jordan") && !strings.HasPrefix(model, "force")
	})
}

// brandsMatch accepts the same brand and its sub-labels, such as Ralph Lauren
// and Polo Ralph Lauren, or Apple and "Apple iPhone 14".
func brandsMatch(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	for _, token := range a {
		if !slices.Contains(b, token) {
			return false
		}
	}
	return true
}

func tokenize(text string) []string {
	return strings.FieldsFunc(fold(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

var foldReplacer = strings.NewReplacer("ł", "l", "ø", "o", "æ", "ae", "ß", "ss", "đ", "d", "ı", "i",
	"t-shirt", "tshirt", "t shirt", "tshirt", "’", "", "'", "")

// fold lowercases text and removes accents, so "Größe" and "grosse" compare
// the way sellers mix them.
func fold(text string) string {
	lowered := foldReplacer.Replace(strings.ToLower(text))
	ascii := true
	for index := 0; index < len(lowered); index++ {
		if lowered[index] >= 0x80 {
			ascii = false
			break
		}
	}
	if ascii {
		return lowered
	}
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFKD.String(lowered))
}

func sortedUnique(values []string) []string {
	slices.Sort(values)
	return slices.Compact(values)
}

func has(set map[string]struct{}, word string) bool {
	_, ok := set[word]
	return ok
}

func intersects(a, b []string) bool {
	for _, value := range a {
		if slices.Contains(b, value) {
			return true
		}
	}
	return false
}

func wordTable[K typeSet | specialSet](groups map[K]string) map[string]K {
	table := make(map[string]K)
	for kind, words := range groups {
		for _, word := range strings.Fields(words) {
			table[word] |= kind
		}
	}
	return table
}

func wordSet(words string) map[string]struct{} {
	set := make(map[string]struct{})
	for _, word := range strings.Fields(words) {
		set[word] = struct{}{}
	}
	return set
}
