package main

import (
	"math/rand"
	"regexp"
	"strconv"
	"strings"
)

func mustRe(s string) *regexp.Regexp { return regexp.MustCompile(s) }

// Realistic-data libraries used by the generators. Every list is invented or public
// reference data (country codes, real city names and their coordinates); nothing here names
// a real person or a real company. Combined with numeric suffixes they give enough
// cardinality for large data sets, and the location records keep a row's city, region,
// postal code, country, phone format and coordinates consistent with each other.

// splitList turns a whitespace-separated literal into a list. Multi-word entries use "_".
func splitList(s string) []string {
	f := strings.Fields(s)
	for i := range f {
		f[i] = strings.ReplaceAll(f[i], "_", " ")
	}
	return f
}

var firstNamesF = splitList(`
Mary Patricia Jennifer Linda Elizabeth Barbara Susan Jessica Sarah Karen Lisa Nancy Betty Sandra Margaret
Ashley Kimberly Emily Donna Michelle Carol Amanda Melissa Deborah Stephanie Rebecca Sharon Laura Cynthia Dorothy
Amy Kathleen Angela Shirley Emma Brenda Pamela Nicole Anna Samantha Katherine Christine Debra Rachel Carolyn
Janet Maria Olivia Heather Helen Catherine Diane Julie Victoria Joyce Lauren Kelly Christina Ruth Joan
Virginia Judith Evelyn Hannah Andrea Megan Cheryl Jacqueline Madison Teresa Abigail Sophia Martha Sara Gloria
Janice Kathryn Ann Isabella Judy Charlotte Julia Grace Amber Alice Jean Denise Frances Danielle Marilyn
Natalie Beverly Diana Brittany Theresa Kayla Alexis Doris Lori Tiffany Aisha Sofia Ava Mia Chloe
Priya Ananya Wei Yuki Ingrid Fatima Nina Leila Amara Zara Mei Hana Sakura Freya Astrid Elena Lucia
Camila Valentina Ximena Mariana Gabriela Beatriz Ines Clara Margot Anouk Sanne Lotte Agnieszka Zofia Ewa
Chiamaka Ngozi Wanjiru Akosua Thandiwe Nadia Yasmin Layla Noor Mariam Aiko Haruka Minji Jiwoo Seoyeon
Maricel Rosalinda Jasmine Angelica Kristine`)

var firstNamesM = splitList(`
James Robert John Michael David William Richard Joseph Thomas Charles Christopher Daniel Matthew Anthony Mark
Donald Steven Paul Andrew Joshua Kenneth Kevin Brian George Timothy Ronald Edward Jason Jeffrey Ryan
Jacob Gary Nicholas Eric Jonathan Stephen Larry Justin Scott Brandon Benjamin Samuel Gregory Alexander Frank
Patrick Raymond Jack Dennis Jerry Tyler Aaron Jose Adam Nathan Henry Douglas Zachary Peter Kyle
Noah Ethan Jeremy Walter Christian Keith Roger Terry Austin Sean Gerald Carl Harold Dylan Arthur
Lawrence Jordan Jesse Bryan Billy Bruce Gabriel Joe Logan Alan Juan Albert Willie Elijah Wayne
Liam Lucas Mateo Oliver Leo Hugo Omar Hiro Chen Wei_Jie Raj Arjun Vikram Rohan Kenji Takeshi Haruto
Minho Jisoo Seojun Lars Erik Sven Mikael Jonas Lukas Felix Matteo Luca Alessandro Diego Santiago
Pablo Javier Thiago Rafael Joao Andre Pierre Louis Antoine Pieter Bram Jakub Piotr Tomasz Kofi
Kwame Chinedu Emeka Tunde Musa Ahmed Karim Youssef Hassan Ali Tariq Dmitri Ivan Mikhail Andrei
Jericho Paolo Miguel Ramon Emmanuel`)

var firstNames = append(append([]string{}, firstNamesF...), firstNamesM...)

var lastNames = splitList(`
Smith Johnson Williams Brown Jones Garcia Miller Davis Rodriguez Martinez Hernandez Lopez Gonzalez Wilson Anderson
Thomas Taylor Moore Jackson Martin Lee Perez Thompson White Harris Sanchez Clark Ramirez Lewis Robinson
Walker Young Allen King Wright Scott Torres Nguyen Hill Flores Green Adams Nelson Baker Hall
Rivera Campbell Mitchell Carter Roberts Gomez Phillips Evans Turner Diaz Parker Cruz Edwards Collins Reyes
Stewart Morris Morales Murphy Cook Rogers Gutierrez Ortiz Morgan Cooper Peterson Bailey Reed Kelly Howard
Ramos Kim Cox Ward Richardson Watson Brooks Chavez Wood James Bennett Gray Mendoza Ruiz Hughes
Price Alvarez Castillo Sanders Patel Myers Long Ross Foster Jimenez Powell Jenkins Perry Russell Sullivan
Bell Coleman Butler Henderson Barnes Gonzales Fisher Vasquez Simmons Romero Jordan Patterson Alexander Hamilton Graham
Reynolds Griffin Wallace Moreno West Cole Hayes Bryant Herrera Gibson Ellis Tran Medina Aguilar Stevens
Murray Ford Castro Marshall Owens Harrison Fernandez McDonald Woods Washington Kennedy Wells Vargas Henry Chen
Freeman Webb Tucker Guzman Burns Crawford Olson Simpson Porter Hunter Gordon Mendez Silva Shaw Snyder
Mason Dixon Munoz Hunt Hicks Holmes Palmer Wagner Black Robertson Boyd Rose Stone Salazar Fox
Singh Sharma Gupta Kumar Reddy Iyer Nair Wang Zhang Liu Yang Huang Zhao Wu Zhou
Sato Suzuki Takahashi Tanaka Watanabe Ito Yamamoto Nakamura Kobayashi Park Choi Jung Kang Yoon Lim
Kowalski Nowak Wisniewski Novak Svoboda Horvat Kovacs Nagy Popescu Ionescu Petrov Ivanov Smirnov Volkov Popov
Muller Schmidt Schneider Fischer Weber Meyer Becker Schulz Hoffmann Dubois Durand Lefebvre Moreau Laurent
Rossi Russo Ferrari Esposito Bianchi Romano Colombo Ricci Marino Greco Costa Ferreira Santos Oliveira Pereira
Jansen DeVries Bakker Visser Smit Andersson Johansson Karlsson Nilsson Larsson Hansen Nielsen Jensen Virtanen Korhonen
Okafor Adeyemi Okonkwo Mensah Owusu Kamau Mwangi Otieno Haddad Khalil Nasser Rahman Hossain Aziz Yilmaz
Kaya Demir Celik Dela_Cruz Bautista Villanueva Aquino Navarro Santiago Domingo Tan Ng Wong`)

// countryRec is one country's reference data. Postal and Phone are patterns for the
// pattern generator (datagen_pattern.go); an empty Postal means the country uses none.
type countryRec struct {
	ISO2, ISO3, Name, Dial, Currency, Postal, Phone, TZ string
	TaxPct                                              float64
}

var countryTable = `
US|USA|United States|1|USD|[0-9]{5}|[2-9][0-9]{2} [2-9][0-9]{2} [0-9]{4}|America/Chicago|8
CA|CAN|Canada|1|CAD|[A-Z][0-9][A-Z] [0-9][A-Z][0-9]|[2-9][0-9]{2} [2-9][0-9]{2} [0-9]{4}|America/Toronto|13
MX|MEX|Mexico|52|MXN|[0-9]{5}|[0-9]{2} [0-9]{4} [0-9]{4}|America/Mexico_City|16
BR|BRA|Brazil|55|BRL|[0-9]{5}-[0-9]{3}|[1-9]{2} 9[0-9]{4}-[0-9]{4}|America/Sao_Paulo|17
AR|ARG|Argentina|54|ARS|[A-Z][0-9]{4}[A-Z]{3}|11 [0-9]{4}-[0-9]{4}|America/Argentina/Buenos_Aires|21
CL|CHL|Chile|56|CLP|[0-9]{7}|9 [0-9]{4} [0-9]{4}|America/Santiago|19
CO|COL|Colombia|57|COP|[0-9]{6}|3[0-9]{2} [0-9]{3} [0-9]{4}|America/Bogota|19
GB|GBR|United Kingdom|44|GBP|[A-Z]{2}[0-9] [0-9][A-Z]{2}|7[0-9]{3} [0-9]{6}|Europe/London|20
IE|IRL|Ireland|353|EUR|[A-Z][0-9]{2} [A-Z0-9]{4}|8[0-9] [0-9]{3} [0-9]{4}|Europe/Dublin|23
DE|DEU|Germany|49|EUR|[0-9]{5}|1[5-7][0-9] [0-9]{7}|Europe/Berlin|19
FR|FRA|France|33|EUR|[0-9]{5}|6 [0-9]{2} [0-9]{2} [0-9]{2} [0-9]{2}|Europe/Paris|20
ES|ESP|Spain|34|EUR|[0-9]{5}|6[0-9]{2} [0-9]{3} [0-9]{3}|Europe/Madrid|21
PT|PRT|Portugal|351|EUR|[0-9]{4}-[0-9]{3}|9[1-6][0-9] [0-9]{3} [0-9]{3}|Europe/Lisbon|23
IT|ITA|Italy|39|EUR|[0-9]{5}|3[0-9]{2} [0-9]{3} [0-9]{4}|Europe/Rome|22
NL|NLD|Netherlands|31|EUR|[1-9][0-9]{3} [A-Z]{2}|6 [0-9]{8}|Europe/Amsterdam|21
BE|BEL|Belgium|32|EUR|[1-9][0-9]{3}|4[0-9]{2} [0-9]{2} [0-9]{2} [0-9]{2}|Europe/Brussels|21
CH|CHE|Switzerland|41|CHF|[1-9][0-9]{3}|7[5-9] [0-9]{3} [0-9]{2} [0-9]{2}|Europe/Zurich|8
AT|AUT|Austria|43|EUR|[1-9][0-9]{3}|6[5-9][0-9] [0-9]{7}|Europe/Vienna|20
SE|SWE|Sweden|46|SEK|[1-9][0-9]{2} [0-9]{2}|7[0-9] [0-9]{3} [0-9]{2} [0-9]{2}|Europe/Stockholm|25
NO|NOR|Norway|47|NOK|[0-9]{4}|[49][0-9]{2} [0-9]{2} [0-9]{3}|Europe/Oslo|25
DK|DNK|Denmark|45|DKK|[1-9][0-9]{3}|[2-9][0-9] [0-9]{2} [0-9]{2} [0-9]{2}|Europe/Copenhagen|25
FI|FIN|Finland|358|EUR|[0-9]{5}|4[0-9] [0-9]{3} [0-9]{4}|Europe/Helsinki|24
PL|POL|Poland|48|PLN|[0-9]{2}-[0-9]{3}|[5-8][0-9]{2} [0-9]{3} [0-9]{3}|Europe/Warsaw|23
CZ|CZE|Czechia|420|CZK|[1-7][0-9]{2} [0-9]{2}|[67][0-9]{2} [0-9]{3} [0-9]{3}|Europe/Prague|21
TR|TUR|Turkey|90|TRY|[0-9]{5}|5[0-9]{2} [0-9]{3} [0-9]{2} [0-9]{2}|Europe/Istanbul|20
EG|EGY|Egypt|20|EGP|[0-9]{5}|1[0-2] [0-9]{4} [0-9]{4}|Africa/Cairo|14
NG|NGA|Nigeria|234|NGN|[0-9]{6}|80[0-9] [0-9]{3} [0-9]{4}|Africa/Lagos|7.5
KE|KEN|Kenya|254|KES|[0-9]{5}|7[0-9]{2} [0-9]{3} [0-9]{3}|Africa/Nairobi|16
ZA|ZAF|South Africa|27|ZAR|[0-9]{4}|[678][0-9] [0-9]{3} [0-9]{4}|Africa/Johannesburg|15
AE|ARE|United Arab Emirates|971|AED||5[0-9] [0-9]{3} [0-9]{4}|Asia/Dubai|5
IN|IND|India|91|INR|[1-9][0-9]{5}|[6-9][0-9]{4} [0-9]{5}|Asia/Kolkata|18
SG|SGP|Singapore|65|SGD|[0-9]{6}|[89][0-9]{3} [0-9]{4}|Asia/Singapore|9
MY|MYS|Malaysia|60|MYR|[0-9]{5}|1[0-9]-[0-9]{3} [0-9]{4}|Asia/Kuala_Lumpur|8
TH|THA|Thailand|66|THB|[1-9][0-9]{4}|[689][0-9] [0-9]{3} [0-9]{4}|Asia/Bangkok|7
VN|VNM|Vietnam|84|VND|[0-9]{6}|9[0-9] [0-9]{3} [0-9]{2} [0-9]{2}|Asia/Ho_Chi_Minh|10
ID|IDN|Indonesia|62|IDR|[1-9][0-9]{4}|8[1-9][0-9] [0-9]{4} [0-9]{4}|Asia/Jakarta|11
PH|PHL|Philippines|63|PHP|[0-9]{4}|9[0-9]{2} [0-9]{3} [0-9]{4}|Asia/Manila|12
CN|CHN|China|86|CNY|[1-8][0-9]{5}|1[3-9][0-9] [0-9]{4} [0-9]{4}|Asia/Shanghai|13
JP|JPN|Japan|81|JPY|[0-9]{3}-[0-9]{4}|[789]0 [0-9]{4} [0-9]{4}|Asia/Tokyo|10
KR|KOR|South Korea|82|KRW|[0-9]{5}|10 [0-9]{4} [0-9]{4}|Asia/Seoul|10
AU|AUS|Australia|61|AUD|[0-9]{4}|4[0-9]{2} [0-9]{3} [0-9]{3}|Australia/Sydney|10
NZ|NZL|New Zealand|64|NZD|[0-9]{4}|2[0-9] [0-9]{3} [0-9]{4}|Pacific/Auckland|15`

// cityTable: city|region|region code|country ISO2|latitude|longitude
var cityTable = `
New York|New York|NY|US|40.7128|-74.0060
Los Angeles|California|CA|US|34.0522|-118.2437
Chicago|Illinois|IL|US|41.8781|-87.6298
Houston|Texas|TX|US|29.7604|-95.3698
Austin|Texas|TX|US|30.2672|-97.7431
Seattle|Washington|WA|US|47.6062|-122.3321
Denver|Colorado|CO|US|39.7392|-104.9903
Boston|Massachusetts|MA|US|42.3601|-71.0589
Miami|Florida|FL|US|25.7617|-80.1918
Atlanta|Georgia|GA|US|33.7490|-84.3880
Phoenix|Arizona|AZ|US|33.4484|-112.0740
Portland|Oregon|OR|US|45.5152|-122.6784
Minneapolis|Minnesota|MN|US|44.9778|-93.2650
Nashville|Tennessee|TN|US|36.1627|-86.7816
Toronto|Ontario|ON|CA|43.6532|-79.3832
Vancouver|British Columbia|BC|CA|49.2827|-123.1207
Montreal|Quebec|QC|CA|45.5017|-73.5673
Mexico City|Ciudad de Mexico|CMX|MX|19.4326|-99.1332
Guadalajara|Jalisco|JAL|MX|20.6597|-103.3496
Sao Paulo|Sao Paulo|SP|BR|-23.5505|-46.6333
Rio de Janeiro|Rio de Janeiro|RJ|BR|-22.9068|-43.1729
Buenos Aires|Buenos Aires|BA|AR|-34.6037|-58.3816
Santiago|Region Metropolitana|RM|CL|-33.4489|-70.6693
Bogota|Bogota|DC|CO|4.7110|-74.0721
London|England|ENG|GB|51.5074|-0.1278
Manchester|England|ENG|GB|53.4808|-2.2426
Edinburgh|Scotland|SCT|GB|55.9533|-3.1883
Dublin|Leinster|L|IE|53.3498|-6.2603
Berlin|Berlin|BE|DE|52.5200|13.4050
Munich|Bavaria|BY|DE|48.1351|11.5820
Hamburg|Hamburg|HH|DE|53.5511|9.9937
Paris|Ile-de-France|IDF|FR|48.8566|2.3522
Lyon|Auvergne-Rhone-Alpes|ARA|FR|45.7640|4.8357
Madrid|Madrid|MD|ES|40.4168|-3.7038
Barcelona|Catalonia|CT|ES|41.3851|2.1734
Lisbon|Lisbon|11|PT|38.7223|-9.1393
Rome|Lazio|LAZ|IT|41.9028|12.4964
Milan|Lombardy|LOM|IT|45.4642|9.1900
Amsterdam|North Holland|NH|NL|52.3676|4.9041
Rotterdam|South Holland|ZH|NL|51.9244|4.4777
Brussels|Brussels|BRU|BE|50.8503|4.3517
Zurich|Zurich|ZH|CH|47.3769|8.5417
Vienna|Vienna|9|AT|48.2082|16.3738
Stockholm|Stockholm|AB|SE|59.3293|18.0686
Oslo|Oslo|03|NO|59.9139|10.7522
Copenhagen|Capital Region|84|DK|55.6761|12.5683
Helsinki|Uusimaa|18|FI|60.1699|24.9384
Warsaw|Masovia|MZ|PL|52.2297|21.0122
Krakow|Lesser Poland|MA|PL|50.0647|19.9450
Prague|Prague|10|CZ|50.0755|14.4378
Istanbul|Istanbul|34|TR|41.0082|28.9784
Cairo|Cairo|C|EG|30.0444|31.2357
Lagos|Lagos|LA|NG|6.5244|3.3792
Nairobi|Nairobi|30|KE|-1.2921|36.8219
Cape Town|Western Cape|WC|ZA|-33.9249|18.4241
Johannesburg|Gauteng|GP|ZA|-26.2041|28.0473
Dubai|Dubai|DU|AE|25.2048|55.2708
Mumbai|Maharashtra|MH|IN|19.0760|72.8777
Bengaluru|Karnataka|KA|IN|12.9716|77.5946
Delhi|Delhi|DL|IN|28.7041|77.1025
Singapore|Singapore|SG|SG|1.3521|103.8198
Kuala Lumpur|Kuala Lumpur|14|MY|3.1390|101.6869
Bangkok|Bangkok|10|TH|13.7563|100.5018
Ho Chi Minh City|Ho Chi Minh City|SG|VN|10.8231|106.6297
Jakarta|Jakarta|JK|ID|-6.2088|106.8456
Manila|Metro Manila|NCR|PH|14.5995|120.9842
Cebu City|Cebu|CEB|PH|10.3157|123.8854
Davao City|Davao del Sur|DAS|PH|7.1907|125.4553
Shanghai|Shanghai|SH|CN|31.2304|121.4737
Shenzhen|Guangdong|GD|CN|22.5431|114.0579
Tokyo|Tokyo|13|JP|35.6762|139.6503
Osaka|Osaka|27|JP|34.6937|135.5023
Seoul|Seoul|11|KR|37.5665|126.9780
Busan|Busan|26|KR|35.1796|129.0756
Sydney|New South Wales|NSW|AU|-33.8688|151.2093
Melbourne|Victoria|VIC|AU|-37.8136|144.9631
Auckland|Auckland|AUK|NZ|-36.8485|174.7633`

type locationRec struct {
	City, Region, RegionCode string
	Country                  *countryRec
	Lat, Lon                 float64
}

var (
	countries     []string // country names, for the Country generator
	countryByISO2 = map[string]*countryRec{}
	countryRecs   []*countryRec
	locations     []locationRec
	cities        []string
)

func init() {
	for _, line := range strings.Split(strings.TrimSpace(countryTable), "\n") {
		f := strings.Split(line, "|")
		tax, _ := strconv.ParseFloat(f[8], 64)
		c := &countryRec{ISO2: f[0], ISO3: f[1], Name: f[2], Dial: f[3], Currency: f[4], Postal: f[5], Phone: f[6], TZ: f[7], TaxPct: tax}
		countryByISO2[c.ISO2] = c
		countryRecs = append(countryRecs, c)
		countries = append(countries, c.Name)
	}
	for _, line := range strings.Split(strings.TrimSpace(cityTable), "\n") {
		f := strings.Split(line, "|")
		lat, _ := strconv.ParseFloat(f[4], 64)
		lon, _ := strconv.ParseFloat(f[5], 64)
		locations = append(locations, locationRec{City: f[0], Region: f[1], RegionCode: f[2], Country: countryByISO2[f[3]], Lat: lat, Lon: lon})
		cities = append(cities, f[0])
	}
}

// locationsIn is the locations of one country (ISO2).
func locationsIn(iso2 string) []locationRec {
	var out []locationRec
	for _, l := range locations {
		if l.Country.ISO2 == iso2 {
			out = append(out, l)
		}
	}
	return out
}

var companies = []string{
	"Acme Corp", "Globex", "Initech", "Umbrella", "Hooli", "Stark Industries", "Wayne Enterprises", "Wonka",
	"Cyberdyne", "Soylent", "Vandelay", "Massive Dynamic", "Pied Piper", "Aperture", "Black Mesa", "Tyrell",
	"Nakatomi", "Weyland", "Oscorp", "Gringotts", "Northwind Traders", "Contoso", "Fabrikam", "Tailspin Toys",
	"Blue Yonder Airlines", "Litware", "Proseware", "Adventure Works", "Wide World Importers", "Coho Winery",
}

var jobTitles = []string{
	"Software Engineer", "Data Scientist", "Product Manager", "DBA", "DevOps Engineer", "QA Engineer",
	"Site Reliability Engineer", "Designer", "Analyst", "Architect", "Support Engineer", "Technical Writer",
	"Sales Engineer", "Account Manager", "CTO", "Engineering Manager", "Recruiter", "Accountant",
	"Marketing Manager", "Operations Analyst", "Customer Success Manager", "Security Engineer",
}

var streetNames = splitList(`Main Oak Maple Cedar Pine Elm Park Lake Hill Sunset Washington Lincoln Church
Mill River Spring Highland Meadow Forest Willow Chestnut Walnut Cherry Birch Ash Station Bridge Harbor
Market King Queen Victoria Albert Garden Orchard Valley Ridge Canal Granite Ocean Bay`)

var streetSuffix = splitList(`St Ave Rd Ln Dr Blvd Way Ct Pl Terrace`)

var streets = func() []string {
	var out []string
	for i, n := range streetNames {
		out = append(out, n+" "+streetSuffix[i%len(streetSuffix)])
	}
	return out
}()

// Generated email addresses and URLs use made-up hosts under the domains reserved for
// documentation (RFC 2606): "globex.example.net", never a name someone could own.
var domainHosts = []string{
	"acme", "globex", "mail", "demo", "stuff", "shop", "labs", "cloud", "store", "apps",
	"north", "south", "harbor", "summit", "orbit", "maple", "cedar", "river", "campus", "corp",
}

var baseDomains = []string{"example.com", "example.net", "example.org", "example.edu"}

// sampleDomain is one made-up domain, such as "harbor.example.org".
func sampleDomain(r *rand.Rand) string { return pick(r, domainHosts) + "." + pick(r, baseDomains) }

var statuses = []string{"active", "inactive", "pending", "archived", "suspended", "completed", "failed", "draft"}

var words = []string{
	"alpha", "bravo", "charlie", "delta", "echo", "foxtrot", "golf", "hotel", "india", "juliet",
	"kilo", "lima", "mike", "november", "oscar", "papa", "quebec", "romeo", "sierra", "tango",
	"lorem", "ipsum", "dolor", "sit", "amet", "consectetur", "adipiscing", "elit", "sed", "tempor",
	"data", "cloud", "server", "cluster", "query", "index", "vector", "metric", "signal", "stream",
}

// proseWords is the vocabulary of the sentence and paragraph generators: ordinary words, so
// a description or a review reads like text rather than a code list.
var proseWords = splitList(`the a an this that every some our your their its
product order service team customer delivery package quality price support item experience update
report system account process feature design value result issue request time week day month year
great good fast slow simple clear easy helpful reliable solid useful smooth quick friendly careful
arrived works looks feels fits holds runs needs wants shows keeps makes takes gives brings
really very quite fairly mostly always often sometimes never again still already
with for from into over after before during about around without within
recommend expected ordered received returned replaced tested installed used checked compared
better worse lighter stronger smaller larger cheaper simpler warmer cooler quieter brighter
morning evening weekend office home kitchen garden travel work school family friend`)

// sentence is minW to maxW prose words, capitalised, ending in a period.
func sentence(r *rand.Rand, minW, maxW int) string {
	n := minW + r.Intn(maxW-minW+1)
	w := make([]string, n)
	for i := range w {
		w[i] = pick(r, proseWords)
	}
	s := strings.Join(w, " ")
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

// paragraph is minS to maxS sentences.
func paragraph(r *rand.Rand, minS, maxS int) string {
	n := minS + r.Intn(maxS-minS+1)
	s := make([]string, n)
	for i := range s {
		s[i] = sentence(r, 6, 14)
	}
	return strings.Join(s, " ")
}

func titleCase(s string) string {
	f := strings.Fields(s)
	for i, w := range f {
		f[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(f, " ")
}

var currencies = []string{"USD", "EUR", "GBP", "JPY", "CAD", "AUD", "CHF", "SEK", "SGD", "PHP", "INR", "BRL", "MXN", "KRW", "CNY"}

var colorNames = splitList(`Black White Gray Silver Red Blue Navy Green Olive Yellow Orange Pink Purple Brown Beige Teal`)

var productAdjectives = splitList(`Classic Essential Premium Compact Ultra Smart Everyday Pro Lite Deluxe
Eco Vintage Modern Portable Rugged Soft Sleek Heavy-Duty Wireless Organic`)

var productNouns = splitList(`Backpack Bottle Lamp Speaker Headphones Mug Jacket Sneakers Blender Kettle
Notebook Pen Chair Desk Tent Blanket Pillow Watch Charger Cable Keyboard Mouse Monitor Router Camera
Skillet Knife Towel Shampoo Candle Puzzle Ball Racket Helmet Glove Scarf Wallet Belt Sunglasses`)

var categoryWords = splitList(`Electronics Home Kitchen Clothing Sports Outdoors Books Beauty Toys Grocery Garden Office Automotive Health Pets`)

var hostWords = splitList(`app api web db cache queue auth edge mail files search worker batch metrics logs`)

var userAgents = []string{
	"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36",
	"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_6) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.1 Safari/605.1.15",
	"Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0",
	"Mozilla/5.0 (iPhone; CPU iPhone OS 18_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Mobile/15E148",
	"Mozilla/5.0 (Linux; Android 15) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Mobile Safari/537.36",
	"curl/8.11.0", "python-requests/2.32.3", "Go-http-client/2.0",
}

var httpMethods = []string{"GET", "GET", "GET", "GET", "POST", "POST", "PUT", "DELETE", "PATCH", "HEAD"}
var httpStatuses = []string{"200", "200", "200", "200", "200", "201", "204", "301", "304", "400", "401", "403", "404", "404", "500", "502", "503"}
var mimeTypes = []string{"text/html", "application/json", "image/png", "image/jpeg", "text/css", "application/javascript", "application/pdf", "text/plain", "application/xml", "video/mp4"}
