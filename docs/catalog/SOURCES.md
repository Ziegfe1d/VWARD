# Источники и лицензии каталога

[← Каталог](README.md)

**Снимок источников 01.01.2027.** 455 доменов для 16 сервисов. Использованы проверенные корни из [service_map.go](../../service_map.go) VWARD и выбранные записи MIT-источника [v2fly/domain-list-community на commit 6b562c47](https://github.com/v2fly/domain-list-community/tree/6b562c47662274fd1c274e0ff6add469d31e3d14/data), дата коммита 01.01.2027. Выбор из каталога не означает независимой проверки владельца каждого домена, его текущей доступности или физической совместимости.

## Правила отбора

- Берём прямые доменные имена с соответствующей сервисной принадлежностью по источнику; не копируем целиком списки с резервными, рекламными, похожими или посторонними именами. Для YouTube включаем перечисленные в источнике региональные домены сервиса, кроме зоны `.ru`.
- Не преобразуем `full:`, `regexp:`, `include:` и рекламные/телеметрические признаки в доменные суффиксы. Meta собрана вручную из соответствующих сервисных файлов. Для TikTok использованы выбранные имена с отметкой `@!cn` (набор предназначен для использования вне Китая).
- Исключаем общие CDN и их поддомены из защитного перечня VWARD, имена зоны `.ru`, одиночные TLD, некорректные записи и дубли. Не включаем широкие Google/Amazon/Cloudflare/Microsoft домены.
- В одном наборе не больше 300 имён; пересечения между опубликованными наборами проверены, но локальная конфигурация пользователя может содержать дополнительные пересечения. Проверять её перед установкой обязательно.

## Исходные сервисные файлы

- **[Telegram](telegram.md)**: [telegram](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/telegram).
- **[YouTube](youtube.md)**: [youtube](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/youtube).
- **[Meta (Facebook, Instagram, WhatsApp)](meta.md)**: [facebook](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/facebook), [instagram](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/instagram), [whatsapp](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/whatsapp), [threads](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/threads), [meta](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/meta), [messenger](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/messenger), [meta-ai](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/meta-ai).
- **[X / Twitter](twitter.md)**: [twitter](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/twitter).
- **[Discord](discord.md)**: [discord](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/discord).
- **[TikTok](tiktok.md)**: [tiktok](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/tiktok).
- **[Netflix](netflix.md)**: [netflix](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/netflix).
- **[Spotify](spotify.md)**: [spotify](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/spotify).
- **[Roblox](roblox.md)**: [roblox](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/roblox).
- **[Signal](signal.md)**: [signal](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/signal).
- **[Reddit](reddit.md)**: [reddit](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/reddit).
- **[Twitch](twitch.md)**: [twitch](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/twitch).
- **[ChatGPT / OpenAI](chatgpt.md)**: [openai](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/openai).
- **[Claude](claude.md)**: [anthropic](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/anthropic).
- **[Google AI](google-ai.md)**: [google-deepmind](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/google-deepmind).
- **[Supercell](supercell.md)**: [supercell](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/data/supercell).

MIT: [сохранённый текст лицензии](LICENSE-V2FLY.txt), [лицензия точного коммита](https://github.com/v2fly/domain-list-community/blob/6b562c47662274fd1c274e0ff6add469d31e3d14/LICENSE). Первоначальная консервативная классификация и архивные источники: [карта источников](../service-auto-sources.md).

## Источники автоматического пополнения

VWARD продолжает обновлять подходящие списки по собственным правилам. Каталог **не перепубликует** полные исходные базы ITDog, Loyalsoldier и Telegram CIDR, для которых условия распространения точного набора не подтверждены. IPv4-категории обновляются существующими командами VWARD.

- Доменные источники: [v2fly/domain-list-community](https://github.com/v2fly/domain-list-community), [ITDog allow-domains](https://github.com/itdoginfo/allow-domains).
- IP-источники: [официальный список Telegram](https://core.telegram.org/resources/cidr.txt), [ITDog](https://github.com/itdoginfo/allow-domains), [Loyalsoldier/geoip](https://github.com/Loyalsoldier/geoip).

[Уведомления третьих сторон и ограничения распространения](../../THIRD_PARTY_NOTICES.md).
