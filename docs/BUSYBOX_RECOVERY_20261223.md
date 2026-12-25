# BusyBox #179: отдельное восстановление пакета, 23.12.2026

Цель ограничена подтверждённым расхождением: работающий файл BusyBox 1.37.0, запись OPKG 1.38.0-5 `install hold installed`. Это не обычное обновление и не автоматическое снятие hold. Штатный отдельный вход `/opt/bin/vward-busybox-recover.sh` предназначен для явного запуска вне Entware, через firmware `/bin/sh`, только после согласованной операции. На Viva ничего не запускалось.

## Источник архивов

Получены по HTTPS с официального сервера Entware (с проверкой сертификата, без HTTP-переходов). У обоих control: `Package: busybox`, `Version: 1.37.0-6`, верная архитектура, `Depends: libc, libssp, librt, libpthread`.

| Architecture | URL | Size bytes | SHA256 from fetched bytes |
|---|---|---:|---|
| mipsel-3.4 | https://bin.entware.net/mipselsf-k3.4/archive/busybox_1.37.0-6_mipsel-3.4.ipk | 353409 | `9153db51d5bc8f6a9ee8e32d7072a588c7e794abc4c80e9214a6f666c4028289` |
| mips-3.4 | https://bin.entware.net/mipssf-k3.4/archive/busybox_1.37.0-6_mips-3.4.ipk | 351812 | `2666501f7428bdafa0e3d1192d4f61ef7dbeca682c4f13bf8ef081fa9e14b79b` |

Проверка `archive/Packages.gz`, `archive/prev/Packages.gz` и `archive/next/Packages.gz` не предоставила независимый исторический индекс (404 или timeout). Эти значения являются локально вычисленными пинами официального HTTPS-ответа, а не независимо опубликованными хешами/подписью Entware. Данные не скачиваются автоматически на устройство. На устройстве нужна независимая проверка архитектуры из OPKG, наличие выбранного pin-совместимого файла в `/opt/var/cache/vward/entware/`, строгое совпадение SHA256 уже работающего файла со старым payload, собственный firmware shell и все необходимые firmware утилиты вне Entware. Если хоть одно условие не выполняется, отказ до изменений. Не подменять archive другой сборкой. Если политика релиза требует независимой подписи архива, этот вопрос ещё открыт.

## Транзакция

Отдельная команда имеет подтверждение `BUSYBOX_RECOVERY`, а generic update продолжает блокировать BusyBox. Внешняя операция и lifecycle используют существующие locks; при `busybox.pending` обычные внешние операции/новые lifecycle updates блокируются. Приватный durable journal записывается до opkg. Настоящий `opkg --nodeps --force-downgrade install` получает только локальный pinned пакет, после проверки зависимостей и dry run; `opkg flag hold busybox` и независимое чтение записи, SHA, shell и applet links завершают проверку. Ни одного ручного изменения базы. При ошибке firmware shell возвращает копию бинарника, файл applet inventory и точные старые applet links, пытается подтвердить hold; journal остаётся, результат `package_state_requires_review`. Не выдавать его за полный откат состояния OPKG. При SIGKILL отдельный явный restore способен вернуть бинарник и ссылки, если lease старого процесса истёк и opkg не работает. Ручное удаление marker запрещено. В upstream 1.38.0-5 prerm сохраняет `.busybox.opkg-keep` и перенаправляет applet links; более старый postinst не чистит это имя. Recovery учитывает только известные ссылки, совпадающий сохранённый бинарник и отказывает при неизвестном объекте/конфликте.

## Проверки и границы

Isolated fixture, реальный entry point `/bin/sh script apply|restore`, с package manager stand-in: success, bad-sha, bad-arch, not-held, opkg-fail, hold-fail, keep-success, interrupted parent SIGKILL + explicit restore. Проверяется реальный результат состояния и запрет изменений для негативных тестов. Stand-in не доказывает, что точный старый Entware opkg выполнит downgrade held essential release или что firmware Viva располагает всеми независимыми инструментами. Нужна проверка на target после выпуска, только при отдельном разрешении владельца операции. Не обновлять firmware или воздействовать на VPN/DNS для этой проверки. При несовпадении native среды механизм безопасно откажет.
