package probe

import "strings"

// Country support snapshots ported directly from Proxy-Checker/probe-subscriptions.py.

const agyCountriesRaw = "AS AI AG AR AW BS BB BZ BM BO BR VG CA BQ KY CL CO CR CW DM DO EC SV FK GL GD GT GY HT HN JM MX MS NI PA PY PE PR BL KN LC PM VC GS SR TT TC US UY VI VE AL AM AT AZ BE BA BG HR CY CZ DK EE FO FI FR GE DE GI GR GG HU IS IE IM IT JE XK LV LI LT LU MT ME NL MK NO PL PT RO RS SK SI ES SE CH GB DZ AO BJ BW BF BI CV CM CF TD KM CI CD DJ EG GQ ER SZ ET GA GM GH GN GW KE LS LR LY MG MW ML MR MU MA MZ NA NE NG CG RW SH ST SN SC SL SO ZA SS SD TZ TG TN UG EH ZM ZW BH BD BT IO BN KH CX CC HK IN ID IQ IL JP JO KZ KW KG LA LB MO MY MV MN NP OM PK PS PH QA SA SG KR LK TW TJ TH TL TR TM AE UZ VN YE AQ AU CK FJ GU HM KI MH FM NR NC NZ NU NF MP PW PG PN WS SB TK TO TV UM VU WF"

const geminiExtraRaw = "AX AD GF PF TF GP MD MC MM MQ YT RE MF SX SJ SM UA VA"

const chatGPTSupportedRaw = "AD AE AF AG AL AM AO AR AT AU AW AX AZ BA BB BD BE BF BG BH BI BJ BL BM BN BO BR BS BT BW BZ CA CD CF CG CH CI CL CM CO CR CV CY CZ DE DJ DK DM DO DZ EC EE EG ER ES ET FI FJ FM FO FR GA GB GD GE GF GH GL GM GN GP GQ GR GT GW GY HN HR HT HU ID IE IL IN IQ IS IT JM JO JP KE KG KH KI KM KN KR KW KY KZ LA LB LC LI LK LR LS LT LU LV LY MA MC MD ME MF MG MH MK ML MM MN MQ MR MT MU MV MW MX MY MZ NA NC NE NG NI NL NO NP NR NZ OM PA PE PF PG PH PK PL PM PS PT PW PY QA RE RO RS RW SA SB SC SD SE SG SH SI SJ SK SL SM SN SO SR SS ST SV SZ TD TF TG TH TJ TL TM TN TO TR TT TV TW TZ UA UG US UY UZ VA VC VN VU WF WS YE YT ZA ZM ZW"

var (
	geminiCountries  = makeGeminiCountrySet(agyCountriesRaw + " " + geminiExtraRaw)
	chatGPTCountries = makeCountrySet(chatGPTSupportedRaw)
)

func makeGeminiCountrySet(raw string) map[string]bool {
	m := makeCountrySet(raw)
	// Exclude regions not supported by Google Gemini consumer/API (CN, HK, MO, RU, BY)
	for _, blocked := range []string{"CN", "HK", "MO", "RU", "BY"} {
		delete(m, blocked)
	}
	return m
}

func makeCountrySet(raw string) map[string]bool {
	m := make(map[string]bool)
	for _, code := range strings.Fields(raw) {
		m[code] = true
	}
	return m
}

// coloCountries maps Cloudflare 3-letter IATA colo codes to 2-letter ISO country codes.
var coloCountries = map[string]string{
	"AAE": "DZ", "ABJ": "CI", "ABQ": "US", "ACC": "GH", "ACX": "CN", "ADB": "TR", "ADD": "ET", "ADL": "AU",
	"AGR": "IN", "AIP": "IN", "AKL": "NZ", "AKX": "KZ", "ALA": "KZ", "ALG": "DZ", "AMD": "IN", "AMM": "JO",
	"AMS": "NL", "ANC": "US", "ARI": "CL", "ARN": "SE", "ARU": "BR", "ASK": "CI", "ASU": "PY", "ATH": "GR",
	"ATL": "US", "AUS": "US", "AVA": "CN", "BAH": "BH", "BAQ": "CO", "BBI": "IN", "BCN": "ES", "BDQ": "IN",
	"BEG": "RS", "BEL": "BR", "BEY": "LB", "BGI": "BB", "BGR": "US", "BGW": "IQ", "BKK": "TH", "BLR": "IN",
	"BNA": "US", "BNE": "AU", "BOD": "FR", "BOG": "CO", "BOM": "IN", "BOS": "US", "BRU": "BE", "BSB": "BR",
	"BSR": "IQ", "BTS": "SK", "BUD": "HU", "BWN": "BN", "CAI": "EG", "CAN": "CN", "CAW": "BR", "CBR": "AU",
	"CCU": "IN", "CDG": "FR", "CEB": "PH", "CFC": "BR", "CGB": "BR", "CGD": "CN", "CGK": "ID", "CGO": "CN",
	"CGP": "BD", "CGY": "PH", "CHC": "NZ", "CJB": "IN", "CKG": "CN", "CLE": "US", "CLO": "CO", "CLT": "US",
	"CMB": "LK", "CMH": "US", "CNF": "BR", "CNN": "IN", "CNX": "TH", "COK": "IN", "COR": "AR", "CPH": "DK",
	"CPT": "ZA", "CRK": "PH", "CSX": "CN", "CTU": "CN", "CVG": "US", "CWB": "BR", "CZL": "DZ", "CZX": "CN",
	"DAC": "BD", "DAD": "VN", "DAR": "TZ", "DEL": "IN", "DEN": "US", "DFW": "US", "DKR": "SN", "DLA": "CM",
	"DLC": "CN", "DME": "RU", "DMM": "SA", "DOH": "QA", "DPS": "ID", "DTW": "US", "DUB": "IE", "DUR": "ZA",
	"DUS": "DE", "DXB": "AE", "DYU": "TJ", "EBB": "UG", "EBL": "IQ", "EVN": "AM", "EWR": "US", "EZE": "AR",
	"FCO": "IT", "FIH": "CD", "FLN": "BR", "FOC": "CN", "FOR": "BR", "FRA": "DE", "FRU": "KG", "FSD": "US",
	"FUK": "JP", "FUO": "CN", "GBE": "BW", "GDL": "MX", "GEO": "GY", "GIG": "BR", "GND": "GD", "GOT": "SE",
	"GRU": "BR", "GUA": "GT", "GUM": "GU", "GVA": "CH", "GYD": "AZ", "GYE": "EC", "GYN": "BR", "HAK": "CN",
	"HAM": "DE", "HAN": "VN", "HBA": "AU", "HEL": "FI", "HFA": "IL", "HGH": "CN", "HKG": "HK", "HNL": "US",
	"HRE": "ZW", "HYD": "IN", "HYN": "CN", "IAD": "US", "IAH": "US", "ICN": "KR", "IND": "US", "ISB": "PK",
	"IST": "TR", "ISU": "IQ", "IXC": "IN", "JAX": "US", "JDO": "BR", "JED": "SA", "JIB": "DJ", "JNB": "ZA",
	"JOG": "ID", "JOI": "BR", "JRG": "IN", "JXG": "CN", "KBP": "UA", "KCH": "MY", "KEF": "IS", "KGL": "RW",
	"KHH": "TW", "KHI": "PK", "KHN": "CN", "KIN": "JM", "KIV": "MD", "KIX": "JP", "KMG": "CN", "KNU": "IN",
	"KTM": "NP", "KUL": "MY", "KWE": "CN", "KWI": "KW", "LAD": "AO", "LAS": "US", "LAX": "US", "LCA": "CY",
	"LED": "RU", "LHE": "PK", "LHR": "GB", "LHW": "CN", "LIM": "PE", "LIS": "PT", "LJU": "SI", "LLK": "AZ",
	"LLW": "MW", "LOS": "NG", "LPB": "BO", "LUH": "IN", "LUN": "ZM", "LUX": "LU", "LYA": "CN", "LYS": "FR",
	"MAA": "IN", "MAD": "ES", "MAN": "GB", "MAO": "BR", "MBA": "KE", "MCI": "US", "MCT": "OM", "MDE": "CO",
	"MEL": "AU", "MEM": "US", "MEX": "MX", "MFM": "MO", "MIA": "US", "MLA": "MT", "MLE": "MV", "MLG": "ID",
	"MNL": "PH", "MPM": "MZ", "MRS": "FR", "MRU": "MU", "MSP": "US", "MSQ": "BY", "MUC": "DE", "MXP": "IT",
	"NAG": "IN", "NBO": "KE", "NJF": "IQ", "NOU": "NC", "NQN": "AR", "NQZ": "KZ", "NRT": "JP", "NVT": "BR",
	"OKA": "JP", "OKC": "US", "OMA": "US", "ORD": "US", "ORF": "US", "ORN": "DZ", "OSL": "NO", "OTP": "RO",
	"OUA": "BF", "PAT": "IN", "PBH": "BT", "PBM": "SR", "PDX": "US", "PER": "AU", "PHL": "US", "PHX": "US",
	"PIT": "US", "PKX": "CN", "PMO": "IT", "PMW": "BR", "PNH": "KH", "PNQ": "IN", "POA": "BR", "POS": "TT",
	"PPT": "PF", "PRG": "CZ", "PTY": "PA", "QRO": "MX", "QWJ": "BR", "RAO": "BR", "RDU": "US", "REC": "BR",
	"RIC": "US", "RIX": "LV", "RUH": "SA", "RUN": "RE", "SAN": "US", "SAP": "HN", "SAT": "US", "SCL": "CL",
	"SDQ": "DO", "SEA": "US", "SFO": "US", "SGN": "VN", "SHA": "CN", "SIN": "SG", "SJC": "US", "SJK": "BR",
	"SJO": "CR", "SJP": "BR", "SJU": "PR", "SJW": "CN", "SKG": "GR", "SKP": "MK", "SLC": "US", "SMF": "US",
	"SOD": "BR", "SOF": "BG", "SSA": "BR", "STI": "DO", "STL": "US", "STR": "DE", "SUV": "FJ", "SYD": "AU",
	"SZX": "CN", "TAO": "CN", "TBS": "GE", "TEN": "CN", "TGU": "HN", "TIA": "AL", "TLH": "US", "TLL": "EE",
	"TLV": "IL", "TNA": "CN", "TNR": "MG", "TPA": "US", "TPE": "TW", "TUN": "TN", "TXL": "DE", "TYN": "CN",
	"UDI": "BR", "UDR": "IN", "UIO": "EC", "ULN": "MN", "URT": "TH", "VCP": "BR", "VIE": "AT", "VIX": "BR",
	"VNO": "LT", "VTE": "LA", "WAW": "PL", "WDH": "NA", "WLG": "NZ", "WRO": "PL", "XAP": "BR", "XFN": "CN",
	"XIY": "CN", "XNH": "IQ", "YHZ": "CA", "YUL": "CA", "YVR": "CA", "YWG": "CA", "YXE": "CA", "YYC": "CA",
	"YYZ": "CA", "ZAG": "HR", "ZDM": "PS", "ZRH": "CH",
}
