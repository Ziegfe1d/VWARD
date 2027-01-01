package main

import (
	"io"
	"vward/internal/adspolicy"
	"vward/internal/dnsfilter"
)

type adsList struct {
	Name, URL string
	Max, Min  int
}

// Compile-time aliases preserve internal callers and tests; no new runtime layer.
const adsBaseSHA256 = adspolicy.BaseSHA256

var adsBase = adsList{"pro", "https://raw.githubusercontent.com/hagezi/dns-blocklists/94496b9731cb83671295f2903556b3d98c503370/wildcard/pro-onlydomains.txt", 260000, 10000}

func adsParseDomains(r io.Reader, max, min int) (*dnsfilter.Policy, int, error) {
	return dnsfilter.ParseDomains(r, max, min)
}

const (
	adsHonorRules   = adspolicy.HonorRules
	adsSamsungRules = adspolicy.SamsungRules
	adsLGRules      = adspolicy.LGRules
	adsTCLRules     = adspolicy.TCLRules
	adsTVTypeRules  = adspolicy.TVTypeRules
)
