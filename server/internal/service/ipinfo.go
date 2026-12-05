package service

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// IPInfoEndpoint 是登录通知里反查 IP 归属地的公共服务（uapis）。
//
// 选择理由：登录通知是给用户看的「是不是我本人登录」，地点与运营商是最直观的线索；
// 该接口不需要鉴权、单次返回 region/isp，两个站点共用同一口径，便于邮件文案一致。
const IPInfoEndpoint = "https://uapis.cn/api/v1/network/ipinfo"

// ipInfoTimeout 单次查询上限：登录通知是异步发的，慢查询直接放弃、用空值兜底，
// 绝不因为第三方接口卡住而拖长 goroutine 生命周期。
const ipInfoTimeout = 4 * time.Second

// ipInfoCacheTTL 缓存时长：同一 IP 的归属地基本不变，缓存能挡掉同一用户反复登录的重复请求。
const ipInfoCacheTTL = 30 * time.Minute

// IPLocation 是登录通知里展示的归属地。
//
// Region 形如「中国 江苏 南京」（接口原样返回，空格分隔），ISP 形如「中国电信」。
type IPLocation struct {
	Region string
	ISP    string
}

// String 拼成「中国 江苏 南京 · 中国电信」；两者都为空时返回空串。
func (l IPLocation) String() string {
	switch {
	case l.Region == "" && l.ISP == "":
		return ""
	case l.ISP == "":
		return l.Region
	case l.Region == "":
		return l.ISP
	default:
		return l.Region + " · " + l.ISP
	}
}

// ipInfoResponse 是 uapis 的返回结构（只取用得到的字段）。
type ipInfoResponse struct {
	IP     string `json:"ip"`
	Region string `json:"region"`
	ISP    string `json:"isp"`
	ASN    string `json:"asn"`
	LLC    string `json:"llc"`
}

var (
	ipInfoClient = &http.Client{Timeout: ipInfoTimeout}

	ipInfoCacheMu sync.Mutex
	ipInfoCache   = make(map[string]ipInfoCacheEntry)
)

type ipInfoCacheEntry struct {
	Location IPLocation
	Expires  time.Time
}

// LookupIPLocation 查询 IP 归属地（带 30 分钟进程内缓存）。
//
// 任何失败都返回空 IPLocation 与 nil error —— 登录通知不能因为查询失败就不发，
// 文案里地点缺失只是少一行信息，比整封不发更友好。
func LookupIPLocation(ip string) IPLocation {
	ip = strings.TrimSpace(ip)
	if ip == "" || isReservedIP(ip) {
		return IPLocation{}
	}

	ipInfoCacheMu.Lock()
	if e, ok := ipInfoCache[ip]; ok && time.Now().Before(e.Expires) {
		ipInfoCacheMu.Unlock()
		return e.Location
	}
	ipInfoCacheMu.Unlock()

	loc, err := fetchIPLocation(ip)
	if err != nil {
		return IPLocation{}
	}

	ipInfoCacheMu.Lock()
	ipInfoCache[ip] = ipInfoCacheEntry{Location: loc, Expires: time.Now().Add(ipInfoCacheTTL)}
	// 简单容量控制：缓存放太大没必要，超过 2048 条随机清一半（登录通知频率很低）。
	if len(ipInfoCache) > 2048 {
		for k := range ipInfoCache {
			delete(ipInfoCache, k)
			if len(ipInfoCache) <= 1024 {
				break
			}
		}
	}
	ipInfoCacheMu.Unlock()

	return loc
}

// fetchIPLocation 真正发一次 HTTP 请求。
func fetchIPLocation(ip string) (IPLocation, error) {
	ctx, cancel := context.WithTimeout(context.Background(), ipInfoTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, IPInfoEndpoint+"?ip="+ip, nil)
	if err != nil {
		return IPLocation{}, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := ipInfoClient.Do(req)
	if err != nil {
		return IPLocation{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return IPLocation{}, errors.New("ipinfo status " + resp.Status)
	}

	var out ipInfoResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return IPLocation{}, err
	}
	return IPLocation{
		Region: cleanRegion(out.Region),
		ISP:    normalizeISP(out.ISP),
	}, nil
}

// cleanRegion 把「中国 江苏 南京」这类空格分隔的地址压成单行，去掉「保留」这类占位值。
func cleanRegion(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\u00a0", " "))
	if s == "" {
		return ""
	}
	fields := strings.Fields(s)
	keep := make([]string, 0, len(fields))
	for _, f := range fields {
		switch f {
		case "保留", "未知", "未知地区", "-":
			continue
		}
		keep = append(keep, f)
	}
	if len(keep) == 0 {
		return ""
	}
	return strings.Join(keep, " ")
}

// normalizeISP 把接口返回的运营商名（常是英文公司名）收成用户看得懂的中文。
//
// 认不出来就原样返回（去掉 IDC/AS 之类的噪声前缀），不做猜测。
func normalizeISP(s string) string {
	raw := strings.TrimSpace(s)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	switch {
	case containsAny(lower, "telecommunications", "chinanet", "china telecom", "chinatelecom", "telecom"):
		return "中国电信"
	case containsAny(lower, "unicom", "cucc", "china169"):
		return "中国联通"
	case containsAny(lower, "chinamobile", "china mobile", "cmcc", "cmnet"):
		return "中国移动"
	case containsAny(lower, "cernet", "education network"):
		return "教育网"
	case containsAny(lower, "google"):
		return "Google"
	case containsAny(lower, "cloudflare"):
		return "Cloudflare"
	case containsAny(lower, "amazon", "aws"):
		return "Amazon"
	case containsAny(lower, "alibaba", "aliyun"):
		return "阿里云"
	case containsAny(lower, "tencent"):
		return "腾讯云"
	case containsAny(lower, "huawei"):
		return "华为云"
	case containsAny(lower, "microsoft", "azure"):
		return "Microsoft"
	case lower == "未知" || lower == "unknown":
		return ""
	}
	// 去掉「IDC, 」这类前缀，只留主体名。
	if idx := strings.LastIndex(raw, ", "); idx >= 0 {
		raw = strings.TrimSpace(raw[idx+2:])
	}
	return raw
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// isReservedIP 判断是否内网/回环/保留地址：这些地址查归属地没有意义，直接跳过远程调用。
func isReservedIP(ip string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return true
	}
	return parsed.IsLoopback() || parsed.IsPrivate() || parsed.IsLinkLocalUnicast() || parsed.IsUnspecified()
}
