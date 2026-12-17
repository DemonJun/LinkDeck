package parser

import (
	"fmt"
	"regexp"
	"strings"

	"linkdeck/internal/security"
)

type countryEntry struct {
	Flag string
	Code string
	ZH   string
	Full string
}

// Complete 189-entry country table ported from DemonJun/Files scripts/rename.js.
var countryTable = []countryEntry{
	{"🇭🇰", "HK", "香港", "Hong Kong"},
	{"🇲🇴", "MO", "澳门", "Macao"},
	{"🇨🇳", "TW", "台湾", "Taiwan"},
	{"🇯🇵", "JP", "日本", "Japan"},
	{"🇰🇷", "KR", "韩国", "Korea"},
	{"🇸🇬", "SG", "新加坡", "Singapore"},
	{"🇺🇸", "US", "美国", "United States"},
	{"🇬🇧", "GB", "英国", "United Kingdom"},
	{"🇫🇷", "FR", "法国", "France"},
	{"🇩🇪", "DE", "德国", "Germany"},
	{"🇦🇺", "AU", "澳大利亚", "Australia"},
	{"🇦🇪", "AE", "阿联酋", "Dubai"},
	{"🇦🇫", "AF", "阿富汗", "Afghanistan"},
	{"🇦🇱", "AL", "阿尔巴尼亚", "Albania"},
	{"🇩🇿", "DZ", "阿尔及利亚", "Algeria"},
	{"🇦🇴", "AO", "安哥拉", "Angola"},
	{"🇦🇷", "AR", "阿根廷", "Argentina"},
	{"🇦🇲", "AM", "亚美尼亚", "Armenia"},
	{"🇦🇹", "AT", "奥地利", "Austria"},
	{"🇦🇿", "AZ", "阿塞拜疆", "Azerbaijan"},
	{"🇧🇭", "BH", "巴林", "Bahrain"},
	{"🇧🇩", "BD", "孟加拉国", "Bangladesh"},
	{"🇧🇾", "BY", "白俄罗斯", "Belarus"},
	{"🇧🇪", "BE", "比利时", "Belgium"},
	{"🇧🇿", "BZ", "伯利兹", "Belize"},
	{"🇧🇯", "BJ", "贝宁", "Benin"},
	{"🇧🇹", "BT", "不丹", "Bhutan"},
	{"🇧🇴", "BO", "玻利维亚", "Bolivia"},
	{"🇧🇦", "BA", "波斯尼亚和黑塞哥维那", "Bosnia and Herzegovina"},
	{"🇧🇼", "BW", "博茨瓦纳", "Botswana"},
	{"🇧🇷", "BR", "巴西", "Brazil"},
	{"🇻🇬", "VG", "英属维京群岛", "British Virgin Islands"},
	{"🇧🇳", "BN", "文莱", "Brunei"},
	{"🇧🇬", "BG", "保加利亚", "Bulgaria"},
	{"🇧🇫", "BF", "布基纳法索", "Burkina-faso"},
	{"🇧🇮", "BI", "布隆迪", "Burundi"},
	{"🇰🇭", "KH", "柬埔寨", "Cambodia"},
	{"🇨🇲", "CM", "喀麦隆", "Cameroon"},
	{"🇨🇦", "CA", "加拿大", "Canada"},
	{"🇨🇻", "CV", "佛得角", "CapeVerde"},
	{"🇰🇾", "KY", "开曼群岛", "CaymanIslands"},
	{"🇨🇫", "CF", "中非共和国", "Central African Republic"},
	{"🇹🇩", "TD", "乍得", "Chad"},
	{"🇨🇱", "CL", "智利", "Chile"},
	{"🇨🇴", "CO", "哥伦比亚", "Colombia"},
	{"🇰🇲", "KM", "科摩罗", "Comoros"},
	{"🇨🇬", "CG", "刚果(布)", "Congo-Brazzaville"},
	{"🇨🇩", "CD", "刚果(金)", "Congo-Kinshasa"},
	{"🇨🇷", "CR", "哥斯达黎加", "CostaRica"},
	{"🇭🇷", "HR", "克罗地亚", "Croatia"},
	{"🇨🇾", "CY", "塞浦路斯", "Cyprus"},
	{"🇨🇿", "CZ", "捷克", "Czech Republic"},
	{"🇩🇰", "DK", "丹麦", "Denmark"},
	{"🇩🇯", "DJ", "吉布提", "Djibouti"},
	{"🇩🇴", "DO", "多米尼加共和国", "Dominican Republic"},
	{"🇪🇨", "EC", "厄瓜多尔", "Ecuador"},
	{"🇪🇬", "EG", "埃及", "Egypt"},
	{"🇸🇻", "SV", "萨尔瓦多", "EISalvador"},
	{"🇬🇶", "GQ", "赤道几内亚", "Equatorial Guinea"},
	{"🇪🇷", "ER", "厄立特里亚", "Eritrea"},
	{"🇪🇪", "EE", "爱沙尼亚", "Estonia"},
	{"🇪🇹", "ET", "埃塞俄比亚", "Ethiopia"},
	{"🇫🇯", "FJ", "斐济", "Fiji"},
	{"🇫🇮", "FI", "芬兰", "Finland"},
	{"🇬🇦", "GA", "加蓬", "Gabon"},
	{"🇬🇲", "GM", "冈比亚", "Gambia"},
	{"🇬🇪", "GE", "格鲁吉亚", "Georgia"},
	{"🇬🇭", "GH", "加纳", "Ghana"},
	{"🇬🇷", "GR", "希腊", "Greece"},
	{"🇬🇱", "GL", "格陵兰", "Greenland"},
	{"🇬🇹", "GT", "危地马拉", "Guatemala"},
	{"🇬🇳", "GN", "几内亚", "Guinea"},
	{"🇬🇾", "GY", "圭亚那", "Guyana"},
	{"🇭🇹", "HT", "海地", "Haiti"},
	{"🇭🇳", "HN", "洪都拉斯", "Honduras"},
	{"🇭🇺", "HU", "匈牙利", "Hungary"},
	{"🇮🇸", "IS", "冰岛", "Iceland"},
	{"🇮🇳", "IN", "印度", "India"},
	{"🇮🇩", "ID", "印尼", "Indonesia"},
	{"🇮🇷", "IR", "伊朗", "Iran"},
	{"🇮🇶", "IQ", "伊拉克", "Iraq"},
	{"🇮🇪", "IE", "爱尔兰", "Ireland"},
	{"🇮🇲", "IM", "马恩岛", "Isle of Man"},
	{"🇮🇱", "IL", "以色列", "Israel"},
	{"🇮🇹", "IT", "意大利", "Italy"},
	{"🇨🇮", "CI", "科特迪瓦", "Ivory Coast"},
	{"🇯🇲", "JM", "牙买加", "Jamaica"},
	{"🇯🇴", "JO", "约旦", "Jordan"},
	{"🇰🇿", "KZ", "哈萨克斯坦", "Kazakstan"},
	{"🇰🇪", "KE", "肯尼亚", "Kenya"},
	{"🇰🇼", "KW", "科威特", "Kuwait"},
	{"🇰🇬", "KG", "吉尔吉斯斯坦", "Kyrgyzstan"},
	{"🇱🇦", "LA", "老挝", "Laos"},
	{"🇱🇻", "LV", "拉脱维亚", "Latvia"},
	{"🇱🇧", "LB", "黎巴嫩", "Lebanon"},
	{"🇱🇸", "LS", "莱索托", "Lesotho"},
	{"🇱🇷", "LR", "利比里亚", "Liberia"},
	{"🇱🇾", "LY", "利比亚", "Libya"},
	{"🇱🇹", "LT", "立陶宛", "Lithuania"},
	{"🇱🇺", "LU", "卢森堡", "Luxembourg"},
	{"🇲🇰", "MK", "马其顿", "Macedonia"},
	{"🇲🇬", "MG", "马达加斯加", "Madagascar"},
	{"🇲🇼", "MW", "马拉维", "Malawi"},
	{"🇲🇾", "MY", "马来", "Malaysia"},
	{"🇲🇻", "MV", "马尔代夫", "Maldives"},
	{"🇲🇱", "ML", "马里", "Mali"},
	{"🇲🇹", "MT", "马耳他", "Malta"},
	{"🇲🇷", "MR", "毛利塔尼亚", "Mauritania"},
	{"🇲🇺", "MU", "毛里求斯", "Mauritius"},
	{"🇲🇽", "MX", "墨西哥", "Mexico"},
	{"🇲🇩", "MD", "摩尔多瓦", "Moldova"},
	{"🇲🇨", "MC", "摩纳哥", "Monaco"},
	{"🇲🇳", "MN", "蒙古", "Mongolia"},
	{"🇲🇪", "ME", "黑山共和国", "Montenegro"},
	{"🇲🇦", "MA", "摩洛哥", "Morocco"},
	{"🇲🇿", "MZ", "莫桑比克", "Mozambique"},
	{"🇲🇲", "MM", "缅甸", "Myanmar(Burma)"},
	{"🇳🇦", "NA", "纳米比亚", "Namibia"},
	{"🇳🇵", "NP", "尼泊尔", "Nepal"},
	{"🇳🇱", "NL", "荷兰", "Netherlands"},
	{"🇳🇿", "NZ", "新西兰", "New Zealand"},
	{"🇳🇮", "NI", "尼加拉瓜", "Nicaragua"},
	{"🇳🇪", "NE", "尼日尔", "Niger"},
	{"🇳🇬", "NG", "尼日利亚", "Nigeria"},
	{"🇰🇵", "KP", "朝鲜", "NorthKorea"},
	{"🇳🇴", "NO", "挪威", "Norway"},
	{"🇴🇲", "OM", "阿曼", "Oman"},
	{"🇵🇰", "PK", "巴基斯坦", "Pakistan"},
	{"🇵🇦", "PA", "巴拿马", "Panama"},
	{"🇵🇾", "PY", "巴拉圭", "Paraguay"},
	{"🇵🇪", "PE", "秘鲁", "Peru"},
	{"🇵🇭", "PH", "菲律宾", "Philippines"},
	{"🇵🇹", "PT", "葡萄牙", "Portugal"},
	{"🇵🇷", "PR", "波多黎各", "PuertoRico"},
	{"🇶🇦", "QA", "卡塔尔", "Qatar"},
	{"🇷🇴", "RO", "罗马尼亚", "Romania"},
	{"🇷🇺", "RU", "俄罗斯", "Russia"},
	{"🇷🇼", "RW", "卢旺达", "Rwanda"},
	{"🇸🇲", "SM", "圣马力诺", "SanMarino"},
	{"🇸🇦", "SA", "沙特阿拉伯", "SaudiArabia"},
	{"🇸🇳", "SN", "塞内加尔", "Senegal"},
	{"🇷🇸", "RS", "塞尔维亚", "Serbia"},
	{"🇸🇱", "SL", "塞拉利昂", "SierraLeone"},
	{"🇸🇰", "SK", "斯洛伐克", "Slovakia"},
	{"🇸🇮", "SI", "斯洛文尼亚", "Slovenia"},
	{"🇸🇴", "SO", "索马里", "Somalia"},
	{"🇿🇦", "ZA", "南非", "SouthAfrica"},
	{"🇪🇸", "ES", "西班牙", "Spain"},
	{"🇱🇰", "LK", "斯里兰卡", "SriLanka"},
	{"🇸🇩", "SD", "苏丹", "Sudan"},
	{"🇸🇷", "SR", "苏里南", "Suriname"},
	{"🇸🇿", "SZ", "斯威士兰", "Swaziland"},
	{"🇸🇪", "SE", "瑞典", "Sweden"},
	{"🇨🇭", "CH", "瑞士", "Switzerland"},
	{"🇸🇾", "SY", "叙利亚", "Syria"},
	{"🇹🇯", "TJ", "塔吉克斯坦", "Tajikstan"},
	{"🇹🇿", "TZ", "坦桑尼亚", "Tanzania"},
	{"🇹🇭", "TH", "泰国", "Thailand"},
	{"🇹🇬", "TG", "多哥", "Togo"},
	{"🇹🇴", "TO", "汤加", "Tonga"},
	{"🇹🇹", "TT", "特立尼达和多巴哥", "TrinidadandTobago"},
	{"🇹🇳", "TN", "突尼斯", "Tunisia"},
	{"🇹🇷", "TR", "土耳其", "Turkey"},
	{"🇹🇲", "TM", "土库曼斯坦", "Turkmenistan"},
	{"🇻🇮", "VI", "美属维尔京群岛", "U.S.Virgin Islands"},
	{"🇺🇬", "UG", "乌干达", "Uganda"},
	{"🇺🇦", "UA", "乌克兰", "Ukraine"},
	{"🇺🇾", "UY", "乌拉圭", "Uruguay"},
	{"🇺🇿", "UZ", "乌兹别克斯坦", "Uzbekistan"},
	{"🇻🇪", "VE", "委内瑞拉", "Venezuela"},
	{"🇻🇳", "VN", "越南", "Vietnam"},
	{"🇾🇪", "YE", "也门", "Yemen"},
	{"🇿🇲", "ZM", "赞比亚", "Zambia"},
	{"🇿🇼", "ZW", "津巴布韦", "Zimbabwe"},
	{"🇦🇩", "AD", "安道尔", "Andorra"},
	{"🇷🇪", "RE", "留尼汪", "Reunion"},
	{"🇵🇱", "PL", "波兰", "Poland"},
	{"🇬🇺", "GU", "关岛", "Guam"},
	{"🇻🇦", "VA", "梵蒂冈", "Vatican"},
	{"🇱🇮", "LI", "列支敦士登", "Liechtensteins"},
	{"🇨🇼", "CW", "库拉索", "Curacao"},
	{"🇸🇨", "SC", "塞舌尔", "Seychelles"},
	{"🇦🇶", "AQ", "南极", "Antarctica"},
	{"🇬🇮", "GI", "直布罗陀", "Gibraltar"},
	{"🇨🇺", "CU", "古巴", "Cuba"},
	{"🇫🇴", "FO", "法罗群岛", "Faroe Islands"},
	{"🇦🇽", "AX", "奥兰群岛", "Ahvenanmaa"},
	{"🇧🇲", "BM", "百慕达", "Bermuda"},
	{"🇹🇱", "TL", "东帝汶", "Timor-Leste"},
}

type preRule struct {
	re          *regexp.Regexp
	replacement string
	skipIfAfter string // Optional guard replacing JS negative lookahead
}

var renamePreRules = []preRule{
	{re: regexp.MustCompile(`UK`), replacement: "GB"},
	{re: regexp.MustCompile(`BGP`), replacement: "B-G-P"},
	{re: regexp.MustCompile(`Moscow`), replacement: "Russia Moscow"},
	{re: regexp.MustCompile(`Chuncheon|Seoul`), replacement: "Korea Chuncheon"},
	{re: regexp.MustCompile(`(?i)Hongkong|HONG KONG`), replacement: "Hong Kong"},
	{re: regexp.MustCompile(`London|Great Britain`), replacement: "United Kingdom London"},
	{re: regexp.MustCompile(`United Arab Emirates`), replacement: "Dubai United Arab Emirates"},
	{re: regexp.MustCompile(`(台|Tai\s?wan|TW).*?🇨🇳|🇨🇳.*?(台|Tai\s?wan|TW)`), replacement: "Taiwan TW 台湾 🇹🇼"},
	{re: regexp.MustCompile(`USA|Los Angeles|San Jose|Silicon Valley|Michigan`), replacement: "United States"},
	{re: regexp.MustCompile(`澳洲|墨尔本|悉尼|土澳|(深|沪|呼|京|广|杭)澳`), replacement: "澳大利亚"},
	{re: regexp.MustCompile(`法兰克福|滬德`), replacement: "德国"},
	{re: regexp.MustCompile(`(深|沪|呼|京|广|杭)德`), replacement: "德国", skipIfAfter: "I线"},
	{re: regexp.MustCompile(`(深|沪|呼|京|广|杭)港`), replacement: "香港", skipIfAfter: "I线"},
	{re: regexp.MustCompile(`东京|大坂|大阪`), replacement: "日本"},
	{re: regexp.MustCompile(`(深|沪|呼|京|广|杭|中|辽)日`), replacement: "日本", skipIfAfter: "I线"},
	{re: regexp.MustCompile(`狮城|(深|沪|呼|京|广|杭)新`), replacement: "新加坡"},
	{re: regexp.MustCompile(`(深|沪|呼|京|广|杭)美|波特兰|芝加哥|哥伦布|纽约|硅谷|俄勒冈|西雅图|美國`), replacement: "美国"},
	{re: regexp.MustCompile(`波黑共和国`), replacement: "波斯尼亚和黑塞哥维那"},
	{re: regexp.MustCompile(`印度尼西亚|雅加达`), replacement: "印尼"},
	{re: regexp.MustCompile(`孟买`), replacement: "印度"},
	{re: regexp.MustCompile(`迪拜|阿拉伯联合酋长国`), replacement: "阿联酋"},
	{re: regexp.MustCompile(`孟加拉`), replacement: "孟加拉国"},
	{re: regexp.MustCompile(`捷克共和国`), replacement: "捷克"},
	{re: regexp.MustCompile(`新台|新北`), replacement: "台湾"},
	{re: regexp.MustCompile(`Taipei`), replacement: "Taiwan"},
	{re: regexp.MustCompile(`春川|韩|首尔|韓國`), replacement: "韩国"},
	{re: regexp.MustCompile(`Tokyo|Osaka`), replacement: "Japan"},
	{re: regexp.MustCompile(`伦敦`), replacement: "英国"},
	{re: regexp.MustCompile(`Mumbai`), replacement: "India"},
	{re: regexp.MustCompile(`Frankfurt`), replacement: "Germany"},
	{re: regexp.MustCompile(`Zurich`), replacement: "Switzerland"},
	{re: regexp.MustCompile(`莫斯科`), replacement: "俄罗斯"},
	{re: regexp.MustCompile(`伊斯坦布尔`), replacement: "土耳其"},
	{re: regexp.MustCompile(`泰國|曼谷`), replacement: "泰国"},
	{re: regexp.MustCompile(`巴黎`), replacement: "法国"},
	{re: regexp.MustCompile(`(?i)\d\s?GB`), replacement: "G"},
	{re: regexp.MustCompile(`(?i)esnc`), replacement: "Esnc"},
	{re: regexp.MustCompile(`(?i)网易云|netease\s*music`), replacement: "NetEase Music"},
}

var homeBracketRe = regexp.MustCompile(`^Home\s*\[\d+\]`)

// preprocessName applies rename.js rurekey normalization.
func preprocessName(raw string) string {
	s := raw
	for _, r := range renamePreRules {
		if r.skipIfAfter != "" {
			loc := r.re.FindStringIndex(s)
			if loc == nil {
				continue
			}
			after := s[loc[1]:]
			if strings.ContainsAny(after, r.skipIfAfter) {
				continue
			}
		}
		s = r.re.ReplaceAllString(s, r.replacement)
	}
	// Handle `台(?!.*线)` separately without RE2 lookahead
	if idx := strings.Index(s, "台"); idx >= 0 && !strings.Contains(s, "台湾") {
		if !strings.Contains(s[idx:], "线") {
			s = strings.Replace(s, "台", "台湾", 1)
		}
	}
	return s
}

// matchCountry follows rename.js lookup priority: ZH -> Flag -> Full English -> 2-letter EN code.
func matchCountry(normalized string) (countryEntry, bool) {
	// 1. Chinese name (ZH)
	for _, c := range countryTable {
		if strings.Contains(normalized, c.ZH) {
			return c, true
		}
	}
	// 2. Flag emoji (FG)
	for _, c := range countryTable {
		if strings.Contains(normalized, c.Flag) {
			return c, true
		}
	}
	// 3. Full English name (QC)
	for _, c := range countryTable {
		if strings.Contains(normalized, c.Full) {
			return c, true
		}
	}
	// 4. 2-letter ISO code (EN)
	for _, c := range countryTable {
		if strings.Contains(normalized, c.Code) {
			return c, true
		}
	}
	return countryEntry{}, false
}

// RenameResult holds the standardized renamed display name and canonical region code.
type RenameResult struct {
	Renamed string
	Region  string
}

// RenameBatch applies rename.js (`#flag&name=<prefix>`) to an ordered list of original names:
// Format: `<flag> <prefix> <中文地区> <01..NN>` (prefix omitted if empty), preserving group order.
// Nodes that don't match any known country are kept safely (equivalent to `nm`) with `🇨🇳 <prefix> <原名>`.
func RenameBatch(originalNames []string, prefix string) []RenameResult {
	cleanPrefix := strings.TrimSpace(security.SanitizeNodeName(prefix))
	if strings.TrimSpace(prefix) == "" {
		cleanPrefix = ""
	}

	type baseItem struct {
		base   string
		region string
	}
	bases := make([]baseItem, len(originalNames))
	for i, orig := range originalNames {
		sanitizedOrig := security.SanitizeNodeName(orig)
		norm := preprocessName(sanitizedOrig)
		if c, ok := matchCountry(norm); ok {
			flag := c.Flag
			if flag == "🇹🇼" {
				flag = "🇨🇳"
			}
			parts := []string{flag}
			if cleanPrefix != "" {
				parts = append(parts, cleanPrefix)
			}
			parts = append(parts, c.ZH)
			code := c.Code
			if code == "GB" {
				code = "UK"
			}
			bases[i] = baseItem{
				base:   strings.Join(parts, " "),
				region: code,
			}
		} else {
			fallback := sanitizedOrig
			if homeBracketRe.MatchString(fallback) {
				fallback = strings.TrimSpace(regexp.MustCompile(`\s*\[\d+\]`).ReplaceAllString(fallback, ""))
			}
			parts := []string{"🇨🇳"}
			if cleanPrefix != "" {
				parts = append(parts, cleanPrefix)
			}
			parts = append(parts, fallback)
			bases[i] = baseItem{
				base:   strings.Join(parts, " "),
				region: InferRegion(sanitizedOrig),
			}
		}
	}

	// Sequential 2-digit zero-padded numbering per identical base name (matching rename.js `jxh`).
	counts := make(map[string]int, len(bases))
	out := make([]RenameResult, len(bases))
	for i, b := range bases {
		counts[b.base]++
		out[i] = RenameResult{
			Renamed: fmt.Sprintf("%s %02d", b.base, counts[b.base]),
			Region:  b.region,
		}
	}
	return out
}

// ApplyRenameToParsedNodes sets OriginalName and computes renamed Name & Region for a slice of ParsedNode.
func ApplyRenameToParsedNodes(nodes []ParsedNode, prefix string) {
	if len(nodes) == 0 {
		return
	}
	origs := make([]string, len(nodes))
	for i := range nodes {
		if nodes[i].OriginalName == "" {
			nodes[i].OriginalName = nodes[i].Name
		}
		origs[i] = nodes[i].OriginalName
	}
	renamed := RenameBatch(origs, prefix)
	for i := range nodes {
		nodes[i].Name = renamed[i].Renamed
		nodes[i].Region = renamed[i].Region
	}
}
