package wiki

import (
	"regexp"
	"strings"
)

// Classify infers a node type from the Wikidata short description and the
// page categories. It is a heuristic used only for colouring the
// constellation: anything unrecognised becomes TypeOther.
//
// Categories are curated and therefore the strongest evidence (+2 each,
// first matching rule only); the short description follows (+2); a life-span
// in the description is a strong person signal. Ties resolve by typeOrder.
func Classify(description string, categories []string) string {
	desc := strings.ToLower(description)
	score := map[string]int{}
	bump := func(t string) { score[t] += 2 }

	if desc != "" {
		if lifespanRe.MatchString(description) {
			bump(TypePerson)
		}
		if t := firstMatch(descRules, desc); t != "" {
			bump(t)
		}
	}
	for _, c := range categories {
		c = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(c), "category:")))
		if c == "" {
			continue
		}
		if t := firstMatch(catRules, c); t != "" {
			if t == TypeWork && strings.Contains(c, " by ") {
				continue // "Songs written by X" lives on a person's page
			}
			bump(t)
		}
	}

	best, bestScore := TypeOther, 0
	for _, t := range typeOrder {
		if score[t] > bestScore {
			best, bestScore = t, score[t]
		}
	}
	return best
}

// typeOrder is also the tie-breaking priority.
var typeOrder = []string{
	TypePerson, TypeTime, TypeBeing, TypeWork, TypeEvent, TypePlace, TypeOrg, TypeThing, TypeConcept,
}

var lifespanRe = regexp.MustCompile(`\b(1[0-9]{3}|20[0-9]{2})\s*[–—-]\s*(1[0-9]{3}|20[0-9]{2})\b|\b(born|b\.)\s+(c\.\s*)?(1[0-9]{3}|20[0-9]{2})`)

// ordered rules: first match wins within each table
var descRules = []rule{
	{TypePerson, wb(`politician|statesman|stateswoman|diplomat|physicist|chemist|biologist|mathematician|astronomer|geologist|physician|surgeon|engineer|architect|inventor|scientist|researcher|professor|academic|scholar|lawyer|jurist|judge|economist|historian|philosopher|psychologist|sociologist|anthropologist|linguist|theologian|writer|author|novelist|poet|playwright|screenwriter|essayist|journalist|reporter|editor|publisher|painter|artist|sculptor|photographer|illustrator|animator|composer|musician|singer|songwriter|rapper|conductor|dancer|choreographer|actor|actress|comedian|filmmaker|director|producer|footballer|football player|cricketer|basketball player|tennis player|golfer|swimmer|athlete|boxer|wrestler|racing driver|cyclist|baseball player|chess player|coach|entrepreneur|businessman|businesswoman|businessperson|merchant|banker|philanthropist|activist|revolutionary|monarch|king|queen|emperor|empress|prince|princess|duke|duchess|nobleman|noblewoman|aristocrat|pope|bishop|archbishop|cardinal|priest|monk|nun|saint|preacher|rabbi|imam|guru|presenter|model|youtuber|chef|farmer|soldier|sailor|pirate|spy|assassin|criminal|gangster|dictator|president|prime minister|chancellor|mayor|governor|senator|minister|ambassador|regent|pharaoh|tsar|kaiser|sultan|caliph|warlord|chieftain|astronaut|cosmonaut|pilot|explorer|nurse|veterinarian|dentist|librarian|curator|translator|cartographer|designer|computer scientist|programmer|statistician|accountant|detective|missionary|socialite|jockey|referee|commentator|broadcaster|personality|celebrity|founder|co-founder|commander|admiral|colonel|captain|knight|samurai|viking|consul|elector|baron|viscount|marquess|earl|lord|lady|peer|royalty|czar|shah|khan|emir|sheikh|raja|maharaja|lama|abbess|abbot|mystic|yogi|swami|mufti|mullah|martyr|apostle|disciple|prophet|patriarch|matriarch|chief`)},
	{TypeWork, regexp.MustCompile(`\b(1[0-9]{3}|20[0-9]{2})\s+(film|album|novel|song|single|video game|tv series|television series|book|ep|mixtape|painting|anime|manga|board game|card game|opera|play|musical|film series|short film|documentary|miniseries|web series|comic|graphic novel|studio album|live album|compilation album|extended play|sculpture|photograph|poem|novella|short story|essay|treatise|software|programming language|operating system|screenplay|ballet|textbook|handbook|manual|guide|atlas|commercial|music video|light novel|visual novel)\b|\b(film|album|novel|song|video game|series|painting|sculpture|opera|musical|game|book|episode|franchise|work)\s+by\b`)},
	{TypeBeing, wb(`species of|genus of|family of|subspecies of|species|genus|fungus|fungi|plant|tree|bacterium|bacteria|virus|bird|mammal|reptile|fish|insect|orchid|flowering plant|shrub|herb|moth|beetle|spider|crab|snail|slug|amphibian|frog|lizard|snake|whale|dolphin|shark|octopus|squid|jellyfish|coral|algae|lichen|moss|fern|palm|grass|taxon|flower|vine|succulent|cactus|parasite|nematode|earthworm|leech|mollusc|mollusk|crustacean|arthropod|arachnid|scorpion|dragonfly|grasshopper|cricket|cicada|mosquito|termite|wasp|hornet|ant|weevil|cockroach|mantis|flea|eagle|hawk|falcon|owl|sparrow|finch|crow|raven|robin|thrush|swallow|swift|hummingbird|kingfisher|woodpecker|parrot|parakeet|pigeon|dove|gull|pelican|heron|stork|crane|flamingo|swan|goose|duck|penguin|ostrich|emu|cassowary|albatross|puffin|cormorant|ibis|osprey|vulture|kestrel|peregrine`)},
	{TypeEvent, wb(`war|battle|siege|treaty|agreement|summit|election|referendum|revolution|rebellion|uprising|riot|massacre|genocide|coup|crisis|disaster|earthquake|hurricane|tornado|flood|tsunami|eruption|pandemic|epidemic|outbreak|famine|explosion|accident|collision|crash|attack|bombing|shooting|cyclone|typhoon|olympics|games|cup|championship|tournament|festival|exhibition|expo|conference|convention|congress|trial|execution|assassination|murder|wedding|coronation|inauguration|protest|strike|incident|invasion|occupation|annexation|declaration|reform|campaign|voyage|expedition|mission|launch|landing|race|tour|hostage|kidnapping|hijacking|terrorism|armistice|ceasefire|truce|surrender|blockade|embargo|sanctions|boycott|peace talks|accord|pact|ultimatum|resolution|verdict|pardon|amnesty|exile|deportation|derailment|shipwreck|raid|offensive|evacuation|peacekeeping`)},
	{TypePlace, wb(`city|town|village|municipality|country|state|province|region|district|county|capital|island|lake|river|mountain|sea|ocean|bay|valley|desert|commune|prefecture|territory|continent|planet|galaxy|nebula|comet|asteroid|crater|cave|canal|street|square|bridge|building|palace|castle|cathedral|temple|church|monastery|museum|monument|airport|station|harbor|harbour|port|borough|township|hamlet|settlement|locality|suburb|neighborhood|neighbourhood|quarter|ward|canton|department|oblast|parish|shire|atoll|reef|archipelago|peninsula|cape|headland|cliff|plateau|canyon|gorge|basin|estuary|delta|lagoon|fjord|strait|gulf|cove|swamp|marsh|bog|moor|prairie|steppe|savanna|tundra|taiga|rainforest|jungle|woodland|forest|grove|meadow|plain|grassland|wetland|oasis|geyser|waterfall|stream|creek|coast|beach|dune|isthmus|pass|ridge|summit|peak|mount|volcano|glacier|area|place|location|site|border|frontier`)},
	{TypeOrg, wb(`company|corporation|organization|organisation|institution|university|college|school|academy|institute|agency|political party|band|orchestra|choir|team|club|league|federation|association|society|foundation|charity|nonprofit|non-profit|ministry|department|committee|church|bank|airline|railway|publisher|record label|studio|startup|conglomerate|syndicate|trade union|cooperative|consortium|network|service|platform|newspaper|magazine|journal|government|cabinet|parliament|assembly|congress|senate|court|tribunal|commission|authority|board|council|administration|bureau|office|force|police|military|army|navy|air force|marines|militia|paramilitary|franchise|chain|retailer|wholesaler|distributor|manufacturer|group|holding|subsidiary|division|joint venture|partnership|alliance|coalition|union|confederation|order|brotherhood|guild|trust|endowment|fund|initiative|program|programme|project|observatory|laboratory|think tank|conservatory|seminary|polytechnic|gymnasium|hospital|clinic|orphanage|shelter|prison|jail|abbey|priory|convent|mission|diocese|archdiocese|synod|denomination|sect|faction|guerrilla`)},
	{TypeThing, wb(`spacecraft|satellite|probe|rocket|aircraft|airplane|airliner|helicopter|ship|submarine|boat|vessel|warship|battleship|cruiser|destroyer|frigate|locomotive|train|automobile|motorcycle|bicycle|truck|tank|weapon|gun|rifle|pistol|missile|bomb|sword|engine|motor|computer|console|processor|chip|smartphone|telescope|microscope|instrument|device|machine|tool|tower|dam|tunnel|road|highway|railway|statue|fort|stadium|arena|theatre|theater|library|lighthouse|windmill|fountain|gate|cemetery|software|application|operating system|web browser|browser|programming language|file format|protocol|algorithm|database|framework|peripheral|keyboard|monitor|printer|scanner|camera|lens|cartridge|clothing|garment|costume|uniform|armor|armour|helmet|shield|jewelry|jewellery|crown|sceptre|scepter|throne|coin|banknote|stamp|medal|trophy|award|prize|piano|violin|guitar|drum|flute|trumpet|saxophone|board game|card game|toy|doll|puzzle|dish|cheese|bread|wine|beer|liqueur|cocktail|sauce|soup|stew|salad|dessert|cake|pastry|candy|confectionery|snack|spice|tea|coffee|beverage|drink`)},
	{TypeConcept, wb(`theory|concept|field|study|science|branch|discipline|hypothesis|principle|law|rule|theorem|equation|formula|model|method|technique|process|system|idea|belief|religion|philosophy|ideology|doctrine|tradition|custom|ritual|genre|style|language|dialect|alphabet|script|word|term|phrase|symbol|unit|constant|quantity|number|function|set|structure|standard|specification|format|disease|disorder|syndrome|condition|infection|illness|symptom|deficiency|element|chemical|compound|molecule|particle|atom|reaction|force|energy|wave|phenomenon|effect|paradox|dimension|measure|metric|probability|distribution|operation|vector|matrix|sequence|topology|group|ring|lattice|graph|tree|cipher|encryption|hash|policy|strategy|tactic|plan|scheme|regulation|statute|legislation|right|freedom|liberty|duty|obligation|virtue|value|ethic|moral|norm|etiquette|habit|practice|ceremony|celebration|holiday|feast|observance|commemoration|anniversary|epoch|era|period|age|phase|cycle|rhythm|pattern|trend|myth|legend|folklore|proverb|idiom|meme|stereotype|prejudice|taboo|sin|vice|emotion|feeling|mood|instinct|motivation|cognition|perception|memory|consciousness|mind|soul|spirit|karma|dharma|idealism|materialism|realism|empiricism|rationalism|existentialism|nihilism|stoicism|skepticism|scepticism|hedonism|utilitarianism|pragmatism|positivism|structuralism|postmodernism|modernism|romanticism|phenomenology|ontology|epistemology|metaphysics|cosmology|theology|mythology|astrology|alchemy`)},
	{TypeTime, regexp.MustCompile(`^(1[0-9]{3}|20[0-9]{2})(s|\s?(bc|bce|ad|ce))?(\s+in\b.*)?$|\b(century|centuries|decade|decades|millennium|millennia|year|month|week|quarter|day|hour|season)\b`)},
}

var catRules = []rule{
	{TypePerson, wb(`births|deaths|living people`)},
	{TypeWork, wb(`films|albums|songs|novels|video games|television series|books|paintings|singles|episodes|screenplays|anime|manga|graphic novels|comics|operas|musicals|plays|short stories|poems|discographies|filmographies|bibliographies`)},
	{TypeBeing, wb(`species|genera|genus|flora|fauna|birds|mammals|plants|fungi|insects|animals|taxa|reptiles|amphibians|invertebrates|molluscs|crustaceans|arachnids|lichens|mosses|ferns|gymnosperms|angiosperms|monocots|dicots|flowering plants|conifers|trees|shrubs|grasses|orchids|cacti|palms`)},
	{TypeEvent, wb(`wars|battles|treaties|conflicts|disasters|earthquakes|hurricanes|typhoons|olympic|elections|referendums|revolutions|riots|massacres|genocides|coups|trials|executions|assassinations|tornadoes|floods|tsunamis|volcanic eruptions|epidemics|pandemics|famines|fires|explosions|accidents|shipwrecks|railway accidents|mining disasters|industrial disasters|nuclear accidents|championships|tournaments|festivals|exhibitions|world's fairs|conferences|congresses|conventions|summits|coronations|inaugurations|weddings|protests|strikes|invasions|annexations|declarations|acts|charters|reforms|movements|campaigns|expeditions|missions|launches|voyages|bombings|attacks|sieges|blockades|ceasefires|armistices|agreements|accords`)},
	{TypePlace, wb(`cities|towns|villages|countries|states|provinces|municipalities|rivers|mountains|islands|lakes|capitals|geography|communes|districts|counties|regions|bays|valleys|deserts|peninsulas|archipelagos|ports|seaports|harbours|harbors|airports|railway stations|bridges|dams|tunnels|castles|palaces|cathedrals|churches|monasteries|mosques|temples|museums|monuments|memorials|world heritage sites|national parks|nature reserves|protected areas|boroughs|townships|suburbs|neighborhoods|neighbourhoods|streets|squares|ghost towns|former countries|former municipalities|historical regions|former colonies|dependencies|territories|prefectures|governorates|emirates|seas|oceans|straits|gulfs|capes|mountain ranges|hills|cliffs|caves|springs|waterfalls|glaciers|forests|woods|parks|gardens|atolls|reefs|plateaus|plains|basins|canyons|swamps|marshes|lagoons|estuaries|deltas|fjords|coves|beaches|dunes|passes|ridges|peaks|volcanoes|calderas|craters|maria|asteroids|comets|meteor showers|stars|constellations|galaxies|nebulae|star clusters|supernovae|pulsars|quasars|black holes|exoplanets|natural satellites|dwarf planets|minor planets`)},
	{TypeOrg, wb(`companies|organizations|organisations|universities|colleges|schools|political parties|bands|musical groups|sports teams|clubs|institutions|agencies|ministries|banks|airlines|newspapers|publishers|record labels|retailers|manufacturers|conglomerates|defunct companies|government agencies|intergovernmental|international|non-governmental|nonprofit|non-profit|charities|foundations|think tanks|research institutes|hospitals|prisons|denominations|religious organizations|paramilitary|military units|law enforcement|sports leagues|sports associations|governing bodies|trade unions|professional associations|standards organizations|businesses|enterprises|firms|cooperatives|partnerships|holdings|groups|cartels|trusts|consortia|alliances|coalitions|federations|confederations|unions|leagues|associations|societies|institutes|academies|funds|endowments|commissions|committees|boards|councils|assemblies|parliaments|legislatures|senates|courts|tribunals|departments|bureaus|offices|authorities|administrations|governments|cabinets|regimes|juntas|empires|kingdoms|republics|commonwealths|dominions|protectorates|colonies`)},
	{TypeThing, wb(`spacecraft|aircraft|ships|automobiles|locomotives|weapons|firearms|missiles|computers|software|video game consoles|vehicles|buildings and structures|roads|railways|instruments|devices|musical instruments|toys|foods|dishes|beverages|clothing|costumes|jewellery|jewelry|coins|medals|awards|prizes|decorations|swords|helmets|armor|armour|uniforms|sailboats|yachts|submarines|airliners|gliders|balloons|rockets|rovers|satellites|space telescopes|orbiters|fighter aircraft|bombers|transport aircraft|trainer aircraft|business jets|agricultural aircraft|gyroplanes|autogyros|tiltrotors|ornithopters`)},
	{TypeConcept, wb(`concepts|theories|sciences|philosophical theories|mathematical|branches of|fields|religions|languages|diseases|disorders|syndromes|psychological concepts|economic theories|physical quantities|units of|chemical compounds|elements|particles|algorithms|protocols|statistical|probability|philosophical|ethical|political theories|sociological|anthropological|linguistic|grammatical|literary|artistic|musical|cultural|social|economic|financial|commercial|marketing|management|military science|strategic|tactical|scientific|technological|logical|metaphysical|epistemological|ontological|aesthetics|ethics|morality|political philosophy|social philosophy|philosophy|schools of thought|traditions|movements|ideologies|doctrines|belief systems|worldviews|paradigms|methodologies|methods|approaches|frameworks|models|hypotheses|principles|laws|rules|norms|standards|conventions|customs|practices|rituals|ceremonies|festivals|holidays|observances|celebrations|commemorations|anniversaries|cycles|patterns|trends|myths|legends|folklore|fairy tales|jokes|proverbs|sayings|idioms|memes|stereotypes|prejudices|taboos|sins|virtues|vices|emotions|feelings|moods|instincts|drives|motivations|cognitions|perceptions|memories|consciousness|minds|souls|spirits|idealism|materialism|realism|empiricism|rationalism|existentialism|nihilism|stoicism|skepticism|hedonism|utilitarianism|pragmatism|positivism|structuralism|postmodernism|modernism|romanticism|phenomenology|ontology|epistemology|metaphysics|cosmology|theology|mythology|astrology|alchemy`)},
	{TypeTime, wb(`years|decades|centuries|millennia|timelines|chronology|calendars|months|days|weeks|hours|timekeeping|periods|eras|ages|epochs|dates|anniversaries|centennials|bicentennials|tercentennials|quincentennials`)},
}

type rule struct {
	typ string
	re  *regexp.Regexp
}

// wb builds a word-boundary regex from an alternation of literal terms.
func wb(terms string) *regexp.Regexp {
	return regexp.MustCompile(`\b(` + terms + `)\b`)
}

func firstMatch(rules []rule, s string) string {
	for _, r := range rules {
		if r.re.MatchString(s) {
			return r.typ
		}
	}
	return ""
}
