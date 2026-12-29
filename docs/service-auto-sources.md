# Автоподбор: проверяемая классификация сервисов

1.0.7 использует компактный **ручной отбор** 159 доменных суффиксов/точных имён для 21 сервиса. Не загружает списки, IP-диапазоны или каталоги во время работы и не считает произвольный CDN принадлежностью сервиса. Это консервативная классификация, не полный список сервисов.

Источники зафиксированы:
- [v2fly/domain-list-community @5343d81a067f804973486eb9986977b298959363](https://github.com/v2fly/domain-list-community/tree/5343d81a067f804973486eb9986977b298959363/data), архив SHA256 3170f442b979fac4b6d8b3bf2eb0efb588dd0bd63e45ba8a3b817aab00820410, MIT (copyright 2018–2019 V2Ray).
- [ITDog allow-domains @9e6f7d19bb0ac4ab0a5ff23cc0eb913b36009ba1](https://github.com/itdoginfo/allow-domains/tree/9e6f7d19bb0ac4ab0a5ff23cc0eb913b36009ba1/Services), архив SHA256 e1ac342c9cf966c4f1e13e64c0fdb0603b02a5fe108e7d7120ac69f7b1f3e338. Взяты самостоятельно проверяемые имена, не копия всего списка.
- [Прежний каталог VWARD](https://github.com/Ziegfe1d/VWARD/blob/f9f4731e8cebed99683a9b9a07a7a81dd1c6a448/components/console/data/services-catalog.json), exact Git blob 68ad6135988574e675de538bdd34a64a44551992, SHA256 172c32ee4b8fa0ed6cec7a588b22e3c7a1df0f3bd890575f4062945080dd87f7.

Только уникальная существующая группа с совместимым VPN-маршрутом, точное совпадение нормализованного названия/известного alias или ID при пустом названии. Нет фиксированных domain-listNN. При нескольких группах VPN или отсутствии подходящего сервиса новый домен, только после WAN-fail/VPN-pass, направляется в Auto. ISP-назначение, пересечения с ручными записями, исключениями, RU и policy-scoped группами удерживают изменение. Для частичных Steam/Epic и общих Microsoft/CDN корней намеренно нет широкого назначения. Уже существующая точная запись Auto переносится при следующем наблюдаемом запросе: добавить в подходящий список, прочитать подтверждение, удалить только собственную точную Auto-запись, проверить результат, единственное сохранение. При неопределённом источнике не переносить и не удалять.

При попытке пополнения Auto лимит учитывает include+exclude: 270 — порог очистки, максимум 300. До четырёх устаревших точных DNS-записей за транзакцию, только управляемые Auto_Domains[_N] с подтверждённым VPN и без ссылок/пересечения исключений. Не удаляем IP, неизвестные, чужие и нечитабельные записи. Если все активны или дата неизвестна, создаётся следующий свободный Auto_Domains_2 … _32 только с подтверждённым маршрутом, без автоматического восстановления непонятной частично созданной группы. При потере подтверждения операцию не объявляем сохранённой.

Последнее наблюдение хранится для существующих Auto-имен в приватном auto-seen.json рядом с конфигурацией. Запрос поддомена считается использованием родителя. Отдельная регистрация до очереди HTTPS-проверок, ограниченный набор ключей (до 9600), не журнал всех запросов. Атомарная запись при старте/чистом завершении и не чаще суток в работе. Неизвестный/повреждённый или unclean state, существенный разрыв часов/возврат времени, невозможность записи, отказ захвата блокируют удаление до нового подтверждённого окна наблюдения. Наблюдает только штатный обычный UDP DNS; клиентский DoH/TCP DNS/кэш и возможные пропуски на уровне ядра не наблюдаются. Это критерий автоматического списка, не доказательство отсутствия использования сервиса. Физические маршруты Keenetic и атомарность конкурентного внешнего изменения ndmc отдельно не доказаны; штатный VWARD CRUD использует тот же domains.lock.

## Карта источников
Каждое выбранное имя найдено в зафиксированных источниках; собственная классификация консервативнее исходных каталогов. Суффикс — граница DNS-метки, точное имя — только полное совпадение.

| Сервис | Имя | Режим | Подтверждение |
|---|---|---|---|
| 4pda | `4pda.to` | suffix | v2fly:4pda, old:4pda.to, old:4pda.to |
| chatgpt | `chatgpt.com` | suffix | v2fly:openai, old:chatgpt.com, old:chatgpt.com |
| chatgpt | `oaistatic.com` | suffix | v2fly:openai, old:chatgpt.com |
| chatgpt | `oaiusercontent.com` | suffix | v2fly:openai |
| chatgpt | `openai.com` | suffix | v2fly:openai, old:chatgpt.com |
| chatgpt | `openaiapi-site.azureedge.net` | exact | v2fly:openai |
| chatgpt | `openaiassets.blob.core.windows.net` | exact | v2fly:openai |
| chatgpt | `openaicomproductionae4b.blob.core.windows.net` | exact | v2fly:openai |
| claude | `anthropic.com` | suffix | v2fly:anthropic, old:claude.ai |
| claude | `claude.ai` | suffix | v2fly:anthropic, old:claude.ai, old:claude.ai |
| claude | `claude.app` | suffix | v2fly:anthropic, old:claude.ai |
| claude | `claude.com` | suffix | v2fly:anthropic, old:claude.ai |
| claude | `claudeusercontent.com` | suffix | v2fly:anthropic, old:claude.ai |
| discord | `dis.gd` | suffix | v2fly:discord, itdog:discord.lst, old:discord.com |
| discord | `discord-attachments-uploads-prd.storage.googleapis.com` | exact | v2fly:discord, itdog:discord.lst, old:discord.com |
| discord | `discord.com` | suffix | v2fly:discord, itdog:discord.lst, old:discord.com, old:discord.com |
| discord | `discord.gg` | suffix | v2fly:discord, itdog:discord.lst, old:discord.com, old:discord.gg |
| discord | `discord.gift` | suffix | v2fly:discord, itdog:discord.lst, old:discord.com |
| discord | `discord.gifts` | suffix | v2fly:discord, itdog:discord.lst, old:discord.com |
| discord | `discord.media` | suffix | v2fly:discord, itdog:discord.lst, old:discord.com, old:discord.media |
| discord | `discordapp.com` | suffix | v2fly:discord, itdog:discord.lst, old:discord.com |
| discord | `discordapp.net` | suffix | v2fly:discord, itdog:discord.lst, old:discord.com |
| discord | `discordstatus.com` | suffix | v2fly:discord, old:discord.com |
| filmix | `filmix.biz` | suffix | old:filmix.fm |
| filmix | `filmix.fm` | suffix | old:filmix.fm, old:filmix.fm |
| google-ai | `ai.google.dev` | exact | v2fly:google-deepmind, itdog:google_ai.lst |
| google-ai | `aistudio.google.com` | exact | v2fly:google-deepmind, itdog:google_ai.lst, old:aistudio.google.com |
| google-ai | `bard.google.com` | exact | v2fly:google-deepmind, itdog:google_ai.lst |
| google-ai | `deepmind.com` | suffix | v2fly:google-deepmind, itdog:google_ai.lst |
| google-ai | `deepmind.google` | suffix | v2fly:google-deepmind, itdog:google_ai.lst |
| google-ai | `gemini.google` | suffix | v2fly:google-deepmind, itdog:google_ai.lst |
| google-ai | `gemini.google.com` | exact | v2fly:google-deepmind, itdog:google_ai.lst |
| google-ai | `generativelanguage.googleapis.com` | exact | v2fly:google-deepmind, itdog:google_ai.lst, old:notebooklm.google |
| google-ai | `notebooklm.google` | suffix | v2fly:google-deepmind, itdog:google_ai.lst, old:notebooklm.google, old:notebooklm.google |
| google-ai | `notebooklm.google.com` | exact | v2fly:google-deepmind, itdog:google_ai.lst, old:notebooklm.google |
| hdrezka | `hdrezka.ac` | suffix | v2fly:hdrezka, itdog:hdrezka.lst, old:hdrezka.ag |
| hdrezka | `hdrezka.ag` | suffix | v2fly:hdrezka, itdog:hdrezka.lst, old:hdrezka.ag, old:hdrezka.ag |
| hdrezka | `hdrezka.cm` | suffix | v2fly:hdrezka, old:hdrezka.ag |
| hdrezka | `hdrezka.la` | suffix | old:hdrezka.ag |
| hdrezka | `rezka.ag` | suffix | v2fly:hdrezka, itdog:hdrezka.lst, old:hdrezka.ag |
| kinopub | `kino.pub` | suffix | v2fly:kinopub, old:kino.watch |
| kinopub | `kino.watch` | suffix | v2fly:kinopub, old:kino.watch, old:kino.watch |
| kinopub | `kinopub.online` | suffix | v2fly:kinopub |
| lostfilm | `lostfilm.download` | suffix | old:lostfilm.tv |
| lostfilm | `lostfilm.run` | suffix | old:lostfilm.tv |
| lostfilm | `lostfilm.tv` | suffix | old:lostfilm.tv, old:lostfilm.tv |
| lostfilm | `lostfilm.win` | suffix | old:lostfilm.tv |
| meta | `cdninstagram.com` | suffix | v2fly:instagram, itdog:meta.lst, old:instagram.com |
| meta | `facebook.com` | suffix | v2fly:facebook, itdog:meta.lst, old:meta.ai, old:whatsapp.com |
| meta | `facebook.net` | suffix | v2fly:facebook, itdog:meta.lst |
| meta | `fb.com` | suffix | v2fly:facebook, itdog:meta.lst, old:facebook.com |
| meta | `fbcdn.net` | suffix | v2fly:facebook, itdog:meta.lst, old:meta.ai, old:whatsapp.com |
| meta | `fbsbx.com` | suffix | v2fly:facebook, itdog:meta.lst, old:whatsapp.com, old:facebook.com |
| meta | `ig.me` | suffix | v2fly:instagram, itdog:meta.lst, old:instagram.com |
| meta | `instagram.com` | suffix | v2fly:instagram, itdog:meta.lst, old:instagram.com, old:instagram.com |
| meta | `meta.com` | suffix | v2fly:meta, itdog:meta.lst, old:meta.ai |
| meta | `threads.com` | suffix | v2fly:threads, itdog:meta.lst |
| meta | `threads.net` | suffix | v2fly:threads, itdog:meta.lst |
| meta | `wa.me` | suffix | v2fly:whatsapp, itdog:meta.lst, old:whatsapp.com |
| meta | `whatsapp.com` | suffix | v2fly:whatsapp, itdog:meta.lst, old:whatsapp.com, old:whatsapp.com |
| meta | `whatsapp.net` | suffix | v2fly:whatsapp, itdog:meta.lst, old:whatsapp.com |
| netflix | `netflix.com` | suffix | v2fly:netflix, old:netflix.com, old:netflix.com |
| netflix | `netflix.net` | suffix | v2fly:netflix, old:netflix.com |
| netflix | `nflxext.com` | suffix | v2fly:netflix, old:netflix.com |
| netflix | `nflximg.com` | suffix | v2fly:netflix, old:netflix.com |
| netflix | `nflximg.net` | suffix | v2fly:netflix, old:netflix.com |
| netflix | `nflxsearch.net` | suffix | v2fly:netflix, old:netflix.com |
| netflix | `nflxso.net` | suffix | v2fly:netflix, old:netflix.com |
| netflix | `nflxvideo.net` | suffix | v2fly:netflix, old:netflix.com |
| reddit | `redd.it` | suffix | v2fly:reddit |
| reddit | `reddit.com` | suffix | v2fly:reddit |
| reddit | `reddit.map.fastly.net` | exact | v2fly:reddit |
| reddit | `redditmedia.com` | suffix | v2fly:reddit |
| reddit | `redditstatic.com` | suffix | v2fly:reddit |
| reddit | `redditstatus.com` | suffix | v2fly:reddit |
| reddit | `reddituploads.com` | suffix | v2fly:reddit |
| roblox | `rbxcdn.com` | suffix | v2fly:roblox, itdog:roblox.lst |
| roblox | `rbxinfra.net` | suffix | v2fly:roblox, itdog:roblox.lst |
| roblox | `roblox.com` | suffix | v2fly:roblox, itdog:roblox.lst |
| roblox | `roblox.net` | suffix | v2fly:roblox |
| roblox | `robloxdev.com` | suffix | itdog:roblox.lst |
| signal | `signal.art` | suffix | v2fly:signal, old:signal.org |
| signal | `signal.group` | suffix | v2fly:signal, old:signal.org |
| signal | `signal.link` | suffix | v2fly:signal, old:signal.org |
| signal | `signal.me` | suffix | v2fly:signal, old:signal.org |
| signal | `signal.org` | suffix | v2fly:signal, old:signal.org, old:signal.org |
| signal | `signal.tube` | suffix | v2fly:signal, old:signal.org |
| signal | `whispersystems.org` | suffix | v2fly:signal, old:signal.org |
| spotify | `audio-ak-spotify-com.akamaized.net` | exact | v2fly:spotify |
| spotify | `audio4-ak-spotify-com.akamaized.net` | exact | v2fly:spotify |
| spotify | `scdn.co` | suffix | v2fly:spotify, old:spotify.com |
| spotify | `spoti.fi` | suffix | v2fly:spotify, old:spotify.com |
| spotify | `spotify.com` | suffix | v2fly:spotify, old:spotify.com, old:spotify.com |
| spotify | `spotify.link` | suffix | v2fly:spotify |
| spotify | `spotifycdn.com` | suffix | v2fly:spotify, old:spotify.com |
| spotify | `spotifycdn.net` | suffix | v2fly:spotify, old:spotify.com |
| supercell | `boombeach.com` | suffix | v2fly:supercell |
| supercell | `brawlstars.com` | suffix | v2fly:supercell |
| supercell | `brawlstarsgame.com` | suffix | v2fly:supercell |
| supercell | `clashofclans.com` | suffix | v2fly:supercell |
| supercell | `clashroyale.com` | suffix | v2fly:supercell |
| supercell | `hayday.com` | suffix | v2fly:supercell |
| supercell | `squadbusters.com` | suffix | v2fly:supercell |
| supercell | `supercell.com` | suffix | v2fly:supercell |
| supercell | `supercell.helpshift.com` | exact | v2fly:supercell |
| supercell | `supercell.net` | suffix | v2fly:supercell |
| supercell | `supercell.zendesk.com` | exact | v2fly:supercell |
| supercell | `supercellgames.com` | suffix | v2fly:supercell |
| supercell | `supercellid.com` | suffix | v2fly:supercell |
| telegram | `cdn-telegram.org` | suffix | v2fly:telegram, itdog:telegram.lst, old:telegram.org |
| telegram | `t.me` | suffix | v2fly:telegram, itdog:telegram.lst, old:telegram.org |
| telegram | `tdesktop.com` | suffix | v2fly:telegram, itdog:telegram.lst, old:telegram.org |
| telegram | `telegra.ph` | suffix | v2fly:telegram, itdog:telegram.lst, old:telegram.org |
| telegram | `telegram-cdn.org` | suffix | v2fly:telegram, itdog:telegram.lst, old:telegram.org |
| telegram | `telegram.dog` | suffix | v2fly:telegram, itdog:telegram.lst, old:telegram.org |
| telegram | `telegram.me` | suffix | v2fly:telegram, itdog:telegram.lst, old:telegram.org |
| telegram | `telegram.org` | suffix | v2fly:telegram, itdog:telegram.lst, old:telegram.org, old:telegram.org |
| telegram | `telesco.pe` | suffix | v2fly:telegram, itdog:telegram.lst, old:telegram.org |
| tiktok | `muscdn.com` | suffix | v2fly:tiktok, itdog:tiktok.lst, old:tiktok.com |
| tiktok | `musical.ly` | suffix | v2fly:tiktok, itdog:tiktok.lst, old:tiktok.com |
| tiktok | `p16-tiktokcdn-com.akamaized.net` | exact | v2fly:tiktok, old:tiktok.com |
| tiktok | `tiktok.com` | suffix | v2fly:tiktok, itdog:tiktok.lst, old:tiktok.com, old:tiktok.com |
| tiktok | `tiktokcdn-eu.com` | suffix | v2fly:tiktok, itdog:tiktok.lst, old:tiktok.com |
| tiktok | `tiktokcdn-us.com` | suffix | v2fly:tiktok, itdog:tiktok.lst, old:tiktok.com |
| tiktok | `tiktokcdn.com` | suffix | v2fly:tiktok, itdog:tiktok.lst, old:tiktok.com |
| tiktok | `tiktokd.net` | suffix | v2fly:tiktok, itdog:tiktok.lst |
| tiktok | `tiktokd.org` | suffix | v2fly:tiktok, itdog:tiktok.lst, old:tiktok.com |
| tiktok | `tiktokv.com` | suffix | v2fly:tiktok, itdog:tiktok.lst, old:tiktok.com |
| tiktok | `tiktokv.eu` | suffix | v2fly:tiktok, itdog:tiktok.lst, old:tiktok.com |
| tiktok | `tiktokv.us` | suffix | v2fly:tiktok, itdog:tiktok.lst |
| twitch | `jtvnw.net` | suffix | v2fly:twitch |
| twitch | `ttvnw.net` | suffix | v2fly:twitch |
| twitch | `twitch.tv` | suffix | v2fly:twitch |
| twitch | `twitchcdn.net` | suffix | v2fly:twitch |
| twitch | `twitchsvc.net` | suffix | v2fly:twitch |
| twitter | `pbs.twimg.com.akamaized.net` | exact | old:x.com |
| twitter | `t.co` | suffix | v2fly:twitter, itdog:twitter.lst, old:x.com |
| twitter | `tweetdeck.com` | suffix | v2fly:twitter, itdog:twitter.lst, old:x.com |
| twitter | `twimg.com` | suffix | v2fly:twitter, itdog:twitter.lst, old:x.com |
| twitter | `twitter.com` | suffix | v2fly:twitter, itdog:twitter.lst, old:x.com |
| twitter | `twttr.com` | suffix | v2fly:twitter, itdog:twitter.lst |
| twitter | `twttr.net` | suffix | v2fly:twitter, itdog:twitter.lst |
| twitter | `x.com` | suffix | v2fly:twitter, itdog:twitter.lst, old:x.com, old:x.com |
| youtube | `ggpht.com` | suffix | v2fly:youtube, itdog:youtube.lst, old:youtube.com |
| youtube | `googlevideo.com` | suffix | v2fly:youtube, itdog:youtube.lst, old:youtube.com |
| youtube | `jnn-pa.googleapis.com` | exact | v2fly:youtube, itdog:youtube.lst, old:youtube.com |
| youtube | `wide-youtube.l.google.com` | exact | v2fly:youtube, itdog:youtube.lst, old:youtube.com |
| youtube | `youtu.be` | suffix | v2fly:youtube, itdog:youtube.lst, old:youtube.com |
| youtube | `youtube-nocookie.com` | suffix | v2fly:youtube, itdog:youtube.lst, old:youtube.com |
| youtube | `youtube-ui.l.google.com` | exact | v2fly:youtube, itdog:youtube.lst, old:youtube.com |
| youtube | `youtube.com` | suffix | v2fly:youtube, itdog:youtube.lst, old:youtube.com, old:youtube.com |
| youtube | `youtubeembeddedplayer.googleapis.com` | exact | v2fly:youtube, itdog:youtube.lst, old:youtube.com |
| youtube | `youtubei.googleapis.com` | exact | v2fly:youtube, itdog:youtube.lst, old:youtube.com |
| youtube | `youtubekids.com` | suffix | v2fly:youtube, itdog:youtube.lst, old:youtube.com |
| youtube | `yt-video-upload.l.google.com` | exact | itdog:youtube.lst |
| youtube | `yt.be` | suffix | v2fly:youtube, itdog:youtube.lst, old:youtube.com |
| youtube | `yt3.googleusercontent.com` | exact | v2fly:youtube, itdog:youtube.lst, old:youtube.com |
| youtube | `ytimg.com` | suffix | v2fly:youtube, itdog:youtube.lst, old:youtube.com |
| youtube | `ytimg.l.google.com` | exact | itdog:youtube.lst |

## MIT notice (v2fly domain-list-community)

```text
MIT License

Copyright (c) 2018-2019 V2Ray

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

```
