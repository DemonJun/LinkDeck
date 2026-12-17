package parser

import (
	"strings"

	"linkdeck/internal/domain"
)

// nonNodeKeywords lists case-insensitive substrings that indicate an airport informational
// banner / quota notice / promo entry rather than a real proxy node.
var nonNodeKeywords = []string{
	// Traffic & quota notices
	"剩余流量",
	"已用流量",
	"流量",
	"套餐",
	"到期",
	"过期",
	"距离下次重置",
	"下次重置",
	"重置时间",
	"剩余天数",
	"traffic",
	"expire",
	"expired",
	"remaining",
	"reset date",

	// Airport / subscription / promo / support banners
	"机场",
	"订阅",
	"官网",
	"网址",
	"永久域名",
	"最新域名",
	"备用域名",
	"最新地址",
	"备用地址",
	"防失联",
	"失联",
	"公告",
	"通知",
	"客服",
	"工单",
	"电报",
	"tg群",
	"交流群",
	"官方群",
	"频道",
	"续费",
	"购买",
	"充值",
	"邀请",
	"返利",
	"教程",
	"使用说明",
	"请更新",
	"节点异常",
	"超时请",
	"建议：",
	"建议:",
	"卡顿请切换",
	"subscription",
	"official site",
	"telegram",
	"notice",
	"renew",
}

// IsNonNodeBanner reports whether a parsed entry is an informational/promo placeholder
// rather than an actual proxy route, returning (true, matchedReason).
func IsNonNodeBanner(name string, p domain.NodeParams) (bool, string) {
	lowerName := strings.ToLower(strings.TrimSpace(name))
	for _, kw := range nonNodeKeywords {
		if strings.Contains(lowerName, kw) {
			return true, "非节点信息条(匹配: " + kw + ")"
		}
	}

	// Placeholder loopback / zero addresses are frequently used by info banners.
	srv := strings.ToLower(strings.TrimSpace(p.Server))
	switch srv {
	case "0.0.0.0", "127.0.0.1", "::", "::1", "localhost":
		return true, "非节点占位地址(" + srv + ")"
	}
	return false, ""
}
