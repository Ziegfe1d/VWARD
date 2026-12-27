# #165 — отдельная регрессия резервного переноса защищённых маршрутов

База: кандидат fix.40.3 `70503fd270396efc3c72e196003c12203722f205`.
Связь: `AGENT_LIFECYCLE_ACCEPTANCE.md`, `SERVICE_ROUTING_182.md`.
Только автоматический перенос отдельного доменного списка; никаких переключений
реальных режимов, маршрутов, DNS, устройств, подписанного updater/feed.

## Уточнение исходного риска

`auto` — штатная старая политика с допустимым прямым выходом при отказе VPN
(ROADMAP fix.24, прежние тесты `FAILOPEN_DOWN`). В свою очередь `auto reject`
является отдельным native Exclusive контрактом, предполагающим запрет WAN при
неактивном интерфейсе, и требует подтверждения на конкретной прошивке. Сам факт
`interface down` не доказывает утечку Exclusive. Эти режимы нельзя смешивать.
`force-vpn.conf` или подпись «всегда через VPN» без native Exclusive не является
доказательством отказобезопасности клиентских потоков при любом отказе.

## Дефект, воспроизведённый локально (RED)

Настоящий `vward-tunnel-guard.sh` читает успешный health основного туннеля,
quality двух неудачных проб другого интерфейса и известный резервный.
`lists_fallback` первоначально терял все опции строки, сохранял только имя
группы и цель. Вызов штатного `vward-console-config.sh domain-list` из guard
выбирал `core_list route` с default auto либо Shell `... route ... auto`.
Тест эмулирует только ответы Keenetic/native CLI, профили и quality: выполняются
реальный guard, фактический CLI writer, его admission/CHANGE и исходящие
NDM-команды в изолированных каталогах.

| Группа | Исходная native строка | Результат исходного кода |
|---|---|---|
| Strict | OpkgTun1 auto reject | OpkgTun2 auto — **защитный параметр утрачен** |
| Ordinary | OpkgTun1 auto | OpkgTun2 auto — штатный перенос |
| Provider | ISP auto | ISP auto — без изменений |

На исходной версии `ACTION=KEEP_UP, ListsMoved=2`: проблема не в самом статусе
основного VPN, а в автоматическом переносе чужого списка с особой политикой.
Фильтр первого снимка сам по себе недостаточен: во втором RED модель владельца
добавила reject между чтением guard и свежим чтением writer, и исходный writer
также записал auto. Дополнительный RED: изменение цели владельцем до writer
было перезаписано устаревшей заявкой guard.

## Минимальный fix

1. Guard включает в список автоматического переноса/возврата лишь единственную
   строку группы (без case-дублей) со **строго** обычной опцией `auto`.
   Exclusive, неизвестные и многозначные строки не передаются writer.
2. Guard передаёт исходный target как свидетельство планирования. При повторном
   чтении writer под CHANGE проверяются полный образ группы, уникальный
   native-маршрут, option=auto, текущий tunnel и ожидаемый target (если его
   передал новый guard). Если во время ожидания владелец сменил политику/цель,
   `tunnel_route_policy_unverified` (75); собственная актуальная цель = unchanged.
   Другой выбранный DNS policy не открывается через автоматический путь; её marker повторно проверяется после взятия CHANGE.
3. Для guard используется отдельный Go `retarget-auto from target group`
   вместо `route` с default options и обычного `retarget`: строгий AUTO в
   авторитетном чтении и существующем CAS предохраняет и от позднего удаления
   параметра auto, и от появления Exclusive. Отказ Go, в том числе неизвестная
   команда на старом установленном ядре, не переводится в Shell fallback.
   Обычный ручной Go retarget сохраняется; если ядро отсутствует или отключено,
   старый Shell writer повторно проверяет точную строку и отсутствие выбранной
   DNS-политики под CHANGE до первой записи.
4. Никаких изменений в старой осознанной AUTO fail-open ветке, режимах
   по умолчанию, переключателях, собственном туннеле и ручном вызове
   `domain-list` без флага guard. Native-редактирование вне shared lock
   после последней проверки не считается атомарно сериализованным;
   сквозная приёмка реального target packet path остаётся открытой.

## Проверки

- `check-agent-protected-fallback.py`: RED исходный writer (не только mock),
  затем второй RED с reject во время ожидания и третий RED с owner target edit.
  GREEN: оба sh и BusyBox ash; Strict сохраняет OpkgTun1 auto reject,
  Ordinary переходит на OpkgTun2 auto, Provider остаётся ISP. Оба отказных
  owner-edit сценария не отправляют новую native строку Strict к резерву.
  Пять образов reject/reject auto/auto reject/несколько строк/неизвестные опции
  остаются неизменными в scheduler и прямом вызове writer. Обычная ручная
  и автоматическая VPN→VPN миграция и допустимый fail-open основного VPN
  сохранены. Отдельная проверка boundary dispatch: Go retarget-auto и отсутствие
  Shell fallback при явном отказе и неподдерживаемой команде старого ядра
  (mock вызова Go, не сетевой тест). Дополнительный RED→GREEN — появление
  DNS marker при чтении writer после первого допуска.
- `TestRetargetPreservesReject` выполняет фактический Go listops transaction
  над native model: появление reject в авторитетном образе приводит к
  refused, 0 команд/батчей, прежний target и обе опции сохранены. Это обычный
  retarget; дополнительный guard-specific `retarget-auto`
  проверяется отдельно с поздним удалением auto и CAS. Для новой Go-команды
  бинарники требуется пересобрать штатной закреплённой версией Go.
- Существующие regression suites: tunnel-fallback, tunnel-http-evidence,
  tunnel-move, tunnel-lost-sweep, console-domain-lists; shell syntax.

Остаётся HOLD: доказательство клиентского IPv4/IPv6/UDP пути на native Exclusive
при DOWN; старые force-vpn и auto-маршруты не превращены в Exclusive автоматически.
Ручное редактирование маршрута и автоматический перевод основного туннеля
остаются отдельными контрактами; незапрошенное изменение существующей политики
недопустимо. Ни один результат стенда не является подтверждением native FIB
или реального трафика Viva.

Mixed-version handover: an older scheduler may omit the expected source interface. The new writer refuses a move without that source proof; already-correct ordinary AUTO is a no-op.
