#!/bin/sh
# VWARD: штатные объекты Keenetic. Другие интерфейсы и списки не меняем.
set -e
N=${VWARD_NDMC:-/bin/ndmc}
changed=0
ndm(){
  out=$("$N" -c "$1" 2>&1) || { printf '%s\n' "$out" >&2; return 1; }
  if printf '%s\n' "$out" | grep -Eiq 'error\[|error:|not found|invalid argument|permission denied'; then
    printf '%s\n' "$out" >&2; return 1
  fi
  printf '%s\n' "$out"
}
apply(){ ndm "$1"; changed=1; }
cfg=$(ndm 'show running-config')
cfg=$(printf '%s\n' "$cfg" | sed 's/^[[:space:]]*//')
has(){ printf '%s\n' "$cfg" | grep -Fqx "$1"; }
target(){ printf '%s\n' "$cfg" | awk -v g="$1" '$1=="route"&&$2=="object-group"&&$3==g{print $4}'; }
member(){ printf '%s\n' "$cfg" | awk -v g="$1" -v d="$2" '$1=="!"{a=0} $1=="object-group"{a=($2=="fqdn"&&$3==g)} a&&$1=="include"&&tolower($2)==d{n++} END{exit !n}'; }
ru=$(target RU_Segment); auto=$(target Auto_Domains)
[ -z "$ru" ] || [ "$ru" = ISP ] || { echo 'RU_Segment имеет другой маршрут; настройки сохранены без изменений.' >&2; exit 1; }
[ -z "$auto" ] || [ "$auto" = OpkgTun0 ] || { echo 'Auto_Domains имеет другой маршрут; настройки сохранены без изменений.' >&2; exit 1; }
# Never finish an existing interface by guesswork: it may be user-owned,
# or be left half-created by an interrupted initial installation.
if has 'interface OpkgTun0'; then
  if ! printf '%s\n' "$cfg" | awk '
    $1=="!" {a=0}
    $1=="interface" {a=($2=="OpkgTun0"&&NF==2)}
    a&&$1=="ip"&&$2=="address"&&$3~/^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+(\/[0-9]+)?$/&&$3!~/^0\.0\.0\.0(\/|$)/ {ok=1}
    a&&$1=="down" {down=1}
    END{exit !(ok&&!down)}'; then
    echo 'OpkgTun0 существует, но IPv4/состояние не подтверждены. Настройки не изменены.' >&2
    exit 1
  fi
fi
if ! has 'interface OpkgTun0'; then
  apply 'interface OpkgTun0'
  apply 'interface OpkgTun0 description VWARD'
  apply 'interface OpkgTun0 ip address 198.18.0.1 255.255.255.252'
  apply 'interface OpkgTun0 security-level public'
  apply 'interface OpkgTun0 ip tcp adjust-mss pmtu'
  apply 'interface OpkgTun0 up'
fi
has 'object-group fqdn RU_Segment' || apply 'object-group fqdn RU_Segment'
member RU_Segment ru || apply 'object-group fqdn RU_Segment include ru'
member RU_Segment xn--p1ai || apply 'object-group fqdn RU_Segment include xn--p1ai'
[ -n "$ru" ] || apply 'dns-proxy route object-group RU_Segment ISP auto'
has 'object-group fqdn Auto_Domains' || apply 'object-group fqdn Auto_Domains'
[ -n "$auto" ] || apply 'dns-proxy route object-group Auto_Domains OpkgTun0 auto'
for url in https://dns.google/dns-query https://cloudflare-dns.com/dns-query; do
  if ! printf '%s\n' "$cfg" | awk -v u="$url" '$1=="https"&&$2=="upstream"&&$3==u{ok=1} END{exit !ok}'; then
    apply "dns-proxy https upstream $url"
  fi
done
[ "$changed" = 0 ] || ndm 'system configuration save'
echo 'Штатная настройка Keenetic завершена.'
