#!/bin/sh
# VWARD: штатные объекты Keenetic. Другие интерфейсы и списки не меняем.
set -e
umask 077
preflight=0
fresh=0
case "$#" in
0) ;;
1) case "$1" in --check) preflight=1;; --check-fresh) preflight=1;fresh=1;; --apply-fresh) fresh=1;; *) exit 1;; esac;;
*) exit 1;;
esac
N=${VWARD_NDMC:-/bin/ndmc}
changed=0
P=${VWARD_PREPARE_STATE:-/opt/etc/vward-v1/router-prepare.pending}
prepared=0
ndm(){
  out=$("$N" -c "$1" 2>&1) || { printf '%s\n' "$out" >&2; return 1; }
  if printf '%s\n' "$out" | grep -Eiq 'error\[|error:|not found|invalid argument|permission denied'; then
    printf '%s\n' "$out" >&2; return 1
  fi
  printf '%s\n' "$out"
}
fail(){ echo "$1" >&2; exit 1; }
hash(){ h=$(printf '%s\n' "$1" | sha256sum) || return 1; h=${h%% *}; printf '%s\n' "$h" | grep -Eq '^[0-9a-f]{64}$' || return 1; printf '%s\n' "$h"; }
# Only known changes in the bootstrap's own scope may differ. Other group
# members, descriptions, policies, upstreams and unrelated config remain in the
# same normalized order. Unknown output forms fail closed in final checks.
foreign_hash(){ printf '%s\n' "$1" | awk -v own="$newtun" '
  BEGIN {header=1}
  !/^! \$\$\$ / {header=0}
  header && !seen_stamp && /^! \$\$\$ Last change: [A-Z][a-z][a-z], [0-9][0-9] [A-Z][a-z][a-z] [0-9][0-9][0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9] GMT$/ {seen_stamp=1; next}
  header && !seen_digest && /^! \$\$\$ Md5 checksum: [0-9A-Fa-f]+$/ && NF==5 && length($5)==32 {seen_digest=1; next}
  $1=="!" {if(scope=="")print "|"$0;scope="";next}
  /^[^[:space:]]/ {
    scope=""
    if($1=="interface"&&$2=="OpkgTun0"&&NF==2&&own==1){scope="tun";next}
    if($1=="object-group"&&$2=="fqdn"&&NF==3&&($3=="RU_Segment"||$3=="Auto_Domains")){scope=$3;next}
    if($1=="dns-proxy"&&NF==1){scope="dns";next}
  }
  scope=="tun" {next}
  scope=="RU_Segment"&&$1=="include"&&NF==2&&(tolower($2)=="ru"||tolower($2)=="xn--p1ai"){next}
  scope=="dns"&&$1=="route"&&$2=="object-group"&&(($3=="RU_Segment"&&$4=="ISP")||($3=="Auto_Domains"&&$4=="OpkgTun0"))&&NF==5&&$5=="auto"{next}
  scope=="dns"&&$1=="https"&&$2=="upstream"&&($3=="https://dns.google/dns-query"||$3=="https://cloudflare-dns.com/dns-query")&&(NF==3||(NF==4&&$4=="dnsm")){next}
  {print scope "|" $0}' | sha256sum | awk '{print $1}'; }
write_pending(){
  t=$(mktemp "${P%/*}/.router-prepare.XXXXXX") || fail 'Не удалось создать журнал подготовки; настройки не менялись.'
  expected="VWARD_NATIVE_PREPARE_1 $latest $foreign $newtun $changed"
  if ! printf '%s\n' "$expected" > "$t" || ! mv -f "$t" "$P" || [ ! -f "$P" ] || [ -L "$P" ] || [ "$(cat "$P")" != "$expected" ]; then rm -f "$t"; fail 'Не удалось записать журнал подготовки.'; fi
}
read_valid(){ ndm 'show running-config'; }
check_current(){ checked=$(read_valid) || fail 'Текущая конфигурация не читается.'; [ "$(hash "$checked")" = "$latest" ] || fail 'Конфигурация изменилась; подготовка отменена.'; }
cfg=$(read_valid) || fail 'Текущая конфигурация не читается.'
latest=$(hash "$cfg") || fail 'Не удалось проверить снимок конфигурации.'
newtun=1
if printf '%s\n' "$cfg" | grep -Fqx 'interface OpkgTun0'; then newtun=0; fi
if [ -e "$P" ] || [ -L "$P" ]; then
  [ -f "$P" ] && [ ! -L "$P" ] || fail 'Неизвестный журнал подготовки; настройки не изменены.'
  row=$(cat "$P")
  printf '%s\n' "$row" | awk 'NF!=5||$1!="VWARD_NATIVE_PREPARE_1"||length($2)!=64||$2~/[^0-9a-f]/||length($3)!=64||$3~/[^0-9a-f]/||$4!~/^[01]$/||$5!~/^[01]$/{bad=1} END{exit !(NR==1&&!bad)}' || fail 'Неизвестный журнал подготовки; настройки не изменены.'
  set -- $row
  [ "$2" = "$latest" ] || fail 'Конфигурация изменилась после прерывания; автоматическое сохранение отменено.'
  foreign=$3; newtun=$4; changed=$5; prepared=1
  [ "$(foreign_hash "$cfg")" = "$foreign" ] || fail 'Посторонняя конфигурация изменилась; сохранение отменено.'
else
  foreign=$(foreign_hash "$cfg")
fi
check_saved(){
  # Keenetic 5.2 may deny text access to startup-config. Do not silently save
  # unrelated unsaved changes if the initial saved state cannot be proven.
  running=$(ndm 'more running-config' 2>/dev/null) || running=
  startup=$(ndm 'more startup-config' 2>/dev/null) || startup=
  if [ -z "$running" ] || [ "$running" != "$startup" ] || [ "$running" != "$cfg" ]; then
    [ "${VWARD_ALLOW_SAVE_CURRENT:-0}" = 1 ] || fail 'Не подтверждено, что текущие настройки уже сохранены. Сохраните их вручную или повторите только если согласны сохранить все текущие настройки: VWARD_ALLOW_SAVE_CURRENT=1.'
    echo 'Подтверждено явное разрешение сохранить текущие настройки вместе с подготовкой VWARD.' >&2
  fi
}
begin(){
  [ "$prepared" = 0 ] || return 0
  check_saved
  check_current
  write_pending
  prepared=1
}
apply(){
  begin
  check_current
  # The journal still contains the previous exact fingerprint. Lost ACK with
  # changed readback is ambiguous and must HOLD on repeat, not pretend success.
  ndm "$1" || fail 'Команда не подтверждена; журнал сохранён.'
  now=$(read_valid) || fail 'Текущая конфигурация не читается; журнал сохранён.'
  [ "$(foreign_hash "$now")" = "$foreign" ] || fail 'Обнаружено постороннее изменение; сохранение отменено.'
  next=$(hash "$now") || fail 'Снимок не подтверждён; журнал сохранён.'
  [ "$next" = "$latest" ] || changed=1
  latest=$next
  write_pending
}
# Keep indentation: KeeneticOS 5.2 adds FQDN routing inside ip policy.
# Only top-level dns-proxy may define the global routes we own.
has(){ printf '%s\n' "$cfg" | grep -Fqx "$1"; }
# Refuse ambiguous native routing before making even the first change.
valid_native(){ printf '%s\n' "$cfg" | awk '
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
  END{exit !(frame&&known&&!bad&&!critical)}'; }
if ! valid_native; then
  echo 'Не подтверждены глобальные DNS-маршруты или общие ссылки; настройки не изменены.' >&2
  exit 1
fi
target(){ printf '%s\n' "$cfg" | awk -v g="$1" '$1=="!"{dns=0;next} /^[^[:space:]]/{dns=($1=="dns-proxy"&&NF==1)} dns&&$1=="route"&&$2=="object-group"&&$3==g{print $4}'; }
member(){ printf '%s\n' "$cfg" | awk -v g="$1" -v d="$2" '$1=="!"{a=0;next} /^[^[:space:]]/{a=($1=="object-group"&&$2=="fqdn"&&$3==g&&NF==3)} a&&$1=="include"&&tolower($2)==d{n++} END{exit !n}'; }
ru=$(target RU_Segment); auto=$(target Auto_Domains)
own_vpn=0; retained_ru=
ru_hash(){ printf '%s\n' "$cfg" | awk '
  /^![[:space:]]*$/ {if(scope=="ru")print;scope="";next}
  /^[^[:space:]]/ {scope="";if($0=="object-group fqdn RU_Segment")scope="ru";if($0=="dns-proxy")scope="dns"}
  scope=="ru" {print;next}
  scope=="dns"&&$1=="route"&&$2=="object-group"&&$3=="RU_Segment" {print}
 ' | sha256sum | awk '{print $1}'; }
if [ "$fresh" = 1 ]; then
  # RU is permanently preserved. A pre-existing, correctly configured list
  # and ISP binding can be reused read-only; never add members to foreign RU.
  if has 'object-group fqdn RU_Segment';then
    [ "$ru" = ISP ] && member RU_Segment ru && member RU_Segment xn--p1ai || fail 'Существующий RU_Segment имеет неполную или чужую настройку; список и маршрут сохранены.'
    retained_ru=$(ru_hash) || exit 1
  else
    [ -z "$ru" ] || fail 'Маршрут RU_Segment без подтверждённого списка.'
  fi
  # An existing Auto list has unknown ancestry; do not silently adopt it.
  if has 'object-group fqdn Auto_Domains' || [ -n "$auto" ];then fail 'Существующий Auto_Domains сохранён; его принадлежность новой установке не подтверждена.';fi
  own_vpn=1
fi
[ -z "$ru" ] || [ "$ru" = ISP ] || { echo 'RU_Segment имеет другой маршрут; настройки сохранены без изменений.' >&2; exit 1; }
[ -z "$auto" ] || [ "$auto" = OpkgTun0 ] || { echo 'Auto_Domains имеет другой маршрут; настройки сохранены без изменений.' >&2; exit 1; }
# The native interface ID is reserved by VWARD; do not adopt an unrelated
# interface with that ID/alias.  Also reject explicit IPv4 conflicts before
# any native write.  Default routes/AllowedIPs 0/0 are not subnet ownership;
# actual outbound selection is independently checked by setup's WAN discovery.
valid_tunnel_network(){ printf '%s\n' "$cfg" | awk '
  function ipnum(s, a,n,i,r) {
    n=split(s,a,"."); if(n!=4)return -1
    r=0; for(i=1;i<=4;i++){if(a[i]!~/^[0-9]+$/||a[i]+0>255)return -1;r=r*256+a[i]}
    return r
  }
  function block(mask, m,b,i) {
    if(mask~/^\/[0-9]+$/&&substr(mask,2)+0<=32){b=1;for(i=substr(mask,2)+0;i<32;i++)b*=2;return b}
    m=ipnum(mask); if(m<0)return 0
    b=4294967296-m; if(b<1)return 0
    while(b>1&&b%2==0)b/=2
    if(b!=1)return 0
    return 4294967296-m
  }
  function overlap(s,mask,host, a,n,b,p,lo,hi,i) {
    if(s=="default")return 0
    if(index(s,"/")>0){n=split(s,a,"/");if(n!=2||a[2]!~/^[0-9]+$/||a[2]+0>32||ipnum(a[1])<0)return 0;b=1;for(i=a[2]+0;i<32;i++)b*=2;s=a[1]}
    else{b=block(mask);if(!b){if(!host)return 0;b=1}}
    p=ipnum(s);if(p<0||b==4294967296)return 0
    lo=p-(p%b);hi=lo+b-1
    return lo<=base+3&&hi>=base
  }
  # The range parser covers explicit VPN pools and reservations.
  function pool(s,end,n, a,z) {
    a=ipnum(s);if(a<0)return 0
    if(end~/^[0-9]+$/&&end+0>0){z=a+end-1}
    else if(end==""&&n>0){z=a+n-1}
    else{z=ipnum(end)}
    if(z<a||z>4294967295)z=a
    return a<=base+3&&z>=base
  }
  BEGIN{base=ipnum("198.18.0.0"); ownNames["opkgtun0"]=1}
  function routetarget(pos, i) {
    i=pos+1; if(index($pos,"/")==0&&block($i)>0)i++
    if(ipnum($i)>=0)i++
    return name($i)
  }
  function name(s){gsub(/^"|"$/,"",s);return tolower(s)}
  /^!/ {iface=0;own=0;policy=0;server="";dhcppool=0;next}
  /^[^[:space:]]/ {
    iface=($1=="interface"&&NF==2)
    own=(iface&&$2=="OpkgTun0")
    policy=($1=="ip"&&$2=="policy"&&NF==3)
    server=($1~/^(sstp-server|vpn-server|oc-server)$/&&NF==1)?$1:""
    dhcppool=($1=="ip"&&$2=="dhcp"&&$3=="pool"&&NF==4)
    if($1=="interface"&&name($2)=="opkgtun0") {if(!own||++count>1)bad=1}
  }
  iface&&!own&&$1=="rename"&&name($2)=="opkgtun0" {bad=1}
  own&&$1=="rename"&&NF==2{ownNames[name($2)]=1}
  iface&&!own&&$1=="ip"&&($2=="address"||$2=="alias")&&overlap($3,$4,0){bad=1}
  iface&&!own&&$1=="allow-ips"&&overlap($2,$3,0){bad=1}
  # SSTP default=10; PPTP has model-dependent default <=64 (5.2 CLI guide).
  server!=""&&$1=="pool-range"&&pool($2,$3,server=="sstp-server"?10:(server=="vpn-server"?64:1)){bad=1}
  server!=""&&$1=="static-ip"&&overlap($NF,"",1){bad=1}
  $1~/^(sstp-server|vpn-server|oc-server)$/&&$2=="pool-range"&&pool($3,$4,$1=="sstp-server"?10:($1=="vpn-server"?64:1)){bad=1}
  $1~/^(sstp-server|vpn-server|oc-server)$/&&$2=="static-ip"&&overlap($NF,"",1){bad=1}
  $1~/^(l2tp-server|virtual-ip)$/&&$2=="range"&&pool($3,$4,1){bad=1}
  $1~/^(l2tp-server|virtual-ip)$/&&$2=="static-ip"&&overlap($NF,"",1){bad=1}
  dhcppool&&$1=="range"&&pool($2,$3,1){bad=1}
  $1=="ip"&&$2=="route"&&overlap($3,$4,1){targets[++nroute]=routetarget(3)}
  policy&&$1=="route"&&overlap($2,$3,1){targets[++nroute]=routetarget(2)}
  $1=="ip"&&$2=="policy"&&$4=="route"&&overlap($5,$6,1){targets[++nroute]=routetarget(5)}
  END{for(i=1;i<=nroute;i++)if(!ownNames[targets[i]])bad=1;exit bad+0}' ; }
if ! valid_tunnel_network; then
  fail 'Имя или подсеть 198.18.0.0/30 туннеля VWARD конфликтует с существующей настройкой; параметры не изменены.'
fi
# Existing exact native shape is accepted for legacy VWARD/retry, not an
# arbitrary custom interface. Upgrade of already-installed VWARD retains its
# separate configuration path; no native addresses are rewritten here.
if has 'interface OpkgTun0'; then
  if ! printf '%s\n' "$cfg" | awk '
    /^!/ {a=0;next} /^[^[:space:]]/ {a=($1=="interface"&&$2=="OpkgTun0"&&NF==2); if(a)count++}
    a&&$1=="description"{desc++;if(NF==2&&($2=="VWARD"||$2=="\"VWARD\""))descok=1}
    a&&$1=="ip"&&$2=="address"{addr++;if(($3=="198.18.0.1"&&$4=="255.255.255.252"&&NF==4)||($3=="198.18.0.1/30"&&NF==3))ipok=1}
    a&&$1=="security-level"{sec++;if($2=="public"&&NF==2)secok=1}
    a&&$1=="ip"&&$2=="tcp"&&$3=="adjust-mss"&&$4=="pmtu"&&NF==4{mss=1}
    a&&$1=="up"&&NF==1{up=1}
    a&&$1=="down"{down=1}
    END{exit !(count==1&&desc==1&&descok&&addr==1&&ipok&&sec==1&&secok&&mss&&up&&!down)}'; then
    fail 'OpkgTun0 уже существует с непроверенной конфигурацией VWARD; чужой интерфейс не используется, параметры не изменены.'
  fi
fi
if [ "$fresh" = 1 ] && has 'interface OpkgTun0'; then
  fail 'Существующий OpkgTun0: принадлежность новой установке не подтверждена.'
fi
if [ "$fresh" = 1 ] && [ -e "$P" ]; then fail 'Незавершённая подготовка требует проверки.'; fi
if [ "$fresh" = 1 ] && { [ -e "${P%/*}/vpn-prepare-owned" ] || [ -L "${P%/*}/vpn-prepare-owned" ]; };then fail 'Существующий журнал владения VPN требует проверки.';fi
if [ "$preflight" = 1 ]; then
  if [ "$fresh" = 1 ];then check_saved;fi
  echo 'Проверка VPN пройдена, штатные настройки не менялись.'
  exit 0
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
# Re-read every managed object before any save. An ACK is not configuration
# readback, and a partial interface must never be treated as prepared.
if [ "$prepared" = 1 ]; then
  cfg=$(read_valid) || fail 'Текущая конфигурация не читается; журнал сохранён.'
  valid_native || fail 'Штатные маршруты неоднозначны; сохранение отменено.'
  [ "$(hash "$cfg")" = "$latest" ] && [ "$(foreign_hash "$cfg")" = "$foreign" ] || fail 'Конфигурация изменилась; сохранение отменено.'
  has 'interface OpkgTun0' && has 'object-group fqdn RU_Segment' && has 'object-group fqdn Auto_Domains' || fail 'Штатные объекты не подтверждены.'
  member RU_Segment ru && member RU_Segment xn--p1ai && [ "$(target RU_Segment)" = ISP ] && [ "$(target Auto_Domains)" = OpkgTun0 ] || fail 'Штатные маршруты не подтверждены.'
  for url in https://dns.google/dns-query https://cloudflare-dns.com/dns-query; do
    printf '%s\n' "$cfg" | awk -v u="$url" '$1=="!"{dns=0;next} /^[^[:space:]]/{dns=($1=="dns-proxy"&&NF==1)} dns&&$1=="https"&&$2=="upstream"&&$3==u{ok=1} END{exit !ok}' || fail 'Штатный DoH не подтверждён.'
  done
  if [ "$newtun" = 1 ]; then
    printf '%s\n' "$cfg" | awk '$1=="!"{a=0;next} /^[^[:space:]]/{a=($1=="interface"&&$2=="OpkgTun0"&&NF==2);if(a)n++} a&&$1=="description"&&($2=="VWARD"||$2=="\"VWARD\""){d=1} a&&$1=="ip"&&$2=="address"&&(($3=="198.18.0.1"&&$4=="255.255.255.252")||$3=="198.18.0.1/30"){ip=1} a&&$1=="security-level"&&$2=="public"{s=1} a&&$1=="ip"&&$2=="tcp"&&$3=="adjust-mss"&&$4=="pmtu"{m=1} a&&$1=="up"{u=1} a&&$1=="down"{bad=1} END{exit !(n==1&&d&&ip&&s&&m&&u&&!bad)}' || fail 'Полная настройка OpkgTun0 не подтверждена; конфигурация не сохранена.'
  fi
  if [ -n "$retained_ru" ];then [ "$(ru_hash)" = "$retained_ru" ] || fail 'Сохранённый RU_Segment изменился во время подготовки; сохранение отменено.';fi
  if [ "$changed" = 1 ]; then
    check_current
    # Documented KN-1913 synchronous copy, not the asynchronous save request.
    out=$(ndm 'copy running-config startup-config') || fail 'Сохранение не подтверждено; журнал сохранён для повтора.'
    printf '%s\n' "$out" | grep -Fqx -e 'Copied: running-config -> startup-config' -e 'Core::FileSystem::Repository: Copied "flash:startup-config".' || fail 'Подтверждение сохранения неизвестно; журнал сохранён для повтора.'
    printf '%s\n' "$out"
  fi
  if [ "$own_vpn" = 1 ];then
    owned_hash(){ printf '%s\n' "$cfg" | awk -v want="$1" '
      /^![[:space:]]*$/ {if(scope==want&&want!="dns") print "!";scope="";next}
      /^[^[:space:]]/ {scope="";if($1=="interface"&&$2=="OpkgTun0"&&NF==2)scope="tun";if($1=="object-group"&&$2=="fqdn"&&$3=="Auto_Domains"&&NF==3)scope="auto";if($1=="dns-proxy"&&NF==1)scope="dns"}
      NF&&scope==want&&want!="dns" {$1=$1;print $0;next}
      want=="dns"&&scope=="dns"&&$1=="route"&&$2=="object-group"&&$3=="Auto_Domains"&&$4=="OpkgTun0"&&NF==5&&$5=="auto" {$1=$1;print $0}
    ' | sha256sum | awk '{print $1}'; }
    tun_hash=$(owned_hash tun) || fail 'Владение туннелем не подтверждено.'
    auto_hash=$(owned_hash auto) || fail 'Владение Auto не подтверждено.'
    route_hash=$(owned_hash dns) || fail 'Владение маршрутом Auto не подтверждено.'
    r="${P%/*}/vpn-prepare-owned"
    [ ! -e "$r" ] && [ ! -L "$r" ] || fail 'Существующий журнал владения VPN не заменён.'
    t=$(mktemp "${P%/*}/.vpn-owned.XXXXXX") || exit 1
    printf 'VWARD_VPN_OWNED_2 %s %s %s\n' "$tun_hash" "$auto_hash" "$route_hash" > "$t" && mv -f "$t" "$r" || { rm -f "$t"; exit 1; }
  fi
  rm -f "$P"
  echo 'Штатная настройка Keenetic завершена.'
else
  echo 'Штатные объекты уже настроены; сохранение не выполнялось.'
fi
