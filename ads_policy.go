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
const adsBaseSHA256 = "58fb72665de1d168c376f692c3c7a4d3adca6c062849e74bf96da6a7b3fab754"

var adsBase = adsList{"pro", "https://raw.githubusercontent.com/hagezi/dns-blocklists/94496b9731cb83671295f2903556b3d98c503370/wildcard/pro-onlydomains.txt", 260000, 10000}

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

// Curated, pinned TV Standard source: PCTestAdmin/tv-blocklist 34cf625485f408a398d34d0f52623b7a7bdf40f8.
// Only clearly platform-labeled sections. Exact never-block exceptions from same snapshot.
const adsSamsungRules = `block suffix samsungads.com
block suffix samsungacr.com
block suffix samsungadhub.com
block suffix adgrx.com
block suffix gamespromotion.samsungcloudsolution.com
block suffix notice.samsungcloudsolution.com
block suffix noticecdn.samsungcloudsolution.com
block suffix noticefile.samsungcloudsolution.com
block suffix prderrordumphsm.samsungcloudsolution.com
block suffix musicid.samsungcloudsolution.com
block suffix log.internetat.tv
block suffix game.internetat.tv
block suffix connecttv.pelmorex.com
block suffix premium-videos.telly.com
block suffix i-stream.pl
block suffix samsungads.net
block suffix samsungadhub.net
block suffix ads.samsung.com
block suffix analytics.bigdata.samsung.com
block suffix analytics.samsungedo.com
block suffix event-tracking.samsung.com
block suffix nmetrics.samsung.com
block suffix smetrics.samsung.com
block suffix diagmon-policy.samsungdm.com
block suffix diagmon-serviceapi.samsungdm.com
block suffix report.gras.samsungdm.com
block suffix us-report.gras.samsungdm.com
block suffix musicid.samsungcloudsolution.net
block exact ads.samsungads.com
block exact config.samsungads.com
block exact events.samsungads.com
block exact rtb-config.samsungads.com
block exact tvp-ads-log.samsungads.com
allow exact acr0.samsungcloudsolution.com
`
const adsLGRules = `block suffix lgsmartad.com
block suffix ad.lgappstv.com
block suffix ibis.lgappstv.com
block suffix ibs.lgappstv.com
block suffix lgad.cjpowercast.com.edgesuite.net
block suffix aic-ngfts.lge.com
block suffix us.cdpbeacon.lgtvcommon.com
block suffix us.cdpsvc.lgtvcommon.com
block suffix us.rdl.lgtvcommon.com
block suffix aic.cdpsvc.lgtvcommon.com
block suffix aic.rdl.lgtvcommon.com
block suffix ads.lgtvcommon.com
block suffix adts.lgtvcommon.com
block suffix cdpbeacon2.lgtvcommon.com
block suffix videoads.lgtvcommon.com
allow exact aic.cdpbeacon.lgtvcommon.com
`
const adsTCLRules = `block suffix api.cid.samba.tv
block suffix events.cid.samba.tv
block suffix platform.cid.samba.tv
block suffix preferences.cid.samba.tv
`

// Generic TV type: only exact Samba ACR endpoints from the existing pinned
// TV Standard fixture, not the broad Samsung/LG vendor blocklists. Preserve
// the two exact documented never-block exceptions for this device type.
const adsTVTypeRules = `block exact api.cid.samba.tv
block exact events.cid.samba.tv
block exact platform.cid.samba.tv
block exact preferences.cid.samba.tv
allow exact acr0.samsungcloudsolution.com
allow exact aic.cdpbeacon.lgtvcommon.com
`
