# Совместимость VWARD 1.0.27

[← VWARD](../README.md) · [Первая установка](BEGINNER.md) · [Обновление](INSTALL-CURRENT.md)

Сравните **точный индекс модели (KN-/NC-)**, версию ОС и объём памяти. Название модели может различаться в разных странах. Найти индекс и прошивку можно в [веб-интерфейсе](http://192.168.1.1) → «Статус → Системный монитор».

## Версия KeeneticOS / NDMS

- **Минимальная версия для полного комплекта:** 5.0. В этом выпуске появилась штатная DNS-маршрутизация по спискам доменных имён, используемая VWARD.
- **Рекомендуемая версия:** 5.2.2 (Основной канал), проверена разработчиком на Viva KN-1913. Другие версии 5.x требуют учёта различий CLI и компонентов; отдельные физические испытания пока не выполнены.
- **KeeneticOS / NDMS 4.x и ниже:** полный комплект VWARD не заявлен. Поддержка OPKG/Entware присутствовала и в более ранних версиях, но сама по себе не означает совместимость VWARD.

Документация производителя: [маршруты DNS](https://support.netcraze.ru/viva/nc-1913/ru/51150-dns-based-routes.html) · [KeeneticOS 5.0](https://support.keenetic.com/skipper/kn-1910/en/55372-os-5-0.html) · [KeeneticOS 4.2 (OPKG)](https://support.keenetic.com/hopper/kn-3811/en/38774-keeneticos-4-2.html).

## Модели с Entware на USB

Ниже — модели с документированной поддержкой Entware и архитектурами доступных сборок VWARD. Версии Основного канала сверены по официальным страницам на 01.01.2027. По отдельным регионам и ревизиям доступность прошивок может различаться. Физически VWARD проверена на KN-1913; для остальных заявлена архитектурная совместимость, не гарантия эксплуатации.

### mipsel / mipsle-softfloat

| Модель | ОЗУ | ОС |
| --- | ---: | --- |
| [Viva KN-1913 / Skipper](https://keenetic.com/en/keenetic-skipper) | 256 МБ | 5.2.2 (проверена разработчиком) |
| [Viva KN-1912](https://support.keenetic.com/skipper/kn-1912/en/20980-installing-the-entware-repository-on-a-usb-drive.html) | 256 МБ | [5.2.2](https://support.keenetic.com/skipper/kn-1912/en/24965-latest-main-release.html) |
| [Viva NC-1913](https://support.netcraze.ru/viva/nc-1913/ru/20980-installing-the-entware-repository-on-a-usb-drive.html) | — | [5.2.2](https://support.netcraze.ru/viva/nc-1913/ru/46907-latest-main-release.html) |
| [Hopper KN-3810](https://support.keenetic.com/hopper/kn-3810/en/20980-installing-the-entware-repository-on-a-usb-drive.html) | 256 МБ | [5.2.2](https://support.keenetic.com/hopper/kn-3810/en/12887-latest-main-release.html) |
| [Ultra KN-1810 / Titan](https://support.keenetic.com/titan/kn-1810/en/20980-1--installing-the-entware-repository-on-a-usb-drive.html) | 256 МБ | [5.2.2](https://support.keenetic.com/titan/kn-1810/en/6463-latest-main-release.html) |
| [Giga KN-1011 / Hero](https://support.keenetic.com/hero/kn-1011/en/20980-installing-the-entware-repository-on-a-usb-drive.html) | 512 МБ | [5.2.2](https://support.keenetic.com/hero/kn-1011/en/9109-latest-main-release.html) |
| [Viva KN-1910](https://support.keenetic.com/skipper/kn-1910/en/20980-installing-the-entware-repository-on-a-usb-drive.html) | 128 МБ | [5.2.2](https://support.keenetic.com/skipper/kn-1910/en/6463-latest-main-release.html) |
| [Extra KN-1711 / Carrier](https://support.keenetic.com/carrier/kn-1711/en/20980-installing-the-entware-repository-on-a-usb-drive.html) | 128 МБ | [4.3.8 LTS](https://support.keenetic.com/carrier/kn-1711/en/51623-os-4-3.html) · полный комплект не поддерживается |
| [Extra KN-1713 / Carrier](https://support.keenetic.com/carrier/kn-1713/en/20980-installing-the-entware-repository-on-a-usb-drive.html) | 128 МБ | [5.2.2](https://support.keenetic.com/carrier/kn-1713/en/24965-latest-main-release.html) |

### mips / mips-softfloat

| Модель | ОЗУ | ОС |
| --- | ---: | --- |
| [Giga SE KN-2410 / Hero DSL](https://support.keenetic.com/hero-dsl/kn-2410/en/20980-installing-the-entware-repository-on-a-usb-drive.html) | 256 МБ | [5.2.2](https://support.keenetic.com/hero-dsl/kn-2410/en/9694-latest-main-release.html) |

### aarch64 / arm64

| Модель | ОЗУ | ОС |
| --- | ---: | --- |
| [Ultra KN-1811 / Titan](https://support.keenetic.com/titan/kn-1811/en/20980-installing-the-entware-repository-on-a-usb-drive.html) | 512 МБ | [5.2.2](https://support.keenetic.com/titan/kn-1811/en/24965-latest-main-release.html) |
| [Peak KN-2710](https://support.keenetic.com/peak/kn-2710/en/20980-installing-the-entware-repository-on-a-usb-drive.html) | 512 МБ | [5.2.2](https://support.keenetic.com/peak/kn-2710/en/9109-latest-main-release.html) |
| [Hopper KN-3811](https://support.keenetic.com/hopper/kn-3811/en/20980-installing-the-entware-repository-on-a-usb-drive.html) | 512 МБ | [5.2.2](https://support.keenetic.com/hopper/kn-3811/en/35770-latest-main-release.html) |
| [Hopper SE KN-3812](https://support.keenetic.com/hopper-se/kn-3812/en/20980-installing-the-entware-repository-on-a-usb-drive.html) | 512 МБ | [5.2.2](https://support.keenetic.com/hopper-se/kn-3812/en/35770-latest-main-release.html) |
| [Giga KN-1012 / Hero](https://support.keenetic.com/hero/kn-1012/en/20980-installing-the-entware-repository-on-a-usb-drive.html) | 512 МБ | [5.2.2](https://support.keenetic.com/hero/kn-1012/en/35770-latest-main-release.html) |
| [Giga NC-1013 / KN-1013](https://support.netcraze.ru/giga/nc-1013/ru/20980-installing-the-entware-repository-on-a-usb-drive.html) | 512 МБ (KN-1013) | [5.2.2 NC](https://support.netcraze.ru/giga/nc-1013/ru/103118-latest-main-release.html) / [5.2.2 KN](https://destek.keenetic.com.tr/hero/kn-1013/en/103118-latest-main-release.html) |
| [Ultra NC-1812 / Titan KN-1812](https://support.netcraze.ru/ultra/nc-1812/ru/20980-installing-the-entware-repository-on-a-usb-drive.html) | 1 ГБ (KN-1812) | [5.2.2 NC](https://support.netcraze.ru/ultra/nc-1812/ru/46907-latest-main-release.html) / [5.2.2 KN](https://support.keenetic.com/titan/kn-1812/en/41380-latest-main-release.html) |

Характеристики ОЗУ: [Viva 1912/1913](https://keenetic.com/en/compare/routers?diff=1&products=keenetic-skipper%2Ckeenetic-skipper-kn-1912), [Hopper 3810/3811](https://keenetic.com/en/compare/routers?products=keenetic-hopper%2Ckeenetic-hopper-kn-3810), [Hopper SE](https://keenetic.com/en/keenetic-hopper-se), [Giga 1011/1013](https://keenetic.com/en/compare/routers?diff=1&products=keenetic-hero%2Ckeenetic-hero-kn-1011), [Giga 1012](https://keenetic.com/en/keenetic-hero-kn-1012), [Giga SE 2410](https://files.docs.keenetic.net/Download/KN-2410/KN-2410-Hero_DSL-Datasheet-En.pdf), [Ultra 1810/1812](https://keenetic.com/en/compare/routers?diff=1&products=keenetic-titan%2Ckeenetic-titan-kn-1810), [Ultra 1811/1812](https://keenetic.com/en/compare/routers?diff=1&products=keenetic-titan%2Ckeenetic-titan-kn-1811), [Peak](https://blog.keenetic.ru/peak-kn-2710/), [Extra 1711/1713](https://keenetic.com/en/compare/routers?diff=1&products=keenetic-carrier-kn-1713%2Ckeenetic-carrier-kn-1711), [Viva 1910/1913](https://keenetic.com/en/compare/routers?diff=1&products=keenetic-skipper%2Ckeenetic-skipper-kn-1910).

Роутеры с 128 МБ требуют отдельной оценки нагрузки; полный комплект пока не рекомендуется. Модели с основной прошивкой ниже 5.0 не соответствуют требованиям полного комплекта. Если модель не указана, сверяйте её индекс, текущий Основной канал и поддержку Entware по документации производителя.

## Когда устройство не подходит

- Start KN-1110, Lite KN-1310, Speedster KN-3013, Sprinter KN-3711: нет USB для стандартной установки.
- 4G KN-1210/1211/1213, Extra KN-1714, Launcher KN-1221, Carrier KN-1721: USB предназначен для модемов, а не накопителей.
- 64 МБ ОЗУ: полный комплект VWARD 1.0.27 не рекомендуется.
- Встроенное хранилище Entware (UBIFS) вместо USB EXT4: VWARD на нём отдельно не проверен.

[Официальные ограничения USB](https://support.netcraze.ru/giga/nc-1013/ru/18484-connecting-a-usb-drive.html) · [Start и Lite](https://blog.keenetic.ru/posovetuyte-nedorogoy-router/) · [Speedster](https://keenetic.com/en/compare/routers?products=keenetic-hero-dsl%2Ckeenetic-hero-4g%2Ckeenetic-speedster%2Ckeenetic-skipper) · [Sprinter](https://keenetic.com/en/compare/routers?all=1&products=keenetic-titan%2Ckeenetic-sprinter).

## Размер пакета VWARD 1.0.27

| Платформа | Архив / распакованный пакет |
| --- | --- |
| MIPS LE | 15,43 / 48,71 МБ |
| MIPS BE | 15,54 / 48,71 МБ |
| ARM64 | 16,81 / 45,17 МБ |

Установщик проверяет свободное место с учётом временных копий: около 93 МиБ для MIPS LE/BE, 86,3 МиБ для ARM64. Размер установленной программы зависит также от выбранных компонентов и загруженных списков. [Манифест выпуска](../packages/manifest-1.0.27.tsv).

## Проверка до установки VWARD

1. Убедитесь, что на вашей модели доступен компонент «Поддержка открытых пакетов (OPKG)». Нужен рабочий Entware на USB-накопителе EXT4 и SSH.
2. Рекомендуется не менее 256 МБ ОЗУ. После установки Entware оставьте не менее 128 МиБ свободного места в `/opt` плюс запас под DNS-списки, журналы и резервные копии. Фиксированного минимального объёма флешки у VWARD нет. Установщик сам проверяет точный объём для выбранного пакета. Это место на диске, а не ОЗУ.
3. Если Entware уже установлен, [подключитесь по SSH](BEGINNER.md#6-подключитесь-по-ssh) и выполните блок ниже. Он скачивает только закреплённый аппаратный детектор, проверяет его SHA-256, выводит сведения и удаляет временный файл. VWARD не устанавливается, настройки роутера не изменяются.

```sh
(
  P=$(mktemp /tmp/vward-hw.XXXXXX) || exit 1
  trap 'rm -f "$P"' EXIT
  /opt/bin/wget -q --output-document="$P" https://raw.githubusercontent.com/Ziegfe1d/VWARD/edb589c702ba645bcc1b7962debee60353ed61f6/hardware-probe.sh &&
  printf '%s  %s\n' 3248881d6f1e5551db28e06ff9f4f13bda2ceb929bc3ffed9ac8707c990f3a56 "$P" | sha256sum -c - &&
  sh "$P" --summary
)
```

`package_id` должен быть `mipsle-softfloat`, `mips-softfloat` или `arm64`. Детектор сверяет реальную архитектуру Entware/ELF и ядро, показывает модель, версию ОС, память, свободное место и файловую систему. Результат подтверждает подбор пакета, но не гарантирует работу VPN/ADS на конкретной прошивке. При ошибке не продолжайте установку.

[Первая установка](BEGINNER.md) · [Установка и обновление 1.0.27](INSTALL-CURRENT.md) · [Диагностика](DIAGNOSTICS.md)
