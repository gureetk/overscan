// SPDX-License-Identifier: AGPL-3.0-or-later

package logopack

import (
	"strings"

	"overscan.gureet.ca/internal/guide"
	"overscan.gureet.ca/internal/store"
)

// countryNames gives each country its name in English, by its two-letter
// code from ISO 3166-1, and after a bar other names that folders use for
// it.
var countryNames = func() map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(countryList), "\n") {
		code, names, _ := strings.Cut(strings.TrimSpace(line), " ")
		name, _, _ := strings.Cut(names, "|")
		m[code] = name
	}
	return m
}()

// countryCodes gives the code of each name in countryNames and of each
// other name, as nameKey writes them.
var countryCodes = func() map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(countryList), "\n") {
		code, names, _ := strings.Cut(strings.TrimSpace(line), " ")
		for _, name := range strings.Split(names, "|") {
			m[placeKey(name)] = code
		}
	}
	return m
}()

// placeKey writes a country's name as it is compared: its letters alone,
// without accents.
func placeKey(name string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			return r
		}
		return -1
	}, store.Fold(name))
}

// CountryName returns the English name of the country with a two-letter
// code, or the code in capitals if Overscan has no name for it.
func CountryName(code string) string {
	if name, ok := countryNames[code]; ok {
		return name
	}
	return strings.ToUpper(code)
}

// ValidCountry reports whether Overscan knows a two-letter code.
func ValidCountry(code string) bool { return len(code) == 2 && guide.Country(code) == code }

// placeNamed returns the country that a text is the code or the name of,
// such as "uk" and "united-kingdom", "" if it is neither.
func placeNamed(text string) string {
	if c := guide.Country(text); c != "" {
		return c
	}
	return countryCodes[placeKey(text)]
}

// countryList is ISO 3166-1's list of codes with their countries' names in
// everyday English, leaving out those that no tag can name (guide.Country).
const countryList = `
ad Andorra
ae United Arab Emirates|Emirates
af Afghanistan
ag Antigua and Barbuda
ai Anguilla
al Albania
am Armenia
ao Angola
aq Antarctica
ar Argentina
as American Samoa
at Austria
au Australia
aw Aruba
ax Åland Islands
az Azerbaijan
ba Bosnia and Herzegovina|Bosnia
bb Barbados
bd Bangladesh
be Belgium
bf Burkina Faso
bg Bulgaria
bh Bahrain
bi Burundi
bj Benin
bl Saint Barthélemy
bm Bermuda
bn Brunei
bo Bolivia
bq Caribbean Netherlands
br Brazil
bs Bahamas|The Bahamas
bt Bhutan
bv Bouvet Island
bw Botswana
by Belarus
bz Belize
ca Canada
cc Cocos Islands
cd Democratic Republic of the Congo|DR Congo
cf Central African Republic
cg Republic of the Congo|Congo
ch Switzerland
ci Ivory Coast|Côte d'Ivoire
ck Cook Islands
cl Chile
cm Cameroon
cn China
co Colombia
cr Costa Rica
cu Cuba
cv Cape Verde|Cabo Verde
cw Curaçao
cx Christmas Island
cy Cyprus
cz Czechia|Czech Republic
de Germany
dj Djibouti
dk Denmark
dm Dominica
do Dominican Republic
dz Algeria
ec Ecuador
ee Estonia
eg Egypt
eh Western Sahara
er Eritrea
es Spain
et Ethiopia
fi Finland
fj Fiji
fk Falkland Islands
fo Faroe Islands
fr France
ga Gabon
gb United Kingdom|Great Britain|Britain
gd Grenada
ge Georgia
gf French Guiana
gg Guernsey
gh Ghana
gi Gibraltar
gl Greenland
gm Gambia|The Gambia
gn Guinea
gp Guadeloupe
gq Equatorial Guinea
gr Greece
gs South Georgia and the South Sandwich Islands|South Georgia
gt Guatemala
gu Guam
gw Guinea-Bissau
gy Guyana
hk Hong Kong
hm Heard Island and McDonald Islands
hn Honduras
hr Croatia
ht Haiti
hu Hungary
id Indonesia
ie Ireland
il Israel
im Isle of Man
in India
io British Indian Ocean Territory
iq Iraq
ir Iran
is Iceland
it Italy
je Jersey
jm Jamaica
jo Jordan
jp Japan
ke Kenya
kg Kyrgyzstan
kh Cambodia
ki Kiribati
km Comoros
kn Saint Kitts and Nevis
kp North Korea
kr South Korea|Korea
kw Kuwait
ky Cayman Islands
kz Kazakhstan
la Laos
lb Lebanon
lc Saint Lucia
li Liechtenstein
lk Sri Lanka
lr Liberia
ls Lesotho
lt Lithuania
lu Luxembourg
lv Latvia
ly Libya
ma Morocco
mc Monaco
md Moldova
me Montenegro
mf Saint Martin
mg Madagascar
mh Marshall Islands
mk North Macedonia|Macedonia
ml Mali
mm Myanmar|Burma
mn Mongolia
mo Macao|Macau
mp Northern Mariana Islands
mq Martinique
mr Mauritania
ms Montserrat
mt Malta
mu Mauritius
mv Maldives
mw Malawi
mx Mexico
my Malaysia
mz Mozambique
na Namibia
nc New Caledonia
ne Niger
nf Norfolk Island
ng Nigeria
ni Nicaragua
nl Netherlands|The Netherlands|Holland
no Norway
np Nepal
nr Nauru
nu Niue
nz New Zealand
om Oman
pa Panama
pe Peru
pf French Polynesia
pg Papua New Guinea
ph Philippines|The Philippines
pk Pakistan
pl Poland
pm Saint Pierre and Miquelon
pn Pitcairn Islands
pr Puerto Rico
ps Palestine
pt Portugal
pw Palau
py Paraguay
qa Qatar
re Réunion
ro Romania
rs Serbia
ru Russia|Russian Federation
rw Rwanda
sa Saudi Arabia
sb Solomon Islands
sc Seychelles
se Sweden
sg Singapore
sh Saint Helena
si Slovenia
sj Svalbard and Jan Mayen
sk Slovakia
sl Sierra Leone
sm San Marino
sn Senegal
so Somalia
sr Suriname
ss South Sudan
st São Tomé and Príncipe
sv El Salvador
sx Sint Maarten
sy Syria
sz Eswatini|Swaziland
tc Turks and Caicos Islands
td Chad
tf French Southern Territories
tg Togo
th Thailand
tj Tajikistan
tk Tokelau
tl Timor-Leste|East Timor
tm Turkmenistan
tn Tunisia
to Tonga
tr Turkey|Türkiye
tt Trinidad and Tobago|Trinidad
tw Taiwan
tz Tanzania
ua Ukraine
ug Uganda
um United States Minor Outlying Islands
us United States|United States of America|America
uy Uruguay
uz Uzbekistan
va Vatican City|Vatican
vc Saint Vincent and the Grenadines
ve Venezuela
vg British Virgin Islands
vi United States Virgin Islands
vn Vietnam
vu Vanuatu
wf Wallis and Futuna
ws Samoa
ye Yemen
yt Mayotte
za South Africa
zm Zambia
zw Zimbabwe
`
