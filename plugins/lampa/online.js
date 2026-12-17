/* Lampa Independent Sources 0.11.0
 * Independent public interfaces, no Showy credentials or telemetry.
 * WTCH source registry; AniLiberty API; VK public guest search and player; authorized catalogues.
 * VK public web API protocol reference: https://github.com/Sophiedevops/lampa-vkvideo-plugin (independent implementation).
 * RUTUBE public search + official embed; PeerTube/Sepia Search; Internet Archive licensed videos.
 * Optional provider-issued credentials: Kodik, YouTube, KinoPub and Dailymotion Player ID.
 * Vimeo public oEmbed. KinoPub documented API: https://kinoapi.com/ (own authorized token only).
 * Unified public and configured-provider searches; RUTUBE studio filter by channel ID.
 * Studio references: https://rutube.ru/u/mosfilmofficial/ ; https://www.lenfilm.ru/news/2022/03/Kanal_Lenfilma_na_Rutube_Telegram
 * Providers retain their own restrictions and advertising. */
(function (w) {
  'use strict';
  if (w.lampaIndependentSourcesReady || !w.Lampa) return;
  var L = w.Lampa, $ = w.jQuery || w.$, installed = false, generation = 0;
  var key = 'lampa_open_sources_catalog';
  var providerIds = ["filmix", "filmixtv", "fxapi", "filmixrezka", "rezka", "pizdatoehd", "getstv", "kinopub", "zetflixdb", "collaps", "hdvb", "kodik", "bamboo", "eneyida", "kinoukr", "uafilm", "uakino", "kinotochka", "remux", "anilibria", "animedia", "animego", "animevost", "animebesst", "alloha", "mirage", "phantom", "animelib", "moonanime", "vibix", "fancdn", "cdnvideohub", "vokino", "hydraflix", "videasy", "vidsrc", "movpi", "vidlink", "smashystream", "autoembed", "pidtor", "videoseed", "iptvonline", "veoveo", "kinoflix", "leproduction", "vkmovie", "kinogo", "kinobase", "asiage", "geosaitebi", "mikai", "dreamerscast"];
  var providerNames = {vkmovie:'VK Видео',anilibria:'AniLiberty (AniLibria)',kinopub:'KinoPub',kodik:'Kodik',filmix:'Filmix',rezka:'HDRezka'};
  var providerNotes = {filmix:'Собственная авторизация Filmix; отдельный адаптер не реализован',rezka:'Найдены неофициальные парсеры; независимый разрешённый API не подтверждён',collaps:'Подключение с реквизитами поставщика; адаптер не реализован',alloha:'Подключение с реквизитами поставщика; адаптер не реализован',vkmovie:'Гостевой поиск VK и плеер; доступность определяет VK',anilibria:'Публичный API; доступность видео определяет поставщик',kinopub:'Свой действующий токен KinoPub; поиск, сезоны, серии и качество',kodik:'Поиск и официальный плеер с собственным ключом Kodik'};
  function providerName(id) { return providerNames[id] || id; }
  function providerNote(id) { return providerNotes[id] || 'Независимый API не подтверждён'; }
  var icon = '<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7"><rect x="3" y="4" width="18" height="16" rx="3"/><path d="m10 8 6 4-6 4z"/></svg>';
  function str(x) { return typeof x === 'string' ? x : ''; }
  function clean(x) { return str(x).replace(/<[^>]*>/g, '').replace(/[\r\n\t]/g, ' ').slice(0, 250); }
  function esc(x) { return clean(x).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;'); }
  function normalize(x) { return str(x).toLowerCase().replace(/^\s+|\s+$/g, '').replace(/\s+/g, ' '); }
  function https(x) { return /^https:\/\/[a-z0-9.-]+(?::[0-9]+)?(?:[/?#]|$)/i.test(str(x)) && !/[\s\\<>]/.test(x); }
  function media(x) { return https(x) && /\.(mp4|m4v|webm|ogv|ogg|m3u8|mpd)(?:[?#]|$)/i.test(x); }
  function type(m) { return m.media_type === 'tv' || m.number_of_seasons || (!m.title && m.name) ? 'tv' : 'movie'; }
  function title(m) { return str(m.title || m.name || m.original_title || m.original_name); }
  function year(m) { return str(m.release_date || m.first_air_date).slice(0,4); }
  function match(m, row) {
    if (!row || row.type !== type(m)) return false;
    if (row.tmdb_id !== undefined && row.tmdb_id !== null) return !!m.id && String(m.id) === String(row.tmdb_id);
    var y = year(m), t = normalize(row.title);
    return !!y && String(row.year) === y && !!t && [m.title,m.name,m.original_title,m.original_name].some(function(n){ return normalize(n) === t; });
  }
  function noty(s) { if (L.Noty) L.Noty.show(s); }
  function back() { if (L.Controller) L.Controller.toggle('content'); }
  function select(heading, items, next) {
    var stamp=generation;
    L.Select.show({title:heading,items:items,onBack:back,onSelect:function(item){if(stamp===generation)next(item);}});
  }
  function request(url, done, body, headers) {
    if (!https(url)) return done('Некорректный HTTPS-адрес');
    if ( typeof L.Reguest === 'function' && (w.Android || w.AndroidJS || /Android/i.test((w.navigator || {}).userAgent || ''))) {
      var complete = false, timer, net;
      function finish(err,data) {
        if (complete) return; complete=true; w.clearTimeout(timer); done(err,data);
      }
      timer=w.setTimeout(function(){finish('Превышено время ожидания');},13000);
      try {
        net=new L.Reguest(); if(net.timeout)net.timeout(12000);
        net.native(url,function(raw){
          try { if(typeof raw==='string' && raw.length>2000000) return finish('Ответ слишком большой');
            var data=typeof raw==='string'?JSON.parse(raw):raw;
            if(!data || typeof data!=='object')return finish('Некорректный JSON');
            finish(null,data);
          } catch(e){finish('Некорректный JSON');}
        },function(e){var status=Number(e && e.status);finish(status>=400 && status<=599?'HTTP '+status:'Ошибка сети');},body || false,{dataType:'text',type:body?'POST':'GET',headers:headers || (body?{'Content-Type':'application/x-www-form-urlencoded'}:{})});
      } catch(e){finish('Нативный HTTP недоступен');}
      return;
    }
    var xhr = new w.XMLHttpRequest(), called = false;
    function end(err, result) { if (!called) { called = true; done(err,result); } }
    try {
      xhr.open(body ? 'POST' : 'GET', url, true); xhr.timeout = 12000; xhr.withCredentials = false;
      if(body) xhr.setRequestHeader('Content-Type','application/x-www-form-urlencoded');
      if(headers) Object.keys(headers).forEach(function(k){xhr.setRequestHeader(k,headers[k]);});
      xhr.onload = function(){
        if (xhr.status < 200 || xhr.status >= 300) return end('HTTP ' + xhr.status);
        if (xhr.responseText.length > 2000000) return end('Ответ слишком большой');
        var result; try { result = JSON.parse(xhr.responseText); } catch(e) { return end('Некорректный JSON'); }
        end(null,result);
      };
      xhr.onerror = function(){end('Ошибка сети или CORS');};
      xhr.ontimeout = function(){end('Превышено время ожидания');};
      xhr.send(body || null);
    } catch(e) { end('Не удалось выполнить запрос'); }
  }
  var aniBase = 'https://aniliberty.top/api/v1';
  function vkPage(url) {
    return /^https:\/\/(?:vkvideo\.ru|vk\.com|vk\.ru)\/video-?\d+_\d+(?:[?#][^\s<>\\]*)?$/i.test(str(url)) && https(url);
  }
  // Accept only provider-generated embed URLs, never arbitrary iframe markup.
  function vkEmbed(url) {
    url = str(url).trim().replace(/&amp;/g, '&');
    if (!https(url) || !/^https:\/\/(?:vkvideo\.ru|vk\.com|vk\.ru)\/video_ext\.php\?[^#]+$/i.test(url)) return '';
    var parts = url.split('?'), args = Object.create(null), fields = parts[1].split('&');
    for (var i = 0; i < fields.length; i++) {
      var pair = fields[i].split('=');
      if (pair.length !== 2 || !/^[a-z_]+$/i.test(pair[0]) || Object.prototype.hasOwnProperty.call(args,pair[0])) return '';
      args[pair[0]] = pair[1];
    }
    if (!/^-?\d{1,20}$/.test(args.oid || '') || !/^\d{1,20}$/.test(args.id || '')) return '';
    if (args.hash && !/^[a-z0-9_-]{1,128}$/i.test(args.hash)) return '';
    // Only pass documented video identity and public embed options.
    var q = 'oid='+args.oid+'&id='+args.id;
    if (args.hash) q += '&hash='+args.hash;
    if (/^[0-4]$/.test(args.hd || '')) q += '&hd='+args.hd;
    return parts[0]+'?'+q;
  }
  function playVK(url) {
    url=vkEmbed(url);
    if(!url)return noty('Нужна HTTPS-ссылка из кода встраивания VK Видео');
    playFrame(url,'VK Видео');
  }
  function playFrame(url, label) {
    if (!https(url)) return noty('Некорректная ссылка плеера');
    back();
    if (!$ || !L.Modal || !L.Modal.open) return openPage(url);
    var body = $('<div class="independent-video-frame" style="width:100%;height:68vh;min-height:180px"></div>');
    var frame = $('<iframe style="width:100%;height:100%;border:0;background:#000" allow="autoplay; encrypted-media; fullscreen; picture-in-picture" referrerpolicy="strict-origin-when-cross-origin" allowfullscreen></iframe>');
    frame.attr('src',url); body.append(frame);
    var closed=false;
    function close() { if(closed)return;closed=true;frame.remove();L.Modal.close();back(); }
    try {
      L.Modal.open({title:label+' — плеер поставщика',html:body,size:'full',mask:false,
        buttons:[{name:'Открыть отдельно',onSelect:function(){close();openPage(url);}},{name:'Закрыть',onSelect:close}],onBack:close});
    } catch(e) { frame.remove(); openPage(url); }
  }
  function input(heading, next) {
    if (!L.Input || !L.Input.edit) return noty('В этой версии Lampa нет ввода текста');
    var stamp=generation;
    back(); L.Input.edit({title:heading,value:'',free:true,nosave:true},function(value){
      if(stamp!==generation)return;
      value=str(value).trim(); if(!value)return back(); next(value);
    });
  }
  function vkResults(data) {
    var rows=data && data.response && data.response.items;
    if(!Array.isArray(rows))return [];
    return rows.filter(function(r){return publicFlag(r) && /^-?\d+$/.test(String(r.owner_id)) && /^\d+$/.test(String(r.id));}).slice(0,40).map(function(r){
      var page='https://vkvideo.ru/video'+r.owner_id+'_'+r.id;
      return {title:clean(r.title)||'Видео VK',subtitle:r.duration ? Math.floor(Number(r.duration)/60)+' мин' : '',url:page,embed:vkEmbed(r.player),page:true};
    });
  }
  function vkApiSearch(m,activity,token) {
    if(!/^[A-Za-z0-9_.-]{10,4096}$/.test(token))return noty('Некорректный токен VK');
    var id=++generation;
    var body='access_token='+encodeURIComponent(token)+'&v=5.199&count=30&adult=0&filters=vk&q='+encodeURIComponent([title(m),year(m)].filter(Boolean).join(' '));
    token=''; back(); noty('Поиск VK…');
    request('https://api.vk.com/method/video.search',function(err,data){
      if(!current(id,activity))return;
      if(err)return noty(err);
      if(data && data.error)return noty('VK отклонил запрос (код '+(Number(data.error.error_code)||0)+'). Проверь доступ приложения и токен.');
      var rows=vkResults(data); if(!rows.length)return noty('VK: видео не найдены');
      showRows(rows,m);
    },body);
  }
  // A guest session is requested from VK itself; no credentials from Showy,
  // no third-party token service and no attempt to override VK access decisions.
  var guestToken='', guestUntil=0;
  var vkGuestBase='https://api.vkvideo.ru/method/';
  var vkGuestArgs='v=5.236&client_id=52461373&lang=ru';
  function vkGuestSession(done, still) {
    if(guestToken && Date.now()<guestUntil)return done(null,guestToken);
    var stamp=generation;
    request(vkGuestBase+'auth.getAnonymToken?'+vkGuestArgs,function(err,data){
      if(still ? !still() : stamp!==generation)return done('Запрос отменён');
      if(err)return done(err);
      var r=data && data.response;
      if(!r || !/^[A-Za-z0-9_.-]{10,4096}$/.test(str(r.token)))return done('VK не предоставил гостевой доступ');
      guestToken=r.token;
      var expiry=Number(r.expired_at)*1000;
      guestUntil=Math.min(Date.now()+3600000,expiry> Date.now()?expiry-60000:Date.now()+60000);
      done(null,guestToken);
    });
  }
  function vkGuestRows(data) {
    var r=data && data.response || {}, seen=Object.create(null), rows=[];
    var lists=[r.videos,r.items,r.catalog_videos];
    lists.forEach(function(list){
      if(!Array.isArray(list))return;
      list.slice(0,200).forEach(function(v){
        v=v && (v.video || v);
        if(!v || !/^-?\d{1,20}$/.test(String(v.owner_id)) || !/^\d{1,20}$/.test(String(v.id)))return;
        if(v.is_private || v.is_deleted || v.is_blocked || v.is_restricted || v.is_paid || v.can_view===0 || v.can_view===false || v.can_embed===0 || v.can_embed===false || v.can_play===0 || v.can_play===false || v.age_restriction>=18)return;
        var k=v.owner_id+'_'+v.id;
        if(seen[k] || rows.length>=40)return;
        var embed=vkEmbed(v.player);
        if(!embed)return; // Only provider-supplied public embed, no reconstructed restricted URLs.
        seen[k]=true;
        rows.push({title:clean(v.title)||'Видео VK',subtitle:v.duration?Math.floor(Number(v.duration)/60)+' мин':'',url:'https://vkvideo.ru/video'+k,embed:embed,page:true});
      });
    });
    return rows;
  }
  function vkGuestSearch(m,activity) {
    var id=++generation;
    back();noty('Поиск публичных видео VK…');
    vkGuestSession(function(err,token){
      if(!current(id,activity))return;
      if(err)return noty(err+' — доступен поиск на сайте VK');
      var q=[title(m),year(m)].filter(Boolean).join(' ');
      request(vkGuestBase+'catalog.getVideoSearch?'+vkGuestArgs+'&need_blocks=1&q='+encodeURIComponent(q)+'&access_token='+encodeURIComponent(token),function(e,data){
        if(!current(id,activity))return;
        if(e)return noty(e);
        if(!data || data.error){guestToken='';guestUntil=0;return noty('VK не предоставил результаты гостевого поиска');}
        var rows=vkGuestRows(data);
        if(!rows.length)return noty('Нет публичных видео с разрешённым встраиванием');
        showRows(rows,m);
      });
    });
  }
  function vkMenu(m,activity) {
    select('VK Видео',[
      {title:'Поиск без аккаунта',subtitle:'Публичная гостевая сессия VK; без Showy',kind:'guest'},
      {title:'Найти на VK Видео',subtitle:'Официальный сайт VK',kind:'search'},
      {title:'Поиск через API VK',subtitle:'Требуется собственный пользовательский токен; не сохраняется плагином',kind:'api'},
      {title:'Вставить ссылку на видео',subtitle:'Официальный код встраивания для текущей карточки',kind:'embed'}
    ],function(item){
      if(item.kind==='guest') return vkGuestSearch(m,activity);
      if(item.kind==='search') return openPage('https://vkvideo.ru/?q='+encodeURIComponent([title(m),year(m)].filter(Boolean).join(' ')));
      if(item.kind==='api') return input('Токен своего приложения VK (не сохраняется)',function(token){vkApiSearch(m,activity,token);});
      if(item.kind==='embed') return input('Ссылка VK из кода встраивания',function(url){if(vkEmbed(url))return playVK(url);if(vkPage(url))return openPage(url);noty('Некорректная ссылка VK');});
    });
  }
  function openPage(url) {
    if (!https(url)) return noty('Некорректная ссылка');
    back();
    try { var a = w.document.createElement('a'); a.href=url; a.target='_blank'; a.rel='noopener noreferrer'; a.click(); }
    catch(e) { noty('Не удалось открыть внешний плеер'); }
  }
  function aniNames(r) { var n = r && r.name || {}; return [n.main,n.english,n.alternative]; }
  function aniRows(data,m) {
    if (!Array.isArray(data)) return [];
    var names=[m.title,m.name,m.original_title,m.original_name].map(normalize).filter(Boolean), y=year(m);
    return data.filter(function(r){return r && /^\d+$/.test(String(r.id)) && aniNames(r).some(function(n){return names.indexOf(normalize(n))>=0;}) && (!y || !r.year || String(r.year)===y);}).slice(0,20);
  }
  function aniEpisodes(data) {
    if (!data || !Array.isArray(data.episodes)) return [];
    return data.episodes.slice().sort(function(a,b){return Number(a.sort_order || a.ordinal || 0)-Number(b.sort_order || b.ordinal || 0);}).map(function(e){
      var variants=[1080,720,480].map(function(q){return {quality:q,url:e['hls_'+q]};}).filter(function(v){return media(v.url);});
      return {title:'Серия '+String(e.ordinal || e.sort_order || '?')+(e.name?' · '+clean(e.name):''),variants:variants};
    }).filter(function(e){return e.variants.length;});
  }
  function current(id,activity) {
    var a=L.Activity && L.Activity.active(); return id===generation && (!activity || (a && a.activity===activity));
  }
  function aniSearch(m,activity) {
    var id=++generation, t=title(m); back(); noty('Поиск AniLiberty…');
    request(aniBase+'/app/search/releases?query='+encodeURIComponent(t),function(err,data){
      if(!current(id,activity))return;
      if(err)return noty(err);
      var rows=aniRows(data,m);
      chooseAni(rows,m,activity);
    });
  }
  function chooseAni(rows,m,activity) {
    if(!rows.length)return noty('Точное совпадение AniLiberty не найдено');
    select('AniLiberty — релиз',rows.map(function(r,i){return {title:esc(aniNames(r)[0] || title(m)),subtitle:String(r.year || ''),index:i};}),function(item){if(rows[item.index])openAni(rows[item.index],m,activity);});
  }
  function openAni(r,m,activity){
    var rid=++generation;back();
    request(aniBase+'/anime/releases/'+encodeURIComponent(String(r.id)),function(e,d){
      if(!current(rid,activity))return;
      if(e)return noty(e);var episodes=aniEpisodes(d);
      if(!episodes.length)return noty('Нет доступных видеоссылок');
      select('AniLiberty — серии',episodes.map(function(ep,i){return {title:esc(ep.title),index:i};}),function(i){
        var ep=episodes[i.index];if(!ep)return back();
        select('Качество',ep.variants.map(function(v,j){return {title:String(v.quality)+'p',index:j};}),function(j){
          var v=ep.variants[j.index];if(!v)return back();playRow({url:v.url,title:ep.title},m);
        });
      });
    });
  }

  // RUTUBE: search interface observed on the public web site (not a stable documented API).
  // Playback only via the official embed; do not extract DRM or restricted media URLs.
  function publicFlag(r) {
    return !!r && !['is_private','is_hidden','is_paid','is_blocked','is_deleted','is_restricted','is_adult','is_drm','nsfw'].some(function(k){return r[k]===true || r[k]===1 || r[k]==='true' || r[k]==='1';}) && !['can_embed','allow_embed','can_play','can_view','is_public'].some(function(k){return r[k]===false || r[k]===0 || r[k]==='false' || r[k]==='0';});
  }
  function queryTitle(m) { return [title(m),year(m)].filter(Boolean).join(' '); }
  function runtimeLabel(d) { return Number(d)>0 ? Math.floor(Number(d)/60)+' мин' : ''; }
  function rutubeRows(data) {
    var seen=Object.create(null), rows=data&&data.results;
    if(!Array.isArray(rows))return [];
    return rows.filter(function(r){
      if(!publicFlag(r) || !/^[a-f0-9]{32}$/i.test(str(r.id)) || seen[r.id])return false;
      seen[r.id]=true;return true;
    }).slice(0,40).map(function(r){return {title:clean(r.title)||'RUTUBE',subtitle:clean([runtimeLabel(r.duration),r.author&&r.author.name].filter(Boolean).join(' · ')),url:'https://rutube.ru/play/embed/'+r.id+'/',frameProvider:'RUTUBE'};});
  }
  function rutubeSearch(m,activity) {
    var id=++generation;back();noty('Поиск RUTUBE…');
    request('https://rutube.ru/api/search/video/?query='+encodeURIComponent(queryTitle(m))+'&page=1&limit=40',function(err,data){
      if(!current(id,activity))return;
      if(err)return noty('RUTUBE: '+err+' — попробуй поиск на сайте');
      showRows(rutubeRows(data),m);
    });
  }
  var studioIds = {'25963146':'Мосфильм','1792500':'Ленфильм','48160110':'Киностудия Горького','12056':'Союзмультфильм'};
  function studioRows(data,studio) {
    var rows=data&&data.results;
    if(!Array.isArray(rows))return [];
    return rutubeRows({results:rows.filter(function(r){
      var author=r&&r.author, aid=String(author&&author.id||'');
      return Object.prototype.hasOwnProperty.call(studioIds,aid) && (!studio || studio===aid);
    })});
  }
  function studioMenu(m,activity) {
    var options=[{title:'Все четыре киностудии',kind:''}];
    Object.keys(studioIds).forEach(function(k){options.push({title:studioIds[k],kind:k});});
    select('Официальные киностудии — RUTUBE',options,function(item){
      var id=++generation;back();noty('Поиск по официальным каналам…');
      var q=queryTitle(m)+(item.kind?' '+studioIds[item.kind]:'');
      request('https://rutube.ru/api/search/video/?query='+encodeURIComponent(q)+'&page=1&limit=40',function(err,data){
        if(!current(id,activity))return;
        if(err)return noty('RUTUBE: '+err);
        showRows(studioRows(data,item.kind),m);
      });
    });
  }
  function rutubeMenu(m,activity) {
    select('RUTUBE',[
      {title:'Поиск в Lampa',subtitle:'Публичные видео; официальный плеер',kind:'search'},
      {title:'Поиск на сайте',subtitle:'Запасной вариант при недоступности API',kind:'web'},
      {title:'Вставить ссылку RUTUBE',subtitle:'Публичное видео или ссылка встраивания',kind:'link'}
    ],function(item){
      if(item.kind==='search')return rutubeSearch(m,activity);
      if(item.kind==='web')return openPage('https://rutube.ru/search/?query='+encodeURIComponent(queryTitle(m)));
      if(item.kind==='link')return input('Публичная ссылка RUTUBE',function(url){
        var r=/^https:\/\/rutube\.ru\/(?:video|play\/embed)\/([a-f0-9]{32})\/?$/i.exec(url);
        if(!r)return noty('Нужна публичная ссылка RUTUBE без ключей доступа');
        playFrame('https://rutube.ru/play/embed/'+r[1]+'/','RUTUBE');
      });
    });
  }
  // Federated public PeerTube search. Only open a selected provider's valid embed URL.
  function peerHost(url) {
    var a=/^https:\/\/([a-z0-9.-]+)\/videos\/watch\/([a-z0-9-]{8,64})\/?$/i.exec(str(url));
    if(!a || !https(url) || !/^[a-z0-9](?:[a-z0-9-]*[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]*[a-z0-9])?)+$/i.test(a[1]) || !/\.[a-z]{2,63}$/i.test(a[1]) || /\.(?:local|localhost|internal|test|invalid|lan|home|onion)$/i.test(a[1]))return null;
    return a;
  }
  function peerRows(data) {
    var rows=data&&data.data, seen=Object.create(null), out=[];
    if(!Array.isArray(rows))return [];
    rows.slice(0,100).forEach(function(r){
      if(!publicFlag(r) || r.isLive || (r.privacy && Number(r.privacy.id)!==1) || !r.licence || !(Number(r.licence.id)>=1&&Number(r.licence.id)<=8))return;
      var a=peerHost(r.url), embed=str(r.embedPath);
      if(!a || !/^\/videos\/embed\/[a-z0-9-]{8,64}$/i.test(embed) || seen[r.url] || out.length>=40)return;
      var embedId=embed.split('/').pop();
      if(embedId!==a[2] && embedId!==str(r.uuid) && embedId!==str(r.shortUUID))return;
      seen[r.url]=true;
      out.push({title:clean(r.name)||'PeerTube',subtitle:clean([runtimeLabel(r.duration),a[1],r.licence.label].filter(Boolean).join(' · ')),url:'https://'+a[1]+embed,frameProvider:'PeerTube'});
    });return out;
  }
  function peerSearch(m,activity) {
    var id=++generation;back();noty('Поиск PeerTube…');
    request('https://sepiasearch.org/api/v1/search/videos?search='+encodeURIComponent(title(m))+'&count=50&nsfw=false',function(err,data){
      if(!current(id,activity))return;
      if(err)return noty('PeerTube: '+err);
      showRows(peerRows(data),m);
    });
  }
  // Internet Archive: only items with explicit CC/public-domain metadata and non-restricted access.
  function openLicense(v) {
    return (Array.isArray(v)?v:[v]).some(function(u){return /^https?:\/\/creativecommons\.org\/(?:publicdomain\/(?:zero|mark)\/1\.0|licenses\/(?:by|by-sa|by-nd|by-nc|by-nc-sa|by-nc-nd)\/[1-4]\.[0-9])\/?(?:[a-z-]+\/?)?$/i.test(str(u));});
  }
  function iaAllowed(r) { return r && r.mediatype==='movies' && openLicense(r.licenseurl) && ![true,1,'true','1','yes'].some(function(x){return r['access-restricted-item']===x || r['is_dark']===x;}); }
  function iaRows(data) {
    var rows=data&&data.response&&data.response.docs;
    if(!Array.isArray(rows))return [];
    return rows.filter(function(r){return iaAllowed(r)&&/^[a-z0-9][a-z0-9._-]{0,199}$/i.test(str(r.identifier));}).slice(0,30);
  }
  function iaFiles(d, identifier) {
    if(!d || d.is_dark || !iaAllowed(d.metadata) || d.metadata.identifier!==identifier || !Array.isArray(d.files))return [];
    return d.files.filter(function(f){return f && ![true,1,'true','1'].some(function(x){return f.private===x;}) && /^[^/\\<>?#]+\.(mp4|webm|ogv)$/i.test(str(f.name));}).slice(0,40).map(function(f){return {title:clean(f.name),subtitle:clean(f.format),url:'https://archive.org/download/'+encodeURIComponent(identifier)+'/'+encodeURIComponent(f.name)};});
  }
  function archiveUrl(m) {
    var q='mediatype:movies AND title:"'+title(m).replace(/["\\]/g,' ')+'" AND licenseurl:*creativecommons.org* AND NOT access-restricted-item:true';
    return 'https://archive.org/advancedsearch.php?q='+encodeURIComponent(q)+'&fl[]=identifier&fl[]=title&fl[]=year&fl[]=mediatype&fl[]=licenseurl&fl[]=access-restricted-item&rows=50&page=1&output=json';
  }
  function iaSearch(m,activity) {
    var id=++generation;back();noty('Поиск Internet Archive…');
    request(archiveUrl(m),function(err,data){
      if(!current(id,activity))return;
      if(err)return noty('Internet Archive: '+err);
      chooseArchive(iaRows(data),m,activity);
    });
  }
  function chooseArchive(rows,m,activity) {
    if(!rows.length)return noty('Нет открыто лицензированных видео');
    select('Internet Archive',rows.map(function(r,i){return {title:esc(str(r.title)||r.identifier),subtitle:esc(String(r.year||'')+' · открытая лицензия'),index:i};}),function(item){if(rows[item.index])openArchive(rows[item.index],m,activity);});
  }
  function openArchive(r,m,activity){
    var rid=++generation;back();
    request('https://archive.org/metadata/'+encodeURIComponent(r.identifier),function(e,d){
      if(!current(rid,activity))return;
      if(e)return noty(e);
      showRows(iaFiles(d,r.identifier),m);
    });
  }

  // Optional integrations. All keys are entered by the user, held only in memory,
  // and sent solely to their respective providers. No third-party credential service.
  var providerSession = {kodik:'',youtube:'',dailymotion:'',kinopub:''};
  function withKey(name, heading, pattern, next) {
    if(providerSession[name] && pattern.test(providerSession[name]))return next(providerSession[name]);
    input(heading,function(value){
      if(!pattern.test(value))return noty('Некорректный ключ или идентификатор');
      providerSession[name]=value;next(value);
    });
  }
  function clearKeys(){generation++;guestToken='';guestUntil=0;providerSession={kodik:'',youtube:'',dailymotion:'',kinopub:''};back();noty('Ключи сеанса удалены');}
  function kodikEmbed(url) {
    url=str(url);if(url.indexOf('//')===0)url='https:'+url;
    // Only known player origins and provider-returned paths; no URL rewriting of hashes.
    return https(url) && /^https:\/\/(?:kodikplayer\.com|kodik\.info|kodik\.biz|kodik\.cc)\/(?:video|serial)\/\d+\/[a-z0-9]{16,128}\/\d{3,4}p\/?$/i.test(url)?url:'';
  }
  function kodikRows(data,m) {
    var a=data&&data.results, seen=Object.create(null), names=[m.title,m.name,m.original_title,m.original_name].map(normalize).filter(Boolean), y=year(m);
    if(!Array.isArray(a))return [];
    return a.slice(0,100).filter(function(r){
      if(!publicFlag(r)||!kodikEmbed(r.link)||seen[r.link])return false;
      if(y&&r.year&&String(r.year)!==y)return false;
      if(![r.title,r.title_orig,r.other_title].some(function(n){return names.indexOf(normalize(n))>=0;}))return false;
      seen[r.link]=true;return true;
    }).slice(0,40).map(function(r){return {title:clean(r.title)||'Kodik',subtitle:clean([r.translation&&r.translation.title,r.quality,r.year].filter(Boolean).join(' · ')),url:kodikEmbed(r.link),frameProvider:'Kodik',audio:clean(r.translation&&r.translation.title),quality:qualityLabel(r.quality)};});
  }
  function kodikSearch(m,activity) {
    withKey('kodik','Собственный API-ключ Kodik (до перезапуска)',/^[A-Za-z0-9_-]{8,256}$/,function(token){
      var id=++generation;back();noty('Поиск Kodik…');
      var body='token='+encodeURIComponent(token)+'&title='+encodeURIComponent(title(m))+'&limit=50';
      if(year(m))body+='&year='+encodeURIComponent(year(m));
      request('https://kodik-api.com/search',function(err,data){
        if(!current(id,activity))return;
        if(err||!data||data.error)return noty('Kodik: '+(err||'API отклонил запрос; проверь ключ'));
        showRows(kodikRows(data,m),m);
      },body);
    });
  }
  function youtubeId(url) {
    var a=/^https:\/\/(?:www\.)?youtube\.com\/(?:watch\?v=|embed\/)([\w-]{11})(?:[&?#][^\s<>\\]*)?$/.exec(str(url));
    if(!a)a=/^https:\/\/youtu\.be\/([\w-]{11})(?:[?#][^\s<>\\]*)?$/.exec(str(url));
    return a?a[1]:'';
  }
  function youtubeEmbed(id){return /^[\w-]{11}$/.test(str(id))?'https://www.youtube.com/embed/'+id:'';}
  function youtubeRows(data) {
    var a=data&&data.items,seen=Object.create(null);if(!Array.isArray(a))return [];
    return a.slice(0,50).filter(function(r){var id=r&&r.id&&r.id.videoId;if(!youtubeEmbed(id)||seen[id])return false;seen[id]=true;return true;}).map(function(r){return {title:clean(r.snippet&&r.snippet.title)||'YouTube',subtitle:clean(r.snippet&&r.snippet.channelTitle),url:youtubeEmbed(r.id.videoId),frameProvider:'YouTube'};});
  }
  function youtubeSearch(m,activity) {
    withKey('youtube','Свой ключ YouTube Data API (до перезапуска)',/^[A-Za-z0-9_-]{20,128}$/,function(token){
      var id=++generation;back();noty('Поиск YouTube…');
      request('https://www.googleapis.com/youtube/v3/search?part=snippet&type=video&videoEmbeddable=true&videoSyndicated=true&safeSearch=moderate&maxResults=35&q='+encodeURIComponent(queryTitle(m))+'&key='+encodeURIComponent(token),function(err,data){
        if(!current(id,activity))return;
        if(err||!data||data.error)return noty('YouTube: '+(err||'Проверь ключ API и квоту'));
        showRows(youtubeRows(data),m);
      });
    });
  }
  function youtubeMenu(m,activity) {
    select('YouTube',[
      {title:'Автоматический поиск',subtitle:'Свой ключ YouTube Data API',kind:'search'},
      {title:'Поиск на сайте',subtitle:'Без ключа API',kind:'page'},
      {title:'Вставить публичную ссылку',subtitle:'Официальный встроенный плеер',kind:'link'}
    ],function(item){if(item.kind==='search')return youtubeSearch(m,activity);if(item.kind==='page')return openPage('https://www.youtube.com/results?search_query='+encodeURIComponent(queryTitle(m)));input('Публичная ссылка YouTube',function(url){var e=youtubeEmbed(youtubeId(url));if(!e)return noty('Некорректная ссылка YouTube');playFrame(e,'YouTube');});});
  }
  // Dailymotion changed its embed requirements: use a user-issued Player ID,
  // not the retired /embed/video endpoint or a borrowed publisher's ID.
  function dmId(url){var a=/^https:\/\/(?:www\.)?dailymotion\.com\/video\/(x[a-z0-9]{2,30})(?:[?#][^\s<>\\]*)?$/i.exec(str(url));return a?a[1]:'';}
  function dmEmbed(id,player){return /^x[a-z0-9]{2,30}$/i.test(str(id))&&/^x[a-z0-9]{2,30}$/i.test(str(player))?'https://geo.dailymotion.com/player/'+player+'.html?video='+id:'';}
  function dmRows(data,player){
    var a=data&&data.list,seen=Object.create(null);if(!Array.isArray(a))return [];
    return a.slice(0,100).filter(function(r){if(!r||!dmEmbed(r.id,player)||r.private===true||r.published!==true||r.password_protected===true||!publicFlag(r)||seen[r.id])return false;seen[r.id]=true;return true;}).slice(0,40).map(function(r){return {title:clean(r.title)||'Dailymotion',subtitle:runtimeLabel(r.duration),url:dmEmbed(r.id,player),frameProvider:'Dailymotion'};});
  }
  function dmSearch(m,activity){withKey('dailymotion','Свой Dailymotion Player ID (до перезапуска)',/^x[a-z0-9]{2,30}$/i,function(player){
    var id=++generation;back();noty('Поиск Dailymotion…');
    request('https://api.dailymotion.com/videos?fields=id,title,duration,published,private&limit=40&sort=relevance&search='+encodeURIComponent(queryTitle(m)),function(err,data){if(!current(id,activity))return;if(err||!data||data.error)return noty('Dailymotion: '+(err||'API недоступен'));showRows(dmRows(data,player),m);});
  });}
  function dmMenu(m,activity){select('Dailymotion',[
    {title:'Автоматический поиск',subtitle:'Свой Player ID; устаревающий поисковый API',kind:'search'},
    {title:'Поиск на сайте',subtitle:'Без ключа',kind:'page'},
    {title:'Вставить публичную ссылку',subtitle:'Свой Player ID',kind:'link'}
  ],function(item){if(item.kind==='search')return dmSearch(m,activity);if(item.kind==='page')return openPage('https://www.dailymotion.com/search/'+encodeURIComponent(queryTitle(m))+'/videos');input('Публичная ссылка Dailymotion',function(url){var id=dmId(url);if(!id)return noty('Некорректная ссылка Dailymotion');withKey('dailymotion','Свой Dailymotion Player ID',/^x[a-z0-9]{2,30}$/i,function(player){playFrame(dmEmbed(id,player),'Dailymotion');});});});}
  // KinoPub: the service's own documented API; no borrowed OAuth clients,
  // no access override. An existing, provider-issued bearer token is optional.
  var kpBase='https://api.service-kp.com/v1';
  function kpRequest(path,token,done){
    request(kpBase+path,function(err,data){
      if(err || !data || data.error || (Number(data.status)>=400)){
        if(err==='HTTP 401' || err==='HTTP 403' || Number(data&&data.status)===401 || Number(data&&data.status)===403) providerSession.kinopub='';
        return done(err || 'KinoPub не предоставил доступ');
      }
      done(null,data);
    },null,{Authorization:'Bearer '+token});
  }
  function kpMatches(r,m){
    if(!publicFlag(r) || !/^\d{1,15}$/.test(String(r.id)))return false;
    var types=type(m)==='tv'?['serial','docuserial','tvshow']:['movie','documovie','3d','3D','concert'];
    if(types.indexOf(r.type)<0 || !year(m) || String(r.year)!==year(m))return false;
    var names=[m.title,m.name,m.original_title,m.original_name].map(normalize).filter(Boolean);
    return str(r.title).split(/\s+\/\s+/).map(normalize).some(function(t){return names.indexOf(t)>=0;});
  }
  function kpVariants(v){
    var seen=Object.create(null);
    return (v && Array.isArray(v.files)?v.files:[]).slice(0,40).filter(publicFlag).map(function(f){
      var u=f.url||{},link=[u.hls,u.http].filter(media)[0];
      return {url:link,quality:clean(f.quality)||((Number(f.h)>0)?Number(f.h)+'p':'Видео')};
    }).filter(function(v){if(!v.url||seen[v.url])return false;seen[v.url]=true;return true;}).sort(function(a,b){return (parseInt(b.quality,10)||0)-(parseInt(a.quality,10)||0);});
  }
  function kpChooseVideo(rows,m,id,activity){
    rows=rows.filter(function(r){return publicFlag(r)&&kpVariants(r).length;});
    if(!rows.length)return noty('KinoPub: нет разрешённых HTTPS-видеоссылок');
    select('KinoPub — видео',rows.map(function(r,i){return {title:esc(r.title||('Видео '+(i+1))),index:i};}),function(p){
      if(!current(id,activity)||!rows[p.index])return;
      var v=rows[p.index],variants=kpVariants(v);
      select('KinoPub — качество',variants.map(function(f,i){return {title:esc(f.quality),index:i};}),function(q){
        if(!current(id,activity)||!variants[q.index])return;back();
        try{L.Player.play({url:variants[q.index].url,title:clean(v.title)||title(m),movie:m,isonline:true});}catch(e){noty('Не удалось открыть плеер');}
      });
    });
  }
  function kpRows(data,m){
    return (data && Array.isArray(data.items)?data.items:[]).slice(0,100).filter(function(r){return kpMatches(r,m);});
  }
  function kpChooseRelease(rows,m,activity,token,id){
    if(!current(id,activity))return;
    if(!rows.length)return noty('KinoPub: точное совпадение не найдено');
    select('KinoPub — релиз',rows.map(function(r,i){return {title:esc(r.title),subtitle:String(r.year),index:i};}),function(p){if(current(id,activity)&&rows[p.index])openKp(rows[p.index],m,activity,token);});
  }
  function openKp(row,m,activity,token){
    if(!token)return noty('Подключи KinoPub в настройках источников');
    back();var rid=++generation;
    kpRequest('/items/'+row.id,token,function(e,d){
      if(!current(rid,activity))return;if(e)return noty('KinoPub: '+e);
      var item=d.item;if(!kpMatches(item,m))return noty('KinoPub: карточка не совпадает');
      if(Array.isArray(item.seasons)&&item.seasons.length){
        var seasons=item.seasons.filter(function(v){return v&&Array.isArray(v.episodes);});
        if(!seasons.length)return noty('KinoPub: сезоны не найдены');
        select('KinoPub — сезоны',seasons.map(function(v,i){return {title:'Сезон '+(Number(v.number)||i+1),index:i};}),function(i){if(current(rid,activity)&&seasons[i.index])kpChooseVideo(seasons[i.index].episodes,m,rid,activity);});
      }else kpChooseVideo(Array.isArray(item.videos)?item.videos:[],m,rid,activity);
    });
  }
  function kpSearch(m,activity){
    withKey('kinopub','Свой токен доступа KinoPub (до перезапуска)',/^[A-Za-z0-9_.~-]{10,4096}$/,function(token){
      var id=++generation;back();noty('Поиск KinoPub…');
      kpRequest('/items/search?field=title&perpage=40&q='+encodeURIComponent(title(m)),token,function(err,data){
        if(!current(id,activity))return;if(err)return noty('KinoPub: '+err);
        kpChooseRelease(kpRows(data,m),m,activity,token,id);
      });
    });
  }
  // Vimeo public oEmbed, no account required for a public embeddable URL.
  // Do not execute provider-returned HTML or reconstruct a restricted player.
  function vimeoLink(url){
    var a=/^https:\/\/(?:www\.)?vimeo\.com\/(\d{1,15})\/?$/.exec(str(url));
    return a?'https://vimeo.com/'+a[1]:'';
  }
  function vimeoEmbed(data,page){
    if(!data || data.type!=='video' || !publicFlag(data))return '';
    var html=str(data.html),a=/<iframe\b[^>]*\bsrc\s*=\s*["']([^"']+)["']/i.exec(html);
    var id=page.split('/').pop(),src=a&&a[1].replace(/&amp;/g,'&');
    if(!src || !https(src) || !new RegExp('^https://player\\.vimeo\\.com/video/'+id+'(?:\\?[^#]*)?$').test(src))return '';
    return src;
  }
  function vimeoMenu(m,activity){
    select('Vimeo',[
      {title:'Поиск на Vimeo',subtitle:'Официальный сайт; не автоматический поиск',kind:'page'},
      {title:'Публичная ссылка на видео',subtitle:'Проверка через oEmbed; без аккаунта',kind:'link'}
    ],function(p){
      if(p.kind==='page')return openPage('https://vimeo.com/search?q='+encodeURIComponent(queryTitle(m)));
      input('Публичная ссылка https://vimeo.com/…',function(url){
        var page=vimeoLink(url);if(!page)return noty('Нужна публичная ссылка Vimeo');
        var id=++generation;request('https://vimeo.com/api/oembed.json?url='+encodeURIComponent(page),function(err,d){
          if(!current(id,activity))return;
          var src=!err&&vimeoEmbed(d,page);if(!src)return noty('Vimeo: '+(err||'Встраивание не разрешено'));
          playFrame(src,'Vimeo');
        });
      });
    });
  }
  function catalogRows(data,m,provider) {
    if (!data || data.version !== 1 || !Array.isArray(data.items)) return [];
    return data.items.filter(function(r){return match(m,r) && (!provider || r.source===provider || (provider==='vkmovie' && r.source==='vk')) && (media(r.url) || ((r.source === 'vk' || r.source === 'vkmovie') && (vkPage(r.url) || vkEmbed(r.url))));}).slice(0,200).map(function(r){
      return {title:clean(r.label || r.title || title(m)),subtitle:clean([r.season ? 'Сезон '+r.season : '',r.episode ? 'Серия '+r.episode : '',r.audio,r.quality].filter(Boolean).join(' · ')),url:r.url,audio:clean(r.audio),quality:qualityLabel(r.quality),season:Number(r.season)>0&&isFinite(Number(r.season))?String(Number(r.season)):'',episode:Number(r.episode)>0?String(Number(r.episode)):'',source:r.source === 'vk' || r.source==='vkmovie' ? 'VK Видео' : (providerIds.indexOf(r.source)>=0 ? providerName(r.source) : 'Мой каталог'),page:(r.source === 'vk' || r.source==='vkmovie') && vkPage(r.url),embed:(r.source === 'vk' || r.source==='vkmovie') && vkEmbed(r.url)};
    });
  }
  function playRow(r,m) {
    if (!r) return back();
    if (r.frameProvider) return playFrame(r.url,r.frameProvider);
    if (r.embed) return playVK(r.embed);
    if (r.page && vkPage(r.url)) return openPage(r.url);
    if (!media(r.url)) return noty('Нет доступной ссылки на видео');
    back();
    try { L.Player.play({url:r.url,title:r.title,movie:m,isonline:true}); }
    catch(e) { noty('Не удалось открыть плеер'); }
  }
  function showRows(rows,m) {
    if (!rows.length) { back(); return noty('Подходящие видео не найдены'); }
    select('Выбери видео',rows.map(function(r,i){return {title:esc(r.title),subtitle:esc(r.subtitle),index:i};}),function(item){playRow(rows[item.index],m);});
  }
  // Search starts on an explicit Online action. Optional credentials are only user-configured session keys.
  function configuredProviders(){
    return [['kodik','Kodik'],['kinopub','KinoPub'],['youtube','YouTube'],['dailymotion','Dailymotion']].filter(function(d){return !!providerSession[d[0]];});
  }
  function searchAll(m,activity,includeConfigured,stream,alive) {
    var id=++generation, outcomes=[], settled=Object.create(null);
    var defs=[['vk','VK Видео'],['rutube','RUTUBE'],['ani','AniLiberty'],['peer','PeerTube'],['archive','Internet Archive']];
    var extra=includeConfigured?configuredProviders():[], tokens=Object.create(null);
    extra.forEach(function(d){tokens[d[0]]=providerSession[d[0]];});
    defs=defs.concat(extra);
    var catalogUrl=stream && str(L.Storage && L.Storage.field(key)).trim();
    if(https(catalogUrl))defs.push(['catalog','Мой каталог']);
    var pending=defs.length;
    function valid(){return stream ? alive() : current(id,activity);}
    if(!stream){back();noty('Поиск: '+pending+' независимых источников…');}
    function finish(kind,err,rows) {
      if(!valid()||settled[kind])return;
      settled[kind]=true;
      outcomes.push({kind:kind,error:err||'',rows:rows||[]});
      --pending;
      if(stream){
        var def=defs.filter(function(d){return d[0]===kind;})[0];
        stream({kind:kind,label:def ? def[1] : kind,error:err||'',rows:rows||[],done:defs.length-pending,total:defs.length});
        return;
      }
      if(pending)return;
      var choices=defs.map(function(d){
        var r=outcomes.filter(function(o){return o.kind===d[0];})[0];
        return {title:d[1],subtitle:r.error?'Ошибка: '+clean(r.error):r.rows.length?'Найдено: '+r.rows.length:'Нет результатов',kind:d[0]};
      });
      select('Результаты общего поиска',choices,function(item){
        if(!valid())return;
        var r=outcomes.filter(function(o){return o.kind===item.kind;})[0];
        if(!r||r.error||!r.rows.length){noty(r&&r.error||'Подходящие видео не найдены');return;}
        if(r.kind==='ani')return chooseAni(r.rows,m,activity);
        if(r.kind==='archive')return chooseArchive(r.rows,m,activity);
        if(r.kind==='kinopub')return kpChooseRelease(r.rows,m,activity,tokens.kinopub,id);
        showRows(r.rows,m);
      });
    }
    function run(kind,url,parse,body) {
      request(url,function(err,data){
        if(!valid())return;
        if(err)return finish(kind,err);
        if(!data || data.error){if(kind==='vk'){guestToken='';guestUntil=0;}return finish(kind,'API отклонил запрос');}
        var rows;
        try{rows=parse(data);}catch(e){return finish(kind,'Некорректный ответ поставщика');}
        finish(kind,null,rows);
      },body);
    }
    if(tokens.kodik){
      var body='token='+encodeURIComponent(tokens.kodik)+'&title='+encodeURIComponent(title(m))+'&limit=50';
      if(year(m))body+='&year='+encodeURIComponent(year(m));
      run('kodik','https://kodik-api.com/search',function(data){return kodikRows(data,m);},body);
    }
    if(tokens.kinopub){
      kpRequest('/items/search?field=title&perpage=40&q='+encodeURIComponent(title(m)),tokens.kinopub,function(err,data){
        if(!valid())return;
        if(err)return finish('kinopub',err);
        var rows;try{rows=kpRows(data,m);}catch(e){return finish('kinopub','Некорректный ответ поставщика');}
        finish('kinopub',null,rows);
      });
    }
    if(tokens.youtube)run('youtube','https://www.googleapis.com/youtube/v3/search?part=snippet&type=video&videoEmbeddable=true&videoSyndicated=true&safeSearch=moderate&maxResults=35&q='+encodeURIComponent(queryTitle(m))+'&key='+encodeURIComponent(tokens.youtube),youtubeRows);
    if(tokens.dailymotion)run('dailymotion','https://api.dailymotion.com/videos?fields=id,title,duration,published,private&limit=40&sort=relevance&search='+encodeURIComponent(queryTitle(m)),function(data){return dmRows(data,tokens.dailymotion);});
    run('rutube','https://rutube.ru/api/search/video/?query='+encodeURIComponent(queryTitle(m))+'&page=1&limit=40',rutubeRows);
    run('ani',aniBase+'/app/search/releases?query='+encodeURIComponent(title(m)),function(data){return aniRows(data,m);});
    run('peer','https://sepiasearch.org/api/v1/search/videos?search='+encodeURIComponent(title(m))+'&count=50&nsfw=false',peerRows);
    run('archive',archiveUrl(m),iaRows);
    if(https(catalogUrl))run('catalog',catalogUrl,function(d){return catalogRows(d,m,null);});
    vkGuestSession(function(err,token){
      if(!valid())return;
      if(err)return finish('vk',err);
      run('vk',vkGuestBase+'catalog.getVideoSearch?'+vkGuestArgs+'&need_blocks=1&q='+encodeURIComponent(queryTitle(m))+'&access_token='+encodeURIComponent(token),function(data){
        if(!data||data.error){guestToken='';guestUntil=0;throw new Error('VK');}
        return vkGuestRows(data);
      });
    },valid);
    return defs.length;
  }
  function source(m, which, activity) {
    var id = ++generation, url, t = title(m);
    if (which === 'all') return searchAll(m,activity,false);
    if (which === 'all_configured') return searchAll(m,activity,true);
    if (which === 'studios') return studioMenu(m,activity);
    if (which === 'ani') return aniSearch(m,activity);
    if (which === 'vk') return vkMenu(m,activity);
    if (which === 'rutube') return rutubeMenu(m,activity);
    if (which === 'peer') return peerSearch(m,activity);
    if (which === 'archive') return iaSearch(m,activity);
    if (which === 'kodik') return kodikSearch(m,activity);
    if (which === 'kinopub') return kpSearch(m,activity);
    if (which === 'vimeo') return vimeoMenu(m,activity);
    if (which === 'youtube') return youtubeMenu(m,activity);
    if (which === 'dailymotion') return dmMenu(m,activity);
    if (which === 'clear_keys') return clearKeys();
    url = str(L.Storage && L.Storage.field(key)).trim();
    if (!https(url)) {back();return noty('Укажи HTTPS-адрес своего JSON-каталога в настройках');}
    back(); noty('Поиск видео…');
    request(url,function(err,data){
      var active = L.Activity && L.Activity.active();
      if (id !== generation || (activity && (!active || active.activity !== activity))) return;
      if (err || (data && data.error)) return noty(err || 'Ошибка API');
      showRows(catalogRows(data,m,which==='catalog'?null:which),m);
    });
  }
  function registry(m,activity) {
    select('Все источники WTCH — состояние',providerIds.map(function(id){
      return {title:providerName(id),subtitle:providerNote(id),kind:id};
    }),function(item){
      if(item.kind==='vkmovie')return vkMenu(m,activity);
      if(item.kind==='anilibria')return aniSearch(m,activity);
      if(item.kind==='kodik')return kodikSearch(m,activity);
      if(item.kind==='kinopub')return kpSearch(m,activity);
      select(providerName(item.kind),[
        {title:'Статус: адаптер не подключён',subtitle:providerNote(item.kind),action:'status'},
        {title:'Искать в моём каталоге',subtitle:'Только собственные или разрешённые ссылки с этим идентификатором',action:'catalog'}
      ],function(choice){if(choice.action==='catalog')return source(m,item.kind,activity);back();noty(providerNote(item.kind));});
    });
  }
  function menu(m,activity) {
    generation++;
    var options=[
      {title:'Поиск без ключей',subtitle:'5 независимых адаптеров',kind:'all'},
      {title:'Официальные киностудии',subtitle:'Мосфильм, Ленфильм, Горького, Союзмультфильм (RUTUBE)',kind:'studios'},
      {title:'VK Видео',subtitle:'Гостевой поиск и плеер VK',kind:'vk'},
      {title:'AniLiberty (AniLibria)',subtitle:'Поиск аниме, серии и качество',kind:'ani'},
      {title:'RUTUBE',subtitle:'Поиск и официальный плеер',kind:'rutube'},
      {title:'PeerTube',subtitle:'Поиск открыто лицензированных видео',kind:'peer'},
      {title:'Internet Archive',subtitle:'Открыто лицензированные фильмы и архивы',kind:'archive'},
      {title:'Kodik',subtitle:'Поиск и плеер; собственный ключ API',kind:'kodik'},
      {title:'KinoPub',subtitle:'Свой токен; фильмы и сериалы',kind:'kinopub'},
      {title:'Vimeo',subtitle:'Публичные ссылки; поиск на сайте',kind:'vimeo'},
      {title:'YouTube',subtitle:'Публичные видео; автопоиск со своим API-ключом',kind:'youtube'},
      {title:'Dailymotion',subtitle:'Поиск и плеер; собственный Player ID',kind:'dailymotion'},
      {title:'Очистить ключи сеанса',subtitle:'Не хранятся после перезапуска',kind:'clear_keys'},
      {title:'Мой видеокаталог',subtitle:'Разрешённые видео и ссылки VK',kind:'catalog'},
      {title:'Все источники WTCH (53)',subtitle:'Реестр и честный статус интеграции',kind:'registry'}
    ];
    var n=configuredProviders().length;
    if(n)options.splice(1,0,{title:'Поиск во всех настроенных источниках',subtitle:(5+n)+' адаптеров; используются только введённые тобой ключи',kind:'all_configured'});
    select('Независимые источники',options,function(item){if(item.kind==='registry')return registry(m,activity);source(m,item.kind,activity);});
  }
  // Dedicated Lampa activity; results and filters remain visible on a single screen.
  // Search results from public video platforms are matches by title, not proof of a full movie.
  var onlineComponent='independent_sources_online',onlineRegistered=false;
  function qualityLabel(x){
    if(typeof x==='number')return x>0&&isFinite(x)?String(x)+'p':'';
    var q=clean(x);var m=q.match(/(?:^|\D)(2160|1440|1080|720|576|480|360|240)p?(?:\D|$)/i);
    return m?m[1]+'p':q;
  }
  function streamRows(event,m){
    var kind=event.kind,label=event.label||kind;
    return (event.rows||[]).map(function(r,i){
      var name=kind==='ani'?(aniNames(r)[0]||title(m)):kind==='archive'?(str(r.title)||r.identifier):str(r.title);
      var meta=kind==='ani'||kind==='kinopub'?String(r.year||''):kind==='archive'?[r.year,'Открытая лицензия'].filter(Boolean).join(' · '):str(r.subtitle);
      return {id:kind+':'+String(r.id||r.identifier||r.url||i),source:kind,sourceTitle:label,title:clean(name)||label,
        subtitle:clean(meta),audio:clean(r.audio),quality:qualityLabel(r.quality),season:str(r.season),raw:r};
    });
  }
  function filterRows(rows,filters){
    return rows.filter(function(r){
      return ['source','audio','quality','season'].every(function(key){return !filters[key]||r[key]===filters[key];});
    });
  }
  function rowScore(r,m){
    var n=normalize(r.title),names=[m.title,m.name,m.original_title,m.original_name].map(normalize).filter(Boolean);
    var score=0;
    names.forEach(function(t){score=Math.max(score,n===t?100:n.indexOf(t)===0?55:n.indexOf(t)>=0?35:0);});
    if(r.source==='ani'||r.source==='kinopub'||r.source==='kodik'||r.source==='catalog')score+=20;
    return score;
  }
  function openOnline(m,activity){
    if(!onlineRegistered)return menu(m,activity);
    try { L.Activity.push({component:onlineComponent,title:'Онлайн',url:'',movie:m,page:1}); }
    catch(error){reportError(error);}
  }
  function installOnlineStyle(){
    if(!w.document||w.document.getElementById('independent-online-style'))return;
    var style=w.document.createElement('style');style.id='independent-online-style';
    style.textContent=[
      '.independent-online-screen{padding:0 1.4em;position:relative;}',
      '.independent-online-head{padding:.5em 0 .45em;}',
      '.independent-online-title{font-size:1.55em;font-weight:600;line-height:1.25;overflow-wrap:break-word;}',
      '.independent-online-status{font-size:.87em;opacity:.72;margin:.35em 0 .7em;min-height:1.15em;}',
      '.independent-online-tools{display:flex;flex-wrap:wrap;gap:.45em;}',
      '.independent-online-tool{border-radius:.5em;padding:.5em .7em;background:rgba(255,255,255,.09);border:.12em solid transparent;line-height:1.2;}',
      '.independent-online-tool.focus,.independent-online-row.focus{border-color:currentColor;background:rgba(255,255,255,.16);}',
      '.independent-online-tool.hide{display:none!important;}',
      '.independent-online-results{padding:.2em .15em 1em;}',
      '.independent-online-row{display:flex;gap:.7em;align-items:flex-start;border-radius:.65em;padding:.75em .85em;margin:.2em 0;background:rgba(255,255,255,.065);border:.12em solid transparent;}',
      '.independent-online-rowcopy{min-width:0;flex:1;}',
      '.independent-online-rowtitle{font-size:1.05em;line-height:1.3;overflow-wrap:break-word;}',
      '.independent-online-rowmeta{font-size:.83em;opacity:.7;margin-top:.25em;line-height:1.3;overflow-wrap:break-word;}',
      '.independent-online-source{flex-shrink:0;font-size:.81em;line-height:1.25;background:rgba(255,255,255,.1);border-radius:.4em;padding:.35em .5em;max-width:34%;overflow-wrap:break-word;}',
      '.independent-online-empty{padding:1.8em .4em;opacity:.7;line-height:1.45;}',
      '@media(max-width:600px){.independent-online-screen{padding:0 .7em}.independent-online-row{padding:.65em .55em;gap:.45em}.independent-online-tool{font-size:.85em}}'
    ].join('\n');
    (w.document.head||w.document.body).appendChild(style);
  }
  function OnlineScreen(object){
    var self=this,m=object.movie||{},root,head,heading,status,tools,list,scroll;
    var results=[],outcomes=[],filters={},nodes={},last='',lastElement=null,started=false,dead=false,needsRefresh=false,serial=0,done=0,total=0;
    var labels={source:'Источник',audio:'Озвучка',quality:'Качество',season:'Сезон'};
    function own(){
      var a=L.Activity.active();
      return !dead && a && a.activity===self.activity;
    }
    function contentActive(){
      return own() && (!L.Controller.enabled || L.Controller.enabled().name==='content');
    }
    function makeTool(id,caption,fn){
      var b=$('<div class="selector independent-online-tool"></div>').attr('data-focus-id',id).text(caption);
      b.on('hover:enter',fn).on('hover:focus',function(){last=id;lastElement=this;});
      tools.append(b);return b;
    }
    function focusContent(){
      if(!own())return;
      var wanted=root.find('.selector').filter(function(){return $(this).attr('data-focus-id')===last && !$(this).hasClass('hide');}).first();
      L.Controller.collectionSet(root);
      L.Controller.collectionFocus(wanted.length?wanted[0]:false,root);
    }
    function move(dir){
      // Lampa uses Navigator for TV and touch/keyboard directional focus.
      // Fallback for older shells with no exposed Navigator.
      var nav=w.Navigator;
      if(nav&&typeof nav.move==='function'){nav.move(dir);return;}
      var items=root.find('.selector:visible').toArray(),at=items.indexOf(lastElement);
      var delta=dir==='up'||dir==='left'?-1:1;
      var next=items[Math.max(0,Math.min(items.length-1,at+delta))];
      if(next)L.Controller.collectionFocus(next,root,true);
    }
    function options(key){
      var out=[],seen=Object.create(null);
      results.forEach(function(r){
        var v=r[key];if(!v||seen[v])return;seen[v]=true;
        out.push({value:v,title:key==='source'?r.sourceTitle:v});
      });
      if(key==='season')out.sort(function(a,b){return Number(a.value)-Number(b.value);});
      return out;
    }
    function chooseFilter(key){
      var vals=options(key);
      if(!vals.length)return;
      var choices=[{title:'Все',value:'',selected:!filters[key]}].concat(vals.map(function(v){return {title:esc(v.title),value:v.value,selected:filters[key]===v.value};}));
      L.Select.show({title:labels[key],items:choices,onBack:back,onSelect:function(o){
        if(!own())return;filters[key]=o.value;
        if(scroll.reset)scroll.reset();draw();back();
      }});
    }
    function openResult(r){
      if(!own())return;
      if(r.source==='ani')return openAni(r.raw,m,self.activity);
      if(r.source==='archive')return openArchive(r.raw,m,self.activity);
      if(r.source==='kinopub')return openKp(r.raw,m,self.activity,providerSession.kinopub);
      playRow(r.raw,m);
    }
    function makeResult(r){
      var b=$('<div class="selector independent-online-row"></div>').attr('data-focus-id','row:'+r.order);
      var c=$('<div class="independent-online-rowcopy"></div>');
      c.append($('<div class="independent-online-rowtitle"></div>').text(r.title));
      var meta=r.subtitle||[r.audio,r.quality,r.season?'Сезон '+r.season:''].filter(Boolean).join(' · ');
      if(meta)c.append($('<div class="independent-online-rowmeta"></div>').text(meta));
      b.append(c,$('<div class="independent-online-source"></div>').text(r.sourceTitle));
      b.on('hover:focus',function(){last='row:'+r.order;lastElement=this;if(scroll.update)scroll.update(b,true);});
      b.on('hover:enter',function(){openResult(r);});
      return b;
    }
    function draw(){
      if(!own())return;
      var filtered=filterRows(results,filters).slice().sort(function(a,b){return rowScore(b,m)-rowScore(a,m)||a.order-b.order;});
      var failed=outcomes.filter(function(o){return !!o.error;}).length;
      status.text((done<total||!total?'Поиск'+(total?' · '+done+' из '+total:'…'):'Найдено: '+results.length)+(Object.keys(filters).some(function(k){return !!filters[k];})?' · Показано: '+filtered.length:'')+(failed?' · Недоступно: '+failed:''));
      Object.keys(labels).forEach(function(k){
        var o=options(k),active=o.filter(function(v){return v.value===filters[k];})[0];
        var hide=!o.length&&k!=='source';
        nodes[k].toggleClass('hide',hide).toggleClass('selector',!hide).text(labels[k]+': '+(active?active.title:'Все'));
      });
      // Reuse result nodes when slower sources complete to keep focus and selected video stable.
      var keep=Object.create(null),ordered=[];
      filtered.forEach(function(r){
        var id='row:'+r.order;keep[id]=true;
        if(!nodes[id])nodes[id]=makeResult(r);
        ordered.push(nodes[id]);
      });
      list.children('.independent-online-empty').remove();
      list.children('.independent-online-row').each(function(){
        if(!keep[$(this).attr('data-focus-id')])$(this).detach();
      });
      ordered.forEach(function(b,i){
        var at=list.children().eq(i);
        if(at[0]===b[0])return;
        if(at.length)b.insertBefore(at);else list.append(b);
      });
      if(!filtered.length){
        var msg=done<total||!total?'Ищем видео…':results.length?'По выбранным фильтрам ничего нет':'Видео не найдено. Попробуй обновить поиск или выбрать другой источник.';
        list.append($('<div class="independent-online-empty"></div>').text(msg));
      }
      if(L.Layer&&L.Layer.update)L.Layer.update(root);
      if(contentActive())focusContent();
    }
    function search(){
      var stamp=++serial;
      generation++;results=[];outcomes=[];filters={};done=0;total=0;needsRefresh=false;
      Object.keys(nodes).forEach(function(k){if(k.indexOf('row:')===0){nodes[k].remove();delete nodes[k];}});
      if(scroll.reset)scroll.reset();draw();
      function alive(){return own()&&stamp===serial;}
      var count=searchAll(m,self.activity,true,function(e){
        if(!alive())return;
        done=e.done;total=e.total;outcomes.push(e);
        streamRows(e,m).forEach(function(r){r.order=results.length;if(!results.some(function(old){return old.id===r.id;}))results.push(r);});
        draw();
      },alive);
      total=count;draw();
    }
    function configure(name,pattern,heading){
      input(heading,function(v){
        if(!own())return;
        if(!pattern.test(v))return noty('Неверный формат ключа');
        providerSession[name]=v;search();
      });
    }
    function sourceSettings(){
      var items=[
        {title:'Kodik',subtitle:providerSession.kodik?'Подключён':'Подключить своим API-ключом',kind:'kodik'},
        {title:'KinoPub',subtitle:providerSession.kinopub?'Подключён':'Подключить своим токеном',kind:'kinopub'},
        {title:'YouTube',subtitle:providerSession.youtube?'Подключён':'Подключить своим API-ключом',kind:'youtube'},
        {title:'Dailymotion',subtitle:providerSession.dailymotion?'Подключён':'Подключить своим Player ID',kind:'dailymotion'},
        {title:'Vimeo',subtitle:'Открыть публичное видео',kind:'vimeo'},
        {title:'VK Видео',subtitle:'Дополнительные способы поиска',kind:'vk'},
        {title:'RUTUBE',subtitle:'Дополнительные способы поиска',kind:'rutube'},
        {title:'Киностудии',subtitle:'Официальные каналы RUTUBE',kind:'studios'},
        {title:'Состояние источников',kind:'status'},
        {title:'Очистить ключи сеанса',kind:'clear'}
      ];
      select('Источники',items,function(v){
        if(!own())return;
        if(v.kind==='kodik')return configure('kodik',/^[A-Za-z0-9_-]{8,256}$/,'Собственный ключ Kodik');
        if(v.kind==='kinopub')return configure('kinopub',/^[A-Za-z0-9_.~-]{10,4096}$/,'Собственный токен KinoPub');
        if(v.kind==='youtube')return configure('youtube',/^[A-Za-z0-9_-]{20,128}$/,'Собственный ключ YouTube');
        if(v.kind==='dailymotion')return configure('dailymotion',/^x[a-z0-9]{2,30}$/i,'Собственный Player ID Dailymotion');
        if(v.kind==='clear'){clearKeys();search();return;}
        if(v.kind==='status'){
          var rows=outcomes.map(function(o){return {title:esc(o.label),subtitle:o.error?'Недоступно: '+esc(o.error):'Найдено: '+o.rows.length};});
          if(!rows.length){back();return noty('Поиск ещё не завершён');}
          return select('Состояние источников',rows,back);
        }
        source(m,v.kind,self.activity);
      });
    }
    this.create=function(){
      installOnlineStyle();
      root=$('<div class="independent-online-screen"></div>');head=$('<div class="independent-online-head"></div>');
      heading=$('<div class="independent-online-title"></div>').text(queryTitle(m)||'Онлайн');
      status=$('<div class="independent-online-status"></div>').text('Поиск…');
      tools=$('<div class="independent-online-tools"></div>');head.append(heading,status,tools);root.append(head);
      Object.keys(labels).forEach(function(k){nodes[k]=makeTool('filter:'+k,labels[k]+': Все',function(){chooseFilter(k);}).attr('data-filter',k);if(k!=='source')nodes[k].addClass('hide').removeClass('selector');});
      makeTool('refresh','Обновить',search).attr('data-action','refresh');
      makeTool('settings','Источники',sourceSettings).attr('data-action','settings');
      list=$('<div class="independent-online-results"></div>');scroll=new L.Scroll({mask:true,nopadding:true});
      scroll.append(list);root.append(scroll.render());if(scroll.minus)scroll.minus(head);
      return root;
    };
    this.render=function(js){return js?root[0]:root;};
    this.start=function(){
      L.Controller.add('content',{
        toggle:focusContent,update:function(){if(contentActive())focusContent();},
        up:function(){move('up');},down:function(){move('down');},left:function(){move('left');},right:function(){move('right');},
        back:function(){serial++;L.Activity.backward();}
      });
      L.Controller.toggle('content');
      if(!started||needsRefresh){started=true;search();}
    };
    this.pause=function(){if(total>done){serial++;needsRefresh=true;}};
    this.stop=this.pause;
    this.resize=function(){if(L.Layer&&L.Layer.update)L.Layer.update(root);};
    this.destroy=function(){dead=true;serial++;if(scroll)scroll.destroy();if(root)root.remove();results=[];outcomes=[];nodes={};};
  }

  function add(activity,m,body) {
    if (!activity || !m || !title(m) || !$) return;
    var root = body ? $(body) : $(activity.render());
    if (!root || !root.length || root.find('.independent-sources-button').length) return;
    var group = root.find('.buttons--container').first();
    var anchor = root.find('.view--torrent').first();
    if (!anchor.length) anchor = root.find('.full-start__button').last();
    if (!group.length && !anchor.length) return;
    var btn = $('<div class="full-start__button selector independent-sources-button">'+icon+'<span>Онлайн</span></div>');
    btn.on('hover:enter',function(){openOnline(m,activity);});
    if (group.length) group.append(btn); else anchor.after(btn);
  }
  function reportError(error) {
    if (w.console && w.console.error) w.console.error('Independent Sources 0.11.0',error);
    try { noty('Независимые источники 0.11.0: ошибка интерфейса'); } catch(ignore) {}
  }
  function init() {
    if (installed || !L.Listener || !L.Listener.follow) return;
    $ = w.jQuery || w.$ || $;
    w.Lampa.Listener.follow('full',function(e){
      if(e.type==='complite' && e.object && e.data && e.data.movie) {
        generation++;
        try { add(e.object.activity,e.data.movie,e.body); } catch(error) { reportError(error); }
      }
    });
    if(L.Component && L.Component.add && L.Activity && L.Activity.push && L.Scroll && L.Controller && L.Controller.add){
      try { L.Component.add(onlineComponent,OnlineScreen); onlineRegistered=true; } catch(error) { reportError(error); }
    }
    installed = true;
    w.lampaIndependentSourcesReady = true;
    try {
      if (L.SettingsApi && L.SettingsApi.addComponent && L.SettingsApi.addParam) {
        L.SettingsApi.addComponent({component:'lampa_independent_sources',name:'Независимые источники',icon:icon});
        L.SettingsApi.addParam({component:'lampa_independent_sources',param:{name:key,type:'input',default:''},field:{name:'Мой видеокаталог',description:'HTTPS-адрес JSON-каталога разрешённых видео (необязательно)'}});
      }
    } catch(error) { reportError(error); }
    try {
      var a=L.Activity.active();
      if(a && a.component==='full') add(a.activity,a.card || a.movie);
    } catch(ignore) {}

  }
  if(w.appready) init(); else w.Lampa.Listener.follow('app',function(e){if(e.type==='ready')init();});
})(window);

