package main

import (
	"io"
	"vward/internal/dnsfilter"
)

type adsList struct {
	Name, URL string
	Max, Min  int
}

// User-selected standard list; no automatic tier switching.
var adsBase = adsList{"normal", "https://raw.githubusercontent.com/hagezi/dns-blocklists/main/wildcard/multi-onlydomains.txt", 260000, 10000}

func adsParseDomains(r io.Reader, max, min int) (*dnsfilter.Policy, int, error) {
	return dnsfilter.ParseDomains(r, max, min)
}

// APM hostnames listed by HaGeZi Multi NORMAL on 2026-12-28. Apply only
// to the HONOR profile; do not block the whole Hihonor/Huawei cloud.
const adsHonorRules = `block exact apm.yun.hihonor.com
block exact apm-ap.yun.hihonor.com
block exact apm-eu.yun.hihonor.com
block exact apm-fr.yun.hihonor.com
block exact apm-ru.yun.hihonor.com
block exact apm-sg.yun.hihonor.com
`
