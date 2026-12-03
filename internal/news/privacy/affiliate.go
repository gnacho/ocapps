package privacy

import (
	"net/url"
	"strings"
)

// Parameters whose only purpose is to attribute a commission. They can be
// dropped on any host because outside an affiliate program they mean nothing.
// The list comes from the DandelionSprout "Legitimate URL Shortener Tool"
// filter list (the aff* family of $removeparam rules), which is maintained
// against real sites.
var affiliateParams = []string{
	"aff",
	"aff_id",
	"aff_sub",
	"aff_sub2",
	"aff_sub3",
	"aff_sub4",
	"aff_sub5",
	"afftag",
	"afftrack",
	"affname",
	"affil",
	"afflid",
	"affuid",
	"affid",
	"affiliate",
	"affiliate_id",
	"affiliateid",
	"affiliate_location_id",
	"affiliatecustomid",
	"affiliates_ad_id",
	"aff_short_key",
	"aff_request_id",
	"irmpname",
}

// affiliateRule: affiliate parameters that are only removed on their own
// network. domainTokens match any host carrying that label before the TLD
// (www.amazon.es, smile.amazon.com, ebay.co.uk...).
type affiliateRule struct {
	domainTokens []string
	params       []string
	prefixes     []string
}

var affiliateRules = []affiliateRule{
	{
		// tag is the associate tag, linkCode, ascsubtag and creativeASIN
		// travel with the sponsored store links.
		domainTokens: []string{"amazon", "amzn"},
		params:       []string{"tag", "linkcode", "ascsubtag", "creativeasin", "camp", "creative"},
	},
	{
		domainTokens: []string{"aliexpress"},
		params:       []string{"af", "aff_short_key", "aff_request_id"},
		prefixes:     []string{"aff_", "scm"},
	},
	{
		domainTokens: []string{"ebay"},
		params:       []string{"campid", "customid", "mkcid", "mkrid", "toolid", "mkevt", "siteid"},
	},
	{
		domainTokens: []string{"booking"},
		params:       []string{"aid", "label"},
	},
	{
		domainTokens: []string{"fnac"},
		params:       []string{"origin", "ectrans"},
	},
}

// hostHasToken reports whether the host carries any of the rule tokens before
// the TLD. Labels are compared one by one, so a domain such as
// amazon-casa.example does not match.
func hostHasToken(host string, tokens []string) bool {
	labels := strings.Split(strings.ToLower(strings.TrimSuffix(host, ".")), ".")
	if len(labels) < 2 {
		return false
	}
	for _, label := range labels[:len(labels)-1] {
		for _, token := range tokens {
			if label == token {
				return true
			}
		}
	}
	return false
}

// isAffiliateParam reports whether the parameter is an affiliate one for the
// given host.
func isAffiliateParam(host, param string) bool {
	lower := strings.ToLower(param)
	for _, p := range affiliateParams {
		if lower == p {
			return true
		}
	}
	for _, r := range affiliateRules {
		if !hostHasToken(host, r.domainTokens) {
			continue
		}
		for _, p := range r.params {
			if lower == p {
				return true
			}
		}
		for _, prefix := range r.prefixes {
			if strings.HasPrefix(lower, prefix) {
				return true
			}
		}
	}
	return false
}

// StripAffiliate removes the affiliate parameters of a URL. It returns the
// original URL when it cannot be parsed or when there is nothing to remove.
func StripAffiliate(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.RawQuery == "" {
		return raw
	}
	q := u.Query()
	changed := false
	for param := range q {
		if isAffiliateParam(u.Hostname(), param) {
			q.Del(param)
			changed = true
		}
	}
	if !changed {
		return raw
	}
	u.RawQuery = q.Encode()
	return strings.TrimSuffix(u.String(), "?")
}
