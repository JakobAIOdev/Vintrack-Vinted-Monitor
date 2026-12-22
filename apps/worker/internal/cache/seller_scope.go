package cache

import "strings"

// sharedSellerDomains lists the marketplaces that share one member directory:
// the same seller ID is the same member, with the same country and feedback, on
// each of them. The UK and US sites are deliberately absent, as are regions
// where this has not been observed; those keep their own cache entries.
var sharedSellerDomains = map[string]bool{
	"www.vinted.de": true, "www.vinted.fr": true, "www.vinted.it": true,
	"www.vinted.es": true, "www.vinted.nl": true, "www.vinted.be": true,
	"www.vinted.pl": true, "www.vinted.pt": true, "www.vinted.cz": true,
	"www.vinted.se": true, "www.vinted.ro": true,
}

// SellerScope returns the cache namespace for a seller on domain, so a profile
// fetched through one marketplace also serves its siblings.
func SellerScope(domain string) string {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if sharedSellerDomains[domain] {
		return "eu"
	}
	return domain
}
