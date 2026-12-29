package main

import "strings"

// Reviewed, compact build-time subset. See docs/service-auto-sources.md.
// Keep tenant/CDN names exact; never expand generic shared hosts or regexes.
type serviceDomainSet struct {
	name                  string
	aliases, roots, exact string
}

var serviceDomains = []serviceDomainSet{
	{"meta", "meta|facebook|instagram|whatsapp|meta (facebook, instagram, whatsapp)", "instagram.com cdninstagram.com ig.me facebook.com facebook.net fbcdn.net fbsbx.com fb.com whatsapp.com whatsapp.net wa.me threads.net threads.com meta.com", ""},
	{"youtube", "youtube|ютуб", "youtube.com googlevideo.com ytimg.com ggpht.com youtu.be yt.be youtube-nocookie.com youtubekids.com", "youtubei.googleapis.com youtubeembeddedplayer.googleapis.com jnn-pa.googleapis.com wide-youtube.l.google.com ytimg.l.google.com youtube-ui.l.google.com yt-video-upload.l.google.com yt3.googleusercontent.com"},
	{"supercell", "supercell|brawl stars|supercell (brawl stars)", "supercell.com supercell.net supercellgames.com supercellid.com brawlstars.com brawlstarsgame.com clashofclans.com clashroyale.com hayday.com boombeach.com squadbusters.com", "supercell.helpshift.com supercell.zendesk.com"},
	{"telegram", "telegram|телеграм", "telegram.org telegram.me telegram.dog telegram-cdn.org cdn-telegram.org t.me tdesktop.com telegra.ph telesco.pe", ""},
	{"discord", "discord", "discord.com discord.gg discordapp.com discordapp.net discord.media discord.gift discord.gifts dis.gd discordstatus.com", "discord-attachments-uploads-prd.storage.googleapis.com"},
	{"tiktok", "tiktok|tik tok", "tiktok.com tiktokcdn.com tiktokcdn-us.com tiktokcdn-eu.com tiktokv.com tiktokv.eu tiktokv.us tiktokd.net tiktokd.org musical.ly muscdn.com", "p16-tiktokcdn-com.akamaized.net"},
	{"twitter", "x-twitter|x (twitter)|twitter|x twitter", "twitter.com x.com t.co twimg.com twttr.com twttr.net tweetdeck.com", "pbs.twimg.com.akamaized.net"},
	{"roblox", "roblox", "roblox.com roblox.net robloxdev.com rbxcdn.com rbxinfra.net", ""},
	{"netflix", "netflix", "netflix.com netflix.net nflxext.com nflximg.com nflximg.net nflxsearch.net nflxso.net nflxvideo.net", ""},
	{"reddit", "reddit", "reddit.com redd.it redditmedia.com redditstatic.com reddituploads.com redditstatus.com", "reddit.map.fastly.net"},
	{"spotify", "spotify", "spotify.com spotifycdn.com spotifycdn.net scdn.co spoti.fi spotify.link", "audio-ak-spotify-com.akamaized.net audio4-ak-spotify-com.akamaized.net"},
	{"signal", "signal", "signal.org signal.me signal.group signal.link signal.tube signal.art whispersystems.org", ""},
	{"twitch", "twitch", "twitch.tv ttvnw.net twitchcdn.net twitchsvc.net jtvnw.net", ""},
	{"chatgpt", "chatgpt|openai|chat gpt", "chatgpt.com openai.com oaistatic.com oaiusercontent.com", "openaiapi-site.azureedge.net openaiassets.blob.core.windows.net openaicomproductionae4b.blob.core.windows.net"},
	{"claude", "claude|anthropic", "claude.ai claude.com claude.app claudeusercontent.com anthropic.com", ""},
	{"google-ai", "google ai|google_ai|gemini|google gemini", "deepmind.com deepmind.google gemini.google notebooklm.google", "gemini.google.com aistudio.google.com ai.google.dev bard.google.com notebooklm.google.com generativelanguage.googleapis.com"},
	{"filmix", "filmix", "filmix.fm filmix.biz", ""},
	{"lostfilm", "lostfilm|lost film", "lostfilm.tv lostfilm.download lostfilm.run lostfilm.win", ""},
	{"hdrezka", "hdrezka|hd rezka|резка", "hdrezka.ag hdrezka.ac hdrezka.cm hdrezka.la rezka.ag", ""},
	{"kinopub", "kinopub|kino pub|kino.pub", "kino.pub kino.watch kinopub.online", ""},
	{"4pda", "4pda", "4pda.to", ""},
}
var serviceAlias, serviceRoot, serviceExact = indexServices()

func indexServices() (map[string]string, map[string]string, map[string]string) {
	aliases, roots, exact := map[string]string{}, map[string]string{}, map[string]string{}
	add := func(m map[string]string, k, v string) {
		if old, ok := m[k]; ok && old != v {
			m[k] = ""
		} else {
			m[k] = v
		}
	}
	for _, r := range serviceDomains {
		for _, a := range strings.Split(r.aliases, "|") {
			add(aliases, a, r.name)
		}
		for _, d := range strings.Fields(r.roots) {
			add(roots, d, r.name)
		}
		for _, d := range strings.Fields(r.exact) {
			add(exact, d, r.name)
		}
	}
	return aliases, roots, exact
}
func serviceHost(d string) string {
	result := ""
	if v, ok := serviceExact[d]; ok {
		if v == "" {
			return ""
		}
		result = v
	}
	for k := d; ; {
		if v, ok := serviceRoot[k]; ok {
			if v == "" || result != "" && result != v {
				return ""
			}
			result = v
		}
		pos := strings.IndexByte(k, '.')
		if pos < 0 {
			break
		}
		k = k[pos+1:]
	}
	return result
}
func serviceLabel(s string) string {
	return serviceAlias[strings.ToLower(strings.Join(strings.Fields(s), " "))]
}
func listService(g *fqdnList) string {
	d, i := serviceLabel(g.Description), serviceLabel(g.ID)
	if d != "" {
		if i != "" && i != d {
			return ""
		}
		return d
	}
	if strings.TrimSpace(g.Description) == "" {
		return i
	}
	return ""
}
