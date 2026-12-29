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
# Keep indentation: KeeneticOS 5.2 adds FQDN routing inside ip policy.
# Only top-level dns-proxy may define the global routes we own.
has(){ printf '%s\n' "$cfg" | grep -Fqx "$1"; }
# Refuse ambiguous native routing before making even the first change.
if ! printf '%s\n' "$cfg" | awk '
  $1=="!" {frame=1; dns=0; critical=0; next}
  /^[^[:space:]]/ {
    dns=($1=="dns-proxy" && NF==1)
    critical=(dns || ($1=="object-group"&&$2=="fqdn") || ($1=="ip"&&$2=="policy"))
    if($1~/^(object-group|dns-proxy|interface|system|ip|user|hostname)$/) known=1
    if($1=="object-group"&&$2=="fqdn"&&NF==3) {g=tolower($3); if(g=="ru_segment"||g=="auto_domains") {if(++groups[g]>1 || ($3!="RU_Segment"&&$3!="Auto_Domains")) bad=1}; next}
    if($1=="dns-proxy"&&$2=="route"&&$3=="rule") bad=1
  }
  dns&&$1=="route"&&$2=="rule" {bad=1;next}
  dns&&$1=="route"&&$2=="object-group" {
    g=tolower($3); if(g=="ru_segment"||g=="auto_domains") {
      if(++routes[g]>1 || ($3!="RU_Segment"&&$3!="Auto_Domains") || NF<4 || NF>6 || (NF>=5&&$5!="auto") || (NF==6&&$6!="reject")) bad=1
    }
    next
  }
  {for(i=1;i<NF;i++) if($i=="object-group") {g=tolower($(i+1));if(g=="ru_segment"||g=="auto_domains") bad=1}}
  END{exit !(frame&&known&&!bad&&!critical)}'; then
  echo 'Не подтверждены глобальные DNS-маршруты или общие ссылки; настройки не изменены.' >&2
  exit 1
fi
target(){ printf '%s\n' "$cfg" | awk -v g="$1" '$1=="!"{dns=0;next} /^[^[:space:]]/{dns=($1=="dns-proxy"&&NF==1)} dns&&$1=="route"&&$2=="object-group"&&$3==g{print $4}'; }
member(){ printf '%s\n' "$cfg" | awk -v g="$1" -v d="$2" '$1=="!"{a=0;next} /^[^[:space:]]/{a=($1=="object-group"&&$2=="fqdn"&&$3==g&&NF==3)} a&&$1=="include"&&tolower($2)==d{n++} END{exit !n}'; }
ru=$(target RU_Segment); auto=$(target Auto_Domains)
[ -z "$ru" ] || [ "$ru" = ISP ] || { echo 'RU_Segment имеет другой маршрут; настройки сохранены без изменений.' >&2; exit 1; }
[ -z "$auto" ] || [ "$auto" = OpkgTun0 ] || { echo 'Auto_Domains имеет другой маршрут; настройки сохранены без изменений.' >&2; exit 1; }
# Never finish an existing interface by guesswork: it may be user-owned,
# or be left half-created by an interrupted initial installation.
if has 'interface OpkgTun0'; then
  if ! printf '%s\n' "$cfg" | awk '
    $1=="!" {a=0; next}
    /^[^[:space:]]/ {a=($1=="interface"&&$2=="OpkgTun0"&&NF==2)}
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
  if ! printf '%s\n' "$cfg" | awk -v u="$url" '$1=="!"{dns=0;next} /^[^[:space:]]/{dns=($1=="dns-proxy"&&NF==1)} dns&&$1=="https"&&$2=="upstream"&&$3==u{ok=1} END{exit !ok}'; then
    apply "dns-proxy https upstream $url"
  fi
done
[ "$changed" = 0 ] || ndm 'system configuration save'
echo 'Штатная настройка Keenetic завершена.'
