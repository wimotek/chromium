package chromiumsync

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// Cookie represents a Chromium DevTools Protocol Network.Cookie JSON object.
type Cookie map[string]any

// CookiePolicyConfig holds Hub-wide filtering and auto-cleanup rules.
type CookiePolicyConfig struct {
	DomainMode        string   `json:"domain_mode"` // "all", "blacklist", "whitelist"
	DomainList        []string `json:"domain_list"`
	CleanupEnabled    bool     `json:"cleanup_enabled"`
	CleanupMaxAgeDays int      `json:"cleanup_max_age_days"`
	CleanupDomains    []string `json:"cleanup_domains"`
	CleanupKeywords   []string `json:"cleanup_keywords"`
	CleanupSession    bool     `json:"cleanup_session_only"`
}

// CookieKey is the canonical 4-tuple uniqueness key (name, domain, path, partitionKey).
type CookieKey struct {
	Name         string
	Domain       string
	Path         string
	PartitionKey string
}

func strField(c Cookie, key string) string {
	v, ok := c[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	default:
		return fmt.Sprintf("%v", t)
	}
}

func boolField(c Cookie, key string) bool {
	v, ok := c[key]
	if !ok || v == nil {
		return false
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

func floatField(c Cookie, key string) (float64, bool) {
	v, ok := c[key]
	if !ok || v == nil {
		return 0, false
	}
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	default:
		return 0, false
	}
}

// GetCookieKey computes the canonical 4-tuple key for deduplication and diffing.
func GetCookieKey(c Cookie) CookieKey {
	path := strField(c, "path")
	if path == "" {
		path = "/"
	}
	return CookieKey{
		Name:         strField(c, "name"),
		Domain:       strings.ToLower(strings.TrimSpace(strField(c, "domain"))),
		Path:         path,
		PartitionKey: strField(c, "partitionKey"),
	}
}

// NormalizeCookieForCDP produces a CDP Network.setCookies-safe cookie object.
func NormalizeCookieForCDP(c Cookie) (Cookie, bool) {
	name := strField(c, "name")
	domain := strField(c, "domain")
	if name == "" || domain == "" {
		return nil, false
	}

	out := Cookie{
		"name":     name,
		"value":    strField(c, "value"),
		"domain":   domain,
		"path":     strField(c, "path"),
		"secure":   boolField(c, "secure"),
		"httpOnly": boolField(c, "httpOnly"),
	}
	if out["path"] == "" {
		out["path"] = "/"
	}

	if sameSite := strField(c, "sameSite"); sameSite != "" {
		switch sameSite {
		case "Strict", "Lax", "None":
			out["sameSite"] = sameSite
			if sameSite == "None" {
				out["secure"] = true
			}
		}
	}

	if !boolField(c, "session") {
		if exp, ok := floatField(c, "expires"); ok && exp > 0 && !math.IsNaN(exp) && !math.IsInf(exp, 0) {
			out["expires"] = exp
		}
	}

	if priority := strField(c, "priority"); priority != "" {
		out["priority"] = priority
	}
	if sourceScheme := strField(c, "sourceScheme"); sourceScheme != "" {
		out["sourceScheme"] = sourceScheme
	}
	if sp, ok := floatField(c, "sourcePort"); ok && sp > 0 {
		out["sourcePort"] = int(sp)
	}
	if pk, ok := c["partitionKey"]; ok && pk != nil {
		if s, isStr := pk.(string); !isStr || s != "" {
			out["partitionKey"] = pk
		}
	}

	return out, true
}

// MatchDomainRule checks whether a cookie domain matches a rule like ".google.com", "*.google.com", or "google.com".
func MatchDomainRule(cookieDomain, rule string) bool {
	d := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(cookieDomain)), ".")
	r := strings.TrimSpace(strings.ToLower(rule))
	r = strings.TrimPrefix(r, "*.")
	r = strings.TrimPrefix(r, ".")
	if d == "" || r == "" {
		return false
	}
	return d == r || strings.HasSuffix(d, "."+r)
}

// FilterCookiesByDomains filters cookies using mutually exclusive "all", "blacklist", or "whitelist" mode.
func FilterCookiesByDomains(cookies []Cookie, mode string, domains []string) []Cookie {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" || mode == "all" || len(domains) == 0 {
		return cookies
	}
	cleaned := make([]string, 0, len(domains))
	for _, d := range domains {
		if s := strings.TrimSpace(d); s != "" {
			cleaned = append(cleaned, s)
		}
	}
	if len(cleaned) == 0 {
		return cookies
	}

	result := make([]Cookie, 0, len(cookies))
	for _, c := range cookies {
		cd := strField(c, "domain")
		matched := false
		for _, rule := range cleaned {
			if MatchDomainRule(cd, rule) {
				matched = true
				break
			}
		}
		if mode == "whitelist" && matched {
			result = append(result, c)
		} else if mode == "blacklist" && !matched {
			result = append(result, c)
		}
	}
	return result
}

func isCookieNewer(candidate, existing Cookie) bool {
	cExp, cHasExp := floatField(candidate, "expires")
	eExp, eHasExp := floatField(existing, "expires")
	cSess := boolField(candidate, "session") || !cHasExp || cExp <= 0
	eSess := boolField(existing, "session") || !eHasExp || eExp <= 0

	// Prefer persistent cookie with longer expiration over older persistent cookie
	if !cSess && !eSess {
		if cExp > eExp {
			return true
		}
		if cExp < eExp {
			return false
		}
	}
	// Prefer persistent over session cookie when values differ
	if !cSess && eSess {
		return true
	}
	return false
}

// SmartMergeCookies merges cookie slices from multiple nodes, keeping the freshest cookie per 4-tuple key.
func SmartMergeCookies(cookieSets ...[]Cookie) []Cookie {
	merged := make(map[CookieKey]Cookie)
	order := make([]CookieKey, 0)

	for _, set := range cookieSets {
		for _, c := range set {
			norm, ok := NormalizeCookieForCDP(c)
			if !ok {
				continue
			}
			key := GetCookieKey(norm)
			existing, found := merged[key]
			if !found {
				merged[key] = norm
				order = append(order, key)
				continue
			}
			if isCookieNewer(norm, existing) {
				merged[key] = norm
			}
		}
	}

	out := make([]Cookie, 0, len(order))
	for _, k := range order {
		out = append(out, merged[k])
	}
	return out
}

// ComputeCookieDiff returns only the cookies from desired that are missing or changed compared to target.
func ComputeCookieDiff(desired, target []Cookie) []Cookie {
	targetMap := make(map[CookieKey]Cookie, len(target))
	for _, c := range target {
		targetMap[GetCookieKey(c)] = c
	}

	diff := make([]Cookie, 0)
	for _, c := range desired {
		norm, ok := NormalizeCookieForCDP(c)
		if !ok {
			continue
		}
		key := GetCookieKey(norm)
		existing, found := targetMap[key]
		if !found {
			diff = append(diff, norm)
			continue
		}
		if strField(norm, "value") != strField(existing, "value") ||
			boolField(norm, "secure") != boolField(existing, "secure") ||
			boolField(norm, "httpOnly") != boolField(existing, "httpOnly") ||
			strField(norm, "sameSite") != strField(existing, "sameSite") {
			diff = append(diff, norm)
			continue
		}
		nExp, nOk := floatField(norm, "expires")
		eExp, eOk := floatField(existing, "expires")
		if nOk && (!eOk || nExp > eExp+60) {
			diff = append(diff, norm)
		}
	}
	return diff
}

// ShouldCleanupCookie evaluates whether a cookie should be purged based on policy rules.
func ShouldCleanupCookie(c Cookie, policy CookiePolicyConfig, now time.Time) bool {
	if !policy.CleanupEnabled {
		return false
	}

	nowSec := float64(now.Unix())
	exp, hasExp := floatField(c, "expires")
	isSession := boolField(c, "session") || !hasExp || exp <= 0

	if policy.CleanupSession && isSession {
		return true
	}

	// Expired or past max age cutoff
	if !isSession && exp > 0 {
		if exp < nowSec {
			return true
		}
		if policy.CleanupMaxAgeDays > 0 {
			maxFuture := nowSec + float64(policy.CleanupMaxAgeDays)*86400.0
			if exp > maxFuture {
				return false
			}
		}
	}

	cd := strField(c, "domain")
	for _, rule := range policy.CleanupDomains {
		if MatchDomainRule(cd, rule) {
			return true
		}
	}

	nameLower := strings.ToLower(strField(c, "name"))
	domainLower := strings.ToLower(cd)
	for _, kw := range policy.CleanupKeywords {
		k := strings.ToLower(strings.TrimSpace(kw))
		if k != "" && (strings.Contains(nameLower, k) || strings.Contains(domainLower, k)) {
			return true
		}
	}

	return false
}

// BuildCleanupTargets returns the subset of cookies matching cleanup rules.
func BuildCleanupTargets(cookies []Cookie, policy CookiePolicyConfig) []Cookie {
	if !policy.CleanupEnabled {
		return nil
	}
	now := time.Now()
	targets := make([]Cookie, 0)
	for _, c := range cookies {
		if ShouldCleanupCookie(c, policy, now) {
			targets = append(targets, c)
		}
	}
	return targets
}

// DomainCookieSummary aggregates cookie counts for a single domain.
type DomainCookieSummary struct {
	Domain       string `json:"domain"`
	Count        int    `json:"count"`
	SessionCount int    `json:"session_count"`
	ExpiredCount int    `json:"expired_count"`
}

// SummarizeCookiesByDomain groups cookies by normalized domain, sorted by count descending.
func SummarizeCookiesByDomain(cookies []Cookie) []DomainCookieSummary {
	nowSec := float64(time.Now().Unix())
	stats := make(map[string]*DomainCookieSummary)
	for _, c := range cookies {
		dom := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(strField(c, "domain"))), ".")
		if dom == "" {
			dom = "(unknown)"
		}
		entry, ok := stats[dom]
		if !ok {
			entry = &DomainCookieSummary{Domain: dom}
			stats[dom] = entry
		}
		entry.Count++
		exp, hasExp := floatField(c, "expires")
		if boolField(c, "session") || !hasExp || exp <= 0 {
			entry.SessionCount++
		} else if exp < nowSec {
			entry.ExpiredCount++
		}
	}
	out := make([]DomainCookieSummary, 0, len(stats))
	for _, entry := range stats {
		out = append(out, *entry)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Domain < out[j].Domain
	})
	return out
}

