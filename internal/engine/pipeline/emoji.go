package pipeline

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/keleyaa/subweb/internal/engine/ir"
)

type regionFlagRule struct {
	flag string
	re   *regexp.Regexp
}

// Ordered carefully so narrower / multi-character terms (e.g., Indonesia "印度尼西亚")
// match before shorter prefixes (e.g., India "印度"), while uppercase 2/3-letter codes require
// non-ASCII-letter boundaries to prevent false positives in words like "Node", "Plus", or "Trojan".
var regionFlagRules = []regionFlagRule{
	{
		flag: "🇹🇼",
		re:   regexp.MustCompile(`(?i)台湾|台灣|台北|新北|台中|台南|高雄|彰化|新竹|Taiwan|Taipei|(^|[^A-Za-z])(?-i:TW|TWN)([^A-Za-z]|$)`),
	},
	{
		flag: "🇸🇬",
		re:   regexp.MustCompile(`(?i)新加坡|狮城|獅城|Singapore|(^|[^A-Za-z])(?-i:SG|SGP)([^A-Za-z]|$)`),
	},
	{
		flag: "🇯🇵",
		re:   regexp.MustCompile(`(?i)日本|东京|東京|大阪|名古屋|埼玉|福冈|札幌|沪日|广日|京日|Japan|Tokyo|Osaka|(^|[^A-Za-z])(?-i:JP|JPN)([^A-Za-z]|$)`),
	},
	{
		flag: "🇺🇸",
		re:   regexp.MustCompile(`(?i)美国|美國|洛杉矶|洛杉磯|圣何塞|聖荷西|西雅图|西雅圖|芝加哥|达拉斯|纽约|紐約|硅谷|矽谷|凤凰城|亚特兰大|迈阿密|丹佛|波特兰|沪美|广美|United\s*States|Los\s*Angeles|San\s*Jose|San\s*Francisco|Seattle|Chicago|Dallas|New\s*York|Silicon\s*Valley|(^|[^A-Za-z])(?-i:US|USA)([^A-Za-z]|$)`),
	},
	{
		flag: "🇰🇷",
		re:   regexp.MustCompile(`(?i)韩国|韓國|首尔|首爾|仁川|春川|釜山|沪韩|Korea|Seoul|(^|[^A-Za-z])(?-i:KR|KOR)([^A-Za-z]|$)`),
	},
	{
		flag: "🇬🇧",
		re:   regexp.MustCompile(`(?i)英国|英國|伦敦|倫敦|曼彻斯特|爱丁堡|United\s*Kingdom|Great\s*Britain|London|England|(^|[^A-Za-z])(?-i:GB|GBR|UK)([^A-Za-z]|$)`),
	},
	{
		flag: "🇩🇪",
		re:   regexp.MustCompile(`(?i)德国|德國|法兰克福|法蘭克福|慕尼黑|柏林|杜塞尔多夫|Germany|Frankfurt|Munich|Berlin|(^|[^A-Za-z])(?-i:DE|DEU)([^A-Za-z]|$)`),
	},
	{
		flag: "🇫🇷",
		re:   regexp.MustCompile(`(?i)法国|法國|巴黎|马赛|馬賽|France|Paris|Marseille|(^|[^A-Za-z])(?-i:FR|FRA)([^A-Za-z]|$)`),
	},
	{
		flag: "🇳🇱",
		re:   regexp.MustCompile(`(?i)荷兰|荷蘭|阿姆斯特丹|鹿特丹|Netherlands|Holland|Amsterdam|(^|[^A-Za-z])(?-i:NL|NLD)([^A-Za-z]|$)`),
	},
	{
		flag: "🇨🇦",
		re:   regexp.MustCompile(`(?i)加拿大|多伦多|多倫多|温哥华|溫哥華|蒙特利尔|蒙特利爾|渥太华|Canada|Toronto|Vancouver|Montreal|(^|[^A-Za-z])(?-i:CA|CAN)([^A-Za-z]|$)`),
	},
	{
		flag: "🇦🇺",
		re:   regexp.MustCompile(`(?i)澳大利亚|澳大利亞|澳洲|悉尼|雪梨|墨尔本|墨爾本|珀斯|布里斯班|Australia|Sydney|Melbourne|(^|[^A-Za-z])(?-i:AU|AUS)([^A-Za-z]|$)`),
	},
	{
		flag: "🇷🇺",
		re:   regexp.MustCompile(`(?i)俄罗斯|俄羅斯|莫斯科|圣彼得堡|聖彼得堡|伯力|海参崴|新西伯利亚|Russia|Moscow|(^|[^A-Za-z])(?-i:RU|RUS)([^A-Za-z]|$)`),
	},
	{
		flag: "🇮🇩",
		re:   regexp.MustCompile(`(?i)印度尼西亚|印尼|雅加达|巴厘岛|Indonesia|Jakarta|(^|[^A-Za-z])(?-i:ID|IDN)([^A-Za-z]|$)`),
	},
	{
		flag: "🇮🇳",
		re:   regexp.MustCompile(`(?i)印度|孟买|孟買|新德里|班加罗尔|清奈|India|Mumbai|Bangalore|(^|[^A-Za-z])(?-i:IN|IND)([^A-Za-z]|$)`),
	},
	{
		flag: "🇹🇷",
		re:   regexp.MustCompile(`(?i)土耳其|伊斯坦布尔|伊斯坦布爾|安卡拉|Turkey|Türkiye|Istanbul|(^|[^A-Za-z])(?-i:TR|TUR)([^A-Za-z]|$)`),
	},
	{
		flag: "🇦🇷",
		re:   regexp.MustCompile(`(?i)阿根廷|布宜诺斯艾利斯|Argentina|Buenos\s*Aires|(^|[^A-Za-z])(?-i:AR|ARG)([^A-Za-z]|$)`),
	},
	{
		flag: "🇲🇾",
		re:   regexp.MustCompile(`(?i)马来西亚|馬來西亞|吉隆坡|柔佛|新山|Malaysia|Kuala\s*Lumpur|(^|[^A-Za-z])(?-i:MY|MYS)([^A-Za-z]|$)`),
	},
	{
		flag: "🇹🇭",
		re:   regexp.MustCompile(`(?i)泰国|泰國|曼谷|清迈|Thailand|Bangkok|(^|[^A-Za-z])(?-i:TH|THA)([^A-Za-z]|$)`),
	},
	{
		flag: "🇻🇳",
		re:   regexp.MustCompile(`(?i)越南|河内|河內|胡志明|岘港|Vietnam|Viet\s*Nam|Hanoi|Ho\s*Chi\s*Minh|(^|[^A-Za-z])(?-i:VN|VNM)([^A-Za-z]|$)`),
	},
	{
		flag: "🇵🇭",
		re:   regexp.MustCompile(`(?i)菲律宾|菲律賓|马尼拉|馬尼拉|Philippines|Manila|(^|[^A-Za-z])(?-i:PH|PHL)([^A-Za-z]|$)`),
	},
}

func isRegionalIndicator(r rune) bool {
	return r >= 0x1F1E6 && r <= 0x1F1FF
}

// startsWithRegionalFlag reports whether s starts with a Unicode regional-indicator
// flag pair (U+1F1E6..U+1F1FF), including a flag in or after a leading tag.
func startsWithRegionalFlag(s string) bool {
	s = strings.TrimSpace(s)
	for strings.HasPrefix(s, "[") {
		end, depth := 0, 0
		hasFlag, prevRegional := false, false
		for i, ch := range s {
			if ch == '[' {
				depth++
			} else if ch == ']' {
				depth--
				if depth == 0 {
					end = i + 1
					break
				}
			}
			regional := isRegionalIndicator(ch)
			hasFlag = hasFlag || regional && prevRegional
			prevRegional = regional
		}
		if end == 0 {
			break
		}
		if hasFlag {
			return true
		}
		s = strings.TrimSpace(s[end:])
	}
	return hasLeadingFlagPair(s)
}

func hasLeadingFlagPair(s string) bool {
	r1, w1 := utf8.DecodeRuneInString(s)
	if r1 == utf8.RuneError || !isRegionalIndicator(r1) {
		return false
	}
	r2, _ := utf8.DecodeRuneInString(s[w1:])
	return r2 != utf8.RuneError && isRegionalIndicator(r2)
}

// addFlagEmoji prefixes a country/region flag emoji if one is not already present at the start.
func addFlagEmoji(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || startsWithRegionalFlag(trimmed) {
		return trimmed
	}
	if ir.IsHKName(trimmed) {
		if strings.Contains(trimmed, "🇭🇰") {
			return trimmed
		}
		return "🇭🇰 " + trimmed
	}
	for _, rule := range regionFlagRules {
		if rule.re.MatchString(trimmed) {
			return rule.flag + " " + trimmed
		}
	}
	return trimmed
}
