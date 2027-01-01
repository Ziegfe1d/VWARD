# Сторонние компоненты VWARD

Этот документ описывает сторонние компоненты, а не лицензию собственного кода VWARD. Полные исходные тексты лицензий и уведомлений находятся в [THIRD_PARTY_LICENSES.txt](THIRD_PARTY_LICENSES.txt). Они должны сопровождать **каждый бинарный пакет**, включая архивы для всех архитектур. Существующие XRAY-LICENSE, ADGUARD-DNSPROXY-LICENSE, MIEKG-DNS-LICENSE сохраняются.

Локальная копия golibs v0.34.1 содержит защитную проверку границ из официального уведомления GHSA-8xv2-p3c9-j63f; [происхождение и хеши](third_party/README.md). Лицензия модуля не изменена.

## Состав и проверка

Состав получен командой `go version -m` из фактических Linux MIPSLE/MIPS/ARM64 сборок VWARD 1.0.27 и отдельно поставляемого Xray v26.12.22; набор версий одинаков на трёх архитектурах. 17 модулей VWARD, 44 Xray, 60 уникальных пар модуль/версия. Контрольные суммы h1 сверены с go.sum VWARD и [go.sum Xray v26.12.22](https://github.com/XTLS/Xray-core/blob/v26.12.22/go.sum). Для локальной замены dnsproxy применяется исходная контрольная сумма upstream и контрольные суммы изменения. Строки ниже указывают лицензии модулей, а не утверждают, что каждый подпакет из ZIP скомпилирован. Полные тексты получены из точных версий модулей, включая вложенные LICENSE, COPYRIGHT, NOTICE, PATENTS; речь не об официальной сертификации.

### VWARD ADS: AdGuardTeam/dnsproxy

- [Upstream v0.76.2](https://github.com/AdguardTeam/dnsproxy/tree/v0.76.2), Apache-2.0. VWARD включает изменённую копию исходного модуля; это не AdGuard Home.
- [Описание и SHA-256](third_party/README.md), [полный патч](third_party/dnsproxy-vward.patch). Изменены два файла, каждый помечен как изменённый.
- [miekg/dns v1.1.66](https://github.com/miekg/dns/tree/v1.1.66) BSD-3-Clause; остальные реально включённые модули перечислены ниже.
- Go 1.25.1: [исходники и лицензия](https://github.com/golang/go/tree/go1.25.1), BSD-3-Clause; Go PATENTS и уведомления vendor в приложении.

### Xray

Отдельный неизменённый исполняемый файл Xray v26.12.22 ([релиз](https://github.com/XTLS/Xray-core/releases/tag/v26.12.22), [исходники](https://github.com/XTLS/Xray-core/tree/v26.12.22), [архив исходников](https://codeload.github.com/XTLS/Xray-core/tar.gz/refs/tags/v26.12.22), [MPL-2.0](https://github.com/XTLS/Xray-core/blob/v26.12.22/LICENSE), [сценарий сборки](https://github.com/XTLS/Xray-core/blob/v26.12.22/.github/workflows/release.yml)). Тег указывает на commit [cb0b20ee851d7fd68a903756b0c6ae3cd6486349](https://github.com/XTLS/Xray-core/commit/cb0b20ee851d7fd68a903756b0c6ae3cd6486349). В официальных бинарниках нет поля vcs.revision; идентификация выполнена по SHA-256 бинарника релиза. Архив исходников получен по указанному тегу; SHA-256 полученного tar.gz: `afc60fed6a42fe60e9206ebf29a3137a84367ab7df68c9e99dee5acbd8e9152f`. Архивы и SHA-256 согласно [docs/arch-assets.json](docs/arch-assets.json); проверенные SHA-256 фактических бинарников:

| Архитектура | SHA-256 бинарника Xray |
|---|---|
| mipsle-softfloat | `1109f5cb80fb8bdeb935e3d0f5ed53a3bad589b2af9550c1a367d0417466995f` |
| mips-softfloat | `edff467a372d6bdbd8a73525cc08cea03979c7c5ff6fb4bfad249b2eef0dc33c` |
| arm64 | `8c93d7893cbd54510232fa30c3e0a53282b1b531bc949f077976f86ee473bd42` |

Go 1.27.5: [исходники и лицензия](https://github.com/golang/go/tree/go1.27.5), BSD-3-Clause; Go PATENTS и уведомления vendor в приложении. Xray включает отдельные модули MPL-2.0 (`github.com/xtls/reality`, `layeh.com/gopher-luar`) и LGPL-3.0 с исключением для статической/динамической линковки (`github.com/juju/ratelimit v1.0.2`). Исключение охватывает требования §4d/4e для Combined Work, не отменяет остальных условий LGPL. Исходный текст исключения, текст LGPL-3.0 и сопутствующий GPL-3.0 приведены в приложении. MPL §3.2 требует сделать доступными исходники покрытых файлов получателям исполняемой формы и сообщить способ получения. Исходный tar.gz Xray и ZIP трёх указанных покрытых зависимостей доступны на момент аудита; h1 ZIP зависимостей повторно вычислены и совпали с go.sum Xray. Прямые ссылки на точные ZIP находятся в таблице. При распространении обеспечьте доступность этих соответствующих исходников получателям на условиях лицензий (надёжнее сохранить исходники с релизом), и сохраните ссылки и уведомления вместе с пакетом. Не выводить из лицензии отдельного Xray автоматическое лицензирование VWARD.

Неизменённые проверенные архивы покрытых исходников доступны также отдельным архивом [`sources/Xray-v26.12.22-covered-source.zip`](https://github.com/Ziegfe1d/VWARD/blob/v1.0.0/sources/Xray-v26.12.22-covered-source.zip) (SHA-256 `985eba3408491f3df866c8a17f6df7fe7522bb22f870ebf8cfc9ec824443a660`). Архив содержит исходный tar.gz Xray и точные ZIP трёх указанных MPL/LGPL-модулей, их лицензии и контрольные суммы. Он не включён в установочный пакет. Условия VWARD не ограничивают права, предоставленные лицензиями этих компонентов, в том числе модификацию LGPL-компонента и обратную разработку для отладки таких модификаций. Это не заявление о сертификации либо юридическое заключение.

### Точные версии модулей

Лицензии подпакетов и авторские уведомления см. в приложении. Суммы h1 являются суммами исходного Go-модуля, а не SHA-256 отдельного бинарника.

| Модуль / исходный архив | Версия | Бинарник | Лицензия по upstream |
|---|---|---|---|
| [github.com/AdguardTeam/dnsproxy](https://proxy.golang.org/github.com/!adguard!team/dnsproxy/@v/v0.76.2.zip) | `v0.76.2` | VWARD | Apache-2.0 |
| [github.com/AdguardTeam/golibs](https://proxy.golang.org/github.com/!adguard!team/golibs/@v/v0.34.1.zip) | `v0.34.1` (локальная защитная правка) | VWARD | Unlicense |
| [github.com/ameshkov/dnscrypt/v2](https://proxy.golang.org/github.com/ameshkov/dnscrypt/v2/@v/v2.4.0.zip) | `v2.4.0` | VWARD | Unlicense |
| [github.com/ameshkov/dnsstamps](https://proxy.golang.org/github.com/ameshkov/dnsstamps/@v/v1.0.3.zip) | `v1.0.3` | VWARD | Unlicense |
| [github.com/apernet/quic-go](https://proxy.golang.org/github.com/apernet/quic-go/@v/v0.65.1-0.20261109005002-2895f039137a.zip) | `v0.65.1-0.20261109005002-2895f039137a` | Xray | MIT |
| [github.com/beefsack/go-rate](https://proxy.golang.org/github.com/beefsack/go-rate/@v/v0.0.0-20220214233405-116f4ca011a0.zip) | `v0.0.0-20220214233405-116f4ca011a0` | VWARD | MIT |
| [github.com/bluele/gcache](https://proxy.golang.org/github.com/bluele/gcache/@v/v0.0.2.zip) | `v0.0.2` | VWARD | MIT |
| [github.com/ghodss/yaml](https://proxy.golang.org/github.com/ghodss/yaml/@v/v1.0.1-0.20220118164431-d8423dcdf344.zip) | `v1.0.1-0.20220118164431-d8423dcdf344` | Xray | MIT |
| [github.com/google/gopacket](https://proxy.golang.org/github.com/google/gopacket/@v/v1.1.19.zip) | `v1.1.19` | Xray | BSD-3-Clause |
| [github.com/google/uuid](https://proxy.golang.org/github.com/google/uuid/@v/v1.6.0.zip) | `v1.6.0` | Xray | BSD-3-Clause |
| [github.com/gorilla/websocket](https://proxy.golang.org/github.com/gorilla/websocket/@v/v1.5.3.zip) | `v1.5.3` | Xray | BSD-2-Clause |
| [github.com/huin/goupnp](https://proxy.golang.org/github.com/huin/goupnp/@v/v1.2.0.zip) | `v1.2.0` | Xray | BSD-2-Clause |
| [github.com/jackpal/go-nat-pmp](https://proxy.golang.org/github.com/jackpal/go-nat-pmp/@v/v1.0.2.zip) | `v1.0.2` | Xray | Apache-2.0 |
| [github.com/juju/ratelimit](https://proxy.golang.org/github.com/juju/ratelimit/@v/v1.0.2.zip) | `v1.0.2` | Xray | LGPL-3.0 с исключением для линковки |
| [github.com/klauspost/compress](https://proxy.golang.org/github.com/klauspost/compress/@v/v1.20.4.zip) | `v1.20.4` | Xray | BSD-3-Clause + Apache-2.0; отдельные лицензии подпакетов |
| [github.com/klauspost/cpuid/v2](https://proxy.golang.org/github.com/klauspost/cpuid/v2/@v/v2.4.2.zip) | `v2.4.2` | Xray | MIT |
| [github.com/koron/go-ssdp](https://proxy.golang.org/github.com/koron/go-ssdp/@v/v0.0.4.zip) | `v0.0.4` | Xray | MIT |
| [github.com/libp2p/go-nat](https://proxy.golang.org/github.com/libp2p/go-nat/@v/v1.0.1-0.20250821073202-01afc089f138.zip) | `v1.0.1-0.20250821073202-01afc089f138` | Xray | Apache-2.0 |
| [github.com/libp2p/go-netroute](https://proxy.golang.org/github.com/libp2p/go-netroute/@v/v0.2.1.zip) | `v0.2.1` | Xray | BSD-3-Clause |
| [github.com/miekg/dns](https://proxy.golang.org/github.com/miekg/dns/@v/v1.1.66.zip) | `v1.1.66` | VWARD | BSD-3-Clause |
| [github.com/miekg/dns](https://proxy.golang.org/github.com/miekg/dns/@v/v1.1.74.zip) | `v1.1.74` | Xray | BSD-3-Clause |
| [github.com/molecule-man/go-brrr](https://proxy.golang.org/github.com/molecule-man/go-brrr/@v/v1.2.0.zip) | `v1.2.0` | Xray | MIT |
| [github.com/patrickmn/go-cache](https://proxy.golang.org/github.com/patrickmn/go-cache/@v/v2.1.0+incompatible.zip) | `v2.1.0+incompatible` | VWARD | MIT |
| [github.com/pelletier/go-toml](https://proxy.golang.org/github.com/pelletier/go-toml/@v/v1.9.5.zip) | `v1.9.5` | Xray | MIT + Apache-2.0 |
| [github.com/pion/dtls/v3](https://proxy.golang.org/github.com/pion/dtls/v3/@v/v3.1.5.zip) | `v3.1.5` | Xray | MIT |
| [github.com/pion/logging](https://proxy.golang.org/github.com/pion/logging/@v/v0.2.4.zip) | `v0.2.4` | Xray | MIT |
| [github.com/pion/stun/v3](https://proxy.golang.org/github.com/pion/stun/v3/@v/v3.1.7.zip) | `v3.1.7` | Xray | MIT |
| [github.com/pion/transport/v4](https://proxy.golang.org/github.com/pion/transport/v4/@v/v4.1.0.zip) | `v4.1.0` | Xray | MIT |
| [github.com/pires/go-proxyproto](https://proxy.golang.org/github.com/pires/go-proxyproto/@v/v0.16.0.zip) | `v0.16.0` | Xray | Apache-2.0 |
| [github.com/quic-go/qpack](https://proxy.golang.org/github.com/quic-go/qpack/@v/v0.5.1.zip) | `v0.5.1` | VWARD | MIT |
| [github.com/quic-go/qpack](https://proxy.golang.org/github.com/quic-go/qpack/@v/v0.6.0.zip) | `v0.6.0` | Xray | MIT |
| [github.com/quic-go/quic-go](https://proxy.golang.org/github.com/quic-go/quic-go/@v/v0.53.0.zip) | `v0.53.0` | VWARD | MIT |
| [github.com/refraction-networking/utls](https://proxy.golang.org/github.com/refraction-networking/utls/@v/v1.8.3-0.20261108164504-a13c59ffe98b.zip) | `v1.8.3-0.20261108164504-a13c59ffe98b` | Xray | BSD-3-Clause + лицензия dicttls |
| [github.com/robfig/cron/v3](https://proxy.golang.org/github.com/robfig/cron/v3/@v/v3.0.1.zip) | `v3.0.1` | VWARD,Xray | MIT |
| [github.com/vishvananda/netlink](https://proxy.golang.org/github.com/vishvananda/netlink/@v/v1.3.1.zip) | `v1.3.1` | Xray | Apache-2.0 |
| [github.com/vishvananda/netns](https://proxy.golang.org/github.com/vishvananda/netns/@v/v0.0.5.zip) | `v0.0.5` | Xray | Apache-2.0 |
| [github.com/wlynxg/anet](https://proxy.golang.org/github.com/wlynxg/anet/@v/v0.0.5.zip) | `v0.0.5` | Xray | BSD-3-Clause |
| [github.com/xtls/reality](https://proxy.golang.org/github.com/xtls/reality/@v/v0.0.0-20261108101329-4bb46b2afd8b.zip) | `v0.0.0-20261108101329-4bb46b2afd8b` | Xray | MPL-2.0 + BSD-3-Clause |
| [github.com/yuin/gopher-lua](https://proxy.golang.org/github.com/yuin/gopher-lua/@v/v1.1.2.zip) | `v1.1.2` | Xray | MIT |
| [go4.org/netipx](https://proxy.golang.org/go4.org/netipx/@v/v0.0.0-20231129151722-fdeea329fbba.zip) | `v0.0.0-20231129151722-fdeea329fbba` | Xray | BSD-3-Clause |
| [golang.org/x/crypto](https://proxy.golang.org/golang.org/x/crypto/@v/v0.42.0.zip) | `v0.42.0` | VWARD | BSD-3-Clause |
| [golang.org/x/crypto](https://proxy.golang.org/golang.org/x/crypto/@v/v0.61.0.zip) | `v0.61.0` | Xray | BSD-3-Clause |
| [golang.org/x/crypto/x509roots/fallback](https://proxy.golang.org/golang.org/x/crypto/x509roots/fallback/@v/v0.0.0-20261020153306-9f2b28d4331a.zip) | `v0.0.0-20261020153306-9f2b28d4331a` | Xray | BSD-3-Clause |
| [golang.org/x/exp](https://proxy.golang.org/golang.org/x/exp/@v/v0.0.0-20240506185415-9bf2ced13842.zip) | `v0.0.0-20240506185415-9bf2ced13842` | Xray | BSD-3-Clause |
| [golang.org/x/exp](https://proxy.golang.org/golang.org/x/exp/@v/v0.0.0-20250813145105-42675adae3e6.zip) | `v0.0.0-20250813145105-42675adae3e6` | VWARD | BSD-3-Clause |
| [golang.org/x/net](https://proxy.golang.org/golang.org/x/net/@v/v0.44.0.zip) | `v0.44.0` | VWARD | BSD-3-Clause |
| [golang.org/x/net](https://proxy.golang.org/golang.org/x/net/@v/v0.65.0.zip) | `v0.65.0` | Xray | BSD-3-Clause |
| [golang.org/x/sync](https://proxy.golang.org/golang.org/x/sync/@v/v0.25.0.zip) | `v0.25.0` | Xray | BSD-3-Clause |
| [golang.org/x/sys](https://proxy.golang.org/golang.org/x/sys/@v/v0.36.0.zip) | `v0.36.0` | VWARD | BSD-3-Clause |
| [golang.org/x/sys](https://proxy.golang.org/golang.org/x/sys/@v/v0.51.0.zip) | `v0.51.0` | Xray | BSD-3-Clause |
| [golang.org/x/text](https://proxy.golang.org/golang.org/x/text/@v/v0.29.0.zip) | `v0.29.0` | VWARD | BSD-3-Clause |
| [golang.org/x/text](https://proxy.golang.org/golang.org/x/text/@v/v0.45.0.zip) | `v0.45.0` | Xray | BSD-3-Clause |
| [golang.zx2c4.com/wireguard](https://proxy.golang.org/golang.zx2c4.com/wireguard/@v/v0.0.0-20250521234502-f333402bd9cb.zip) | `v0.0.0-20250521234502-f333402bd9cb` | Xray | MIT |
| [gonum.org/v1/gonum](https://proxy.golang.org/gonum.org/v1/gonum/@v/v0.16.0.zip) | `v0.16.0` | VWARD | BSD-3-Clause |
| [google.golang.org/genproto/googleapis/rpc](https://proxy.golang.org/google.golang.org/genproto/googleapis/rpc/@v/v0.0.0-20260921155816-b14227669459.zip) | `v0.0.0-20260921155816-b14227669459` | Xray | Apache-2.0 |
| [google.golang.org/grpc](https://proxy.golang.org/google.golang.org/grpc/@v/v1.86.0.zip) | `v1.86.0` | Xray | Apache-2.0 |
| [google.golang.org/protobuf](https://proxy.golang.org/google.golang.org/protobuf/@v/v1.36.12.zip) | `v1.36.12` | Xray | BSD-3-Clause |
| [gopkg.in/yaml.v2](https://proxy.golang.org/gopkg.in/yaml.v2/@v/v2.4.0.zip) | `v2.4.0` | Xray | Apache-2.0 + MIT (libyaml) |
| [layeh.com/gopher-luar](https://proxy.golang.org/layeh.com/gopher-luar/@v/v1.0.11.zip) | `v1.0.11` | Xray | MPL-2.0 |
| [lukechampine.com/blake3](https://proxy.golang.org/lukechampine.com/blake3/@v/v1.5.3.zip) | `v1.5.3` | Xray | MIT |


## Источники данных (не следует смешивать с кодом)

| Источник | Правовой статус по найденным исходным текстам | Использование |
|---|---|---|
| [HaGeZi Pro / Normal](https://github.com/hagezi/dns-blocklists/tree/94496b9731cb83671295f2903556b3d98c503370), [LICENSE](https://github.com/hagezi/dns-blocklists/blob/94496b9731cb83671295f2903556b3d98c503370/LICENSE) | GPL-3.0, закреплённый commit | `wildcard/pro-onlydomains.txt` или `wildcard/multi-onlydomains.txt`, один выбранный снимок; загрузка при установке/работе, полные списки не входят в пакет VWARD |
| [OISD Small](https://github.com/sjhgvr/oisd/blob/17518f0386632f50646a27bbdd867dd9ef116e17/domainswild2_small.txt), [LICENSE](https://github.com/sjhgvr/oisd/blob/17518f0386632f50646a27bbdd867dd9ef116e17/LICENSE) | GPL-3.0, закреплённый commit | `domainswild2_small.txt` (70 760 доменов, SHA-256 `ae661a9bfc995b230a88c84b8fd5f2eba1f199d6207a27ebc9d1094d4d040b98`), опциональная загрузка без распространения списка внутри пакета VWARD |
| [ITDog allow-domains](https://github.com/itdoginfo/allow-domains/tree/main) | **HOLD**: LICENSE/README с однозначным разрешением на распространение не найден, GitHub API license=null | Домены/IPv4, загрузка при работе; не распространять копии как собственную базу до выяснения условий |
| [v2fly/domain-list-community](https://github.com/v2fly/domain-list-community/blob/master/LICENSE) | MIT (ветка master, лицензия подвижной ветки) | Доменные данные, загрузка при работе; сохранять авторское уведомление при распространении копий |
| [Loyalsoldier/geoip](https://github.com/Loyalsoldier/geoip/blob/master/LICENSE), [release/text](https://github.com/Loyalsoldier/geoip/tree/release/text) | CC BY-SA 4.0 в master; отдельный LICENSE в release не найден, **HOLD** точных условий generated data и upstream datasets | IPv4, загрузка при работе; для распространяемой базы проверить атрибуцию и ShareAlike в применимом объёме |
| [Telegram CIDR](https://core.telegram.org/resources/cidr.txt) | **HOLD**: явная лицензия списка не установлена | IPv4/IPv6 ranges, загрузка при работе; официальный URL не является автоматически разрешением на перепубликацию |

Обновляемые списки требуют повторной проверки условий и атрибуции при изменении источника. Сохранение полученных данных на устройстве пользователя отличается от распространения копий в архиве программы. Наличие GPL у отдельного списка не означает само по себе GPL всего приложения; правовой статус производных списков следует проверить отдельно. Включение готового списка, выборок или модифицированных данных в дистрибутив требует отдельной проверки.

## Контрольные суммы модулей (инвентаризация для сборки)

```text
github.com/AdguardTeam/dnsproxy v0.76.2 upstream h1:Az8r9mHaI4Tmz/Hs6xh8/GRs76gW578qxDBtBhH7oZc=; local replacement
github.com/AdguardTeam/golibs v0.34.1 h1:RyBpZiXnJqlO3T+xjWldlxsEZDelmaFfKvXiJHDZZFQ=
github.com/ameshkov/dnscrypt/v2 v2.4.0 h1:if6ZG2cuQmcP2TwSY+D0+8+xbPfoatufGlOQTMNkI9o=
github.com/ameshkov/dnsstamps v1.0.3 h1:Srzik+J9mivH1alRACTbys2xOxs0lRH9qnTA7Y1OYVo=
github.com/apernet/quic-go v0.65.1-0.20261109005002-2895f039137a h1:uCIlOCbXUtBkFk47HxIkQieCkV+zKv5VCDawLtj3Pkc=
github.com/beefsack/go-rate v0.0.0-20220214233405-116f4ca011a0 h1:0b2vaepXIfMsG++IsjHiI2p4bxALD1Y2nQKGMR5zDQM=
github.com/bluele/gcache v0.0.2 h1:WcbfdXICg7G/DGBh1PFfcirkWOQV+v077yF1pSy3DGw=
github.com/ghodss/yaml v1.0.1-0.20220118164431-d8423dcdf344 h1:Arcl6UOIS/kgO2nW3A65HN+7CMjSDP/gofXL4CZt1V4=
github.com/google/gopacket v1.1.19 h1:ves8RnFZPGiFnTS0uPQStjwru6uO6h+nlr9j6fL7kF8=
github.com/google/uuid v1.6.0 h1:NIvaJDMOsjHA8n1jAhLSgzrAzy1Hgr+hNrb57e+94F0=
github.com/gorilla/websocket v1.5.3 h1:saDtZ6Pbx/0u+bgYQ3q96pZgCzfhKXGPqt7kZ72aNNg=
github.com/huin/goupnp v1.2.0 h1:uOKW26NG1hsSSbXIZ1IR7XP9Gjd1U8pnLaCMgntmkmY=
github.com/jackpal/go-nat-pmp v1.0.2 h1:KzKSgb7qkJvOUTqYl9/Hg/me3pWgBmERKrTGD7BdWus=
github.com/juju/ratelimit v1.0.2 h1:sRxmtRiajbvrcLQT7S+JbqU0ntsb9W2yhSdNN8tWfaI=
github.com/klauspost/compress v1.20.4 h1:dD0v/bvxtjCBqQu6sx1TNWkalEY5lNTIe+HY9w8TeNI=
github.com/klauspost/cpuid/v2 v2.4.2 h1:xRw7IZEsAgVCp6trS/DgWbTAqpixhmywgVgBjYGg1bQ=
github.com/koron/go-ssdp v0.0.4 h1:1IDwrghSKYM7yLf7XCzbByg2sJ/JcNOZRXS2jczTwz0=
github.com/libp2p/go-nat v1.0.1-0.20250821073202-01afc089f138 h1:YohuNPT/1k3VcThCQlBZ43PCPWPfMRS1zcxWBF2SLK8=
github.com/libp2p/go-netroute v0.2.1 h1:V8kVrpD8GK0Riv15/7VN6RbUQ3URNZVosw7H2v9tksU=
github.com/miekg/dns v1.1.66 h1:FeZXOS3VCVsKnEAd+wBkjMC3D2K+ww66Cq3VnCINuJE=
github.com/miekg/dns v1.1.74 h1:L8cDl5Wp6b/17P0GWzWj1kikjJZ1iGhoqSwcxpM1Vok=
github.com/molecule-man/go-brrr v1.2.0 h1:dOJU45BC3Gc2WXoxAW0rgCAgVuu2gruAOGncfieA0Jw=
github.com/patrickmn/go-cache v2.1.0+incompatible h1:HRMgzkcYKYpi3C8ajMPV8OFXaaRUnok+kx1WdO15EQc=
github.com/pelletier/go-toml v1.9.5 h1:4yBQzkHv+7BHq2PQUZF3Mx0IYxG7LsP222s7Agd3ve8=
github.com/pion/dtls/v3 v3.1.5 h1:9xJtVsHwMYeSjPp5Hh1FTis4DchnQWtnOa5o+6ygqfc=
github.com/pion/logging v0.2.4 h1:tTew+7cmQ+Mc1pTBLKH2puKsOvhm32dROumOZ655zB8=
github.com/pion/stun/v3 v3.1.7 h1:uRXMTlGLf89WgItGNyZ6aR5jMTX0NBbybXADpQCzn+E=
github.com/pion/transport/v4 v4.1.0 h1:8S+nF2reM2cJuqC6g78OVy2BBgmbdns+acx3jA97BvQ=
github.com/pires/go-proxyproto v0.16.0 h1:9KYT/fM3wpjT8bdMEj/7FBcoiUG1KyzEjRYnPu+vz7A=
github.com/quic-go/qpack v0.5.1 h1:giqksBPnT/HDtZ6VhtFKgoLOWmlyo9Ei6u9PqzIMbhI=
github.com/quic-go/qpack v0.6.0 h1:g7W+BMYynC1LbYLSqRt8PBg5Tgwxn214ZZR34VIOjz8=
github.com/quic-go/quic-go v0.53.0 h1:QHX46sISpG2S03dPeZBgVIZp8dGagIaiu2FiVYvpCZI=
github.com/refraction-networking/utls v1.8.3-0.20261108164504-a13c59ffe98b h1:Mi/DuaTxHeNIQ9g1ylZicAqa6Cb9wkHRiNtQH9uZ7Ts=
github.com/robfig/cron/v3 v3.0.1 h1:WdRxkvbJztn8LMz/QEvLN5sBU+xKpSqwwUO1Pjr4qDs=
github.com/vishvananda/netlink v1.3.1 h1:3AEMt62VKqz90r0tmNhog0r/PpWKmrEShJU0wJW6bV0=
github.com/vishvananda/netns v0.0.5 h1:DfiHV+j8bA32MFM7bfEunvT8IAqQ/NzSJHtcmW5zdEY=
github.com/wlynxg/anet v0.0.5 h1:J3VJGi1gvo0JwZ/P1/Yc/8p63SoW98B5dHkYDmpgvvU=
github.com/xtls/reality v0.0.0-20261108101329-4bb46b2afd8b h1:fAn11r21QiUY2oAGwENWb5ummjhWwMcs2WzkbjDMh+k=
github.com/yuin/gopher-lua v1.1.2 h1:yF/FjE3hD65tBbt0VXLE13HWS9h34fdzJmrWRXwobGA=
go4.org/netipx v0.0.0-20231129151722-fdeea329fbba h1:0b9z3AuHCjxk0x/opv64kcgZLBseWJUpBw5I82+2U4M=
golang.org/x/crypto v0.42.0 h1:chiH31gIWm57EkTXpwnqf8qeuMUi0yekh6mT2AvFlqI=
golang.org/x/crypto v0.61.0 h1:+NM0C+V6ik1W6g+IfnOCluS/oMe9xRcsUPWL5QRmLqU=
golang.org/x/crypto/x509roots/fallback v0.0.0-20261020153306-9f2b28d4331a h1:V5oicZXS0oqZx30gY/apgSVD7YvNBfrIOdcMnlelJY4=
golang.org/x/exp v0.0.0-20240506185415-9bf2ced13842 h1:vr/HnozRka3pE4EsMEg1lgkXJkTFJCVUX+S/ZT6wYzM=
golang.org/x/exp v0.0.0-20250813145105-42675adae3e6 h1:SbTAbRFnd5kjQXbczszQ0hdk3ctwYf3qBNH9jIsGclE=
golang.org/x/net v0.44.0 h1:evd8IRDyfNBMBTTY5XRF1vaZlD+EmWx6x8PkhR04H/I=
golang.org/x/net v0.65.0 h1:NiZK95UyWpPSIeZVsl5H2z+a8qIkbdgqW0FklA2Bpmw=
golang.org/x/sync v0.25.0 h1:dJnifr0nMV8/SBnBvdo4eSGGnrc3O4FFx6IqvtLcmRs=
golang.org/x/sys v0.36.0 h1:KVRy2GtZBrk1cBYA7MKu5bEZFxQk4NIDV6RLVcC8o0k=
golang.org/x/sys v0.51.0 h1:GiQbI5SIsPK6ijvHbEJTccHfVpu1NeUOzk2I0ojkU/s=
golang.org/x/text v0.29.0 h1:1neNs90w9YzJ9BocxfsQNHKuAT4pkghyXc4nhZ6sJvk=
golang.org/x/text v0.45.0 h1:cld7bVBlRl50y3P0xk8sJHwwJGrV9w1Nl2dBJV9SHvs=
golang.zx2c4.com/wireguard v0.0.0-20250521234502-f333402bd9cb h1:whnFRlWMcXI9d+ZbWg+4sHnLp52d5yiIPUxMBSt4X9A=
gonum.org/v1/gonum v0.16.0 h1:5+ul4Swaf3ESvrOnidPp4GZbzf0mxVQpDCYUQE7OJfk=
google.golang.org/genproto/googleapis/rpc v0.0.0-20260921155816-b14227669459 h1:b0xCahf3FK2m2Cv0p4vTozGPWncCvLfwV86UNg8xWU8=
google.golang.org/grpc v1.86.0 h1:6fjQ2dP70r1tBE0hu+9JwTqJQFM4DtwWP/nh21yt97k=
google.golang.org/protobuf v1.36.12 h1:pJOKDDOyeXErUroCihFAd5LQuwXBSpVnKGrj5o/fwxc=
gopkg.in/yaml.v2 v2.4.0 h1:D8xgwECY7CYvx+Y2n4sBz93Jn9JRvxdiyyo8CTfuKaY=
layeh.com/gopher-luar v1.0.11 h1:8zJudpKI6HWkoh9eyyNFaTM79PY6CAPcIr6X/KTiliw=
lukechampine.com/blake3 v1.5.3 h1:q4Ru9Zisjt/knP3KQYuk63VDPnREbSOA6cuL6UwrDlI=
```
